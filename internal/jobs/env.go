package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// defaultBound is how long RunTool waits for a killed tool to be reaped.
const defaultBound = 2 * time.Second

// toolEnv is what a running job needs from the store that is not in its
// arguments. It travels in the job's context, so RunTool stays a plain function.
type toolEnv struct {
	// lock is the heavy slot's descriptor, handed to the tool.
	lock *os.File
	// bound is how long a killed tool may take to be reaped.
	bound time.Duration
	// wedged records a tool that survived its kill, before RunTool returns.
	wedged func(*WedgedError)
	// kill stops a process group. Nil means SIGKILL. Tests replace it.
	kill func(pgid int) error
}

type envKey struct{}

func envFrom(ctx context.Context) toolEnv {
	e, _ := ctx.Value(envKey{}).(toolEnv)
	if e.bound <= 0 {
		e.bound = defaultBound
	}
	return e
}

// WedgedError says a tool's process group survived SIGKILL, so it is still
// running with the heavy slot's lock. It matches ErrWedged.
type WedgedError struct {
	PID   int    `json:"pid"`
	PGID  int    `json:"pgid"`
	Start string `json:"start,omitempty"` // when the leader started, to tell it from a later process with the same id
	At    string `json:"at"`
}

func (e *WedgedError) Error() string {
	return fmt.Sprintf("%s: tool process group %d (pid %d) did not stop when it was killed", ErrWedged, e.PGID, e.PID)
}

// Is makes errors.Is(err, ErrWedged) true.
func (e *WedgedError) Is(target error) bool { return target == ErrWedged }

const wedgeFile = "heavy.wedged"

func (s *Store) writeWedge(w *WedgedError) error {
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return s.root.WriteFile(wedgeFile, data, 0o600)
}

// readWedge returns the marker, or false when there is none or it cannot be read.
// A marker nobody can read is treated as stale: it names no process to wait for.
func (s *Store) readWedge() (*WedgedError, bool) {
	data, err := s.root.ReadFile(wedgeFile)
	if err != nil {
		return nil, false
	}
	var w WedgedError
	if json.Unmarshal(data, &w) != nil || w.PGID <= 0 {
		return nil, false
	}
	return &w, true
}

// Wedged says why the slot is refusing work, or "" when it is healthy. The
// marker names a process group; once that group is gone the slot is healthy
// again whatever the file says, and the next job removes the file.
func (s *Store) Wedged() (string, error) {
	w, ok := s.readWedge()
	if !ok || !groupAlive(w.PID, w.PGID, w.Start) {
		return "", nil
	}
	return w.Error() + " at " + w.At, nil
}

// clearStaleWedge removes a marker whose group is gone. The caller holds the slot.
func (s *Store) clearStaleWedge() error {
	err := s.root.Remove(wedgeFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
