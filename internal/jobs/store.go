// Package jobs runs one derived job at a time and keeps the results on local disk.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// slotKey carries the held heavy-slot lock file in a job's context, for RunTool
// to hand to the tool.
type slotKey struct{}

// Store holds a rooted handle to the machine cache.
type Store struct{ root *os.Root }

// Open creates a cache on local disk.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(path, 0700); err != nil { //nolint:gosec // The machine config selects the cache root.
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(".")
	if err == nil {
		kind, e := filesystem(f)
		err = errors.Join(e, f.Close())
		if err == nil {
			err = checkLocal(path, kind)
		}
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &Store{root}, nil
}
func checkLocal(path, kind string) error {
	if strings.Contains(kind, "fuse") || kind == "nfs" || kind == "smbfs" || kind == "cifs" || kind == "afpfs" || kind == "remote" {
		return fmt.Errorf("cache %q requires local disk, found %s", path, kind)
	}
	return nil
}

// Close releases the directory handle after its queues have stopped.
func (s *Store) Close() error { return s.root.Close() }

// Manifest records the inputs and outcome of a completed job.
type Manifest struct {
	resolver.Key
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// Lookup reads a published result without taking the heavy slot.
func (s *Store) Lookup(k resolver.Key) (Manifest, error) {
	path, err := k.Path()
	if err != nil {
		return Manifest{}, err
	}
	data, err := s.root.ReadFile(filepath.Join(path, "manifest.json"))
	var m Manifest
	if err == nil {
		err = json.Unmarshal(data, &m)
	}
	return m, err
}

// OpenOutput reads a successful job's derived bytes.
func (s *Store) OpenOutput(k resolver.Key) (*os.File, error) {
	path, err := k.Path()
	if err != nil {
		return nil, err
	}
	m, err := s.Lookup(k)
	if err != nil {
		return nil, err
	}
	if m.Result != "ok" {
		return nil, errors.New(m.Reason)
	}
	return s.root.Open(filepath.Join(path, "output"))
}

func (s *Store) execute(ctx context.Context, j Job, retry bool) (manifest Manifest, err error) {
	lock, err := s.slot()
	if err != nil {
		return Manifest{}, err
	}
	defer func() { err = errors.Join(err, releaseSlot(lock)) }()
	ctx = context.WithValue(ctx, slotKey{}, lock)
	if m, hit, err := s.cached(j.Key, retry); hit || err != nil {
		return m, err
	}
	path, err := j.Path()
	if err != nil {
		return Manifest{}, err
	}
	if err = s.root.MkdirAll(path, 0700); err != nil {
		return Manifest{}, err
	}
	tmp := filepath.Join(path, ".tmp-"+rand.Text())
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = s.root.Remove(tmp) }()
	runErr := runBounded(ctx, j, f)

	if !errors.Is(runErr, ctx.Err()) {
		runErr = errors.Join(runErr, ctx.Err())
	}
	if errors.Is(ctx.Err(), context.Canceled) && !errors.Is(runErr, ErrWedged) {
		return Manifest{}, runErr
	}
	if errors.Is(runErr, ErrWedged) {
		if err = s.root.WriteFile("heavy.wedged", []byte(runErr.Error()), 0600); err != nil {
			return Manifest{}, errors.Join(runErr, err)
		}
	}
	m := Manifest{Key: j.Key, Result: "ok"}
	if runErr != nil {
		m.Result = "failed"
		m.Reason = runErr.Error()
	} else if err = s.root.Rename(tmp, filepath.Join(path, "output")); err != nil {
		return Manifest{}, err
	}
	if m.Result == "ok" {
		defer func() {
			if err != nil {
				_ = s.root.Remove(filepath.Join(path, "output"))
			}
		}()
	}
	if err = s.publish(path, tmp, m); err != nil {
		return Manifest{}, err
	}
	if errors.Is(runErr, errWorkerExit) {
		return m, runErr
	}
	return m, nil
}

func (s *Store) publish(path, tmp string, m Manifest) error {
	manifestTmp := tmp + ".json"
	defer func() { _ = s.root.Remove(manifestTmp) }()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = s.root.WriteFile(manifestTmp, data, 0600); err != nil {
		return err
	}
	if err = s.root.Rename(manifestTmp, filepath.Join(path, "manifest.json")); err != nil {
		return err
	}
	return nil
}

func (s *Store) cached(k resolver.Key, retry bool) (Manifest, bool, error) {
	m, err := s.Lookup(k)
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, false, nil
	}
	return m, err == nil && (!retry || m.Result != "failed"), err
}
