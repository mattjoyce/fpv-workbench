//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestTimeoutKillsGroup(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 300 * time.Millisecond
	s, q := fixture(t, p)
	j := job()
	j.Run = func(ctx context.Context, f *os.File) error {
		// Wait's stdout pipe stays open until both the shell and its child exit.
		cmd := exec.Command("sh", "-c", "trap '' TERM; sleep 20 & echo ready; wait")
		var out strings.Builder
		cmd.Stdout = &out
		err := RunTool(ctx, cmd)
		if !errors.Is(err, ErrWedged) && out.String() != "ready\n" {
			return errors.New("child did not start")
		}
		return err
	}
	m := mustRun(t, q, j, false)
	if m.Result != "failed" || !strings.Contains(m.Reason, context.DeadlineExceeded.Error()) || strings.Contains(m.Reason, ErrWedged.Error()) {
		t.Fatal(m)
	}
	path, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := fs.ReadDir(s.root.FS(), path); err != nil || len(left) != 1 || left[0].Name() != "manifest.json" {
		t.Fatalf("partial files after timeout: %v %v", left, err)
	}
	j.Run = job().Run
	if m = mustRun(t, q, j, true); m.Result != "ok" {
		t.Fatal(m)
	}
}

type blockedWriter struct{ release chan struct{} }

func (w blockedWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }
func TestWedgedWait(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 300 * time.Millisecond
	s, q := fixture(t, p)
	j := job()
	release := make(chan struct{})
	defer close(release)
	j.Run = func(ctx context.Context, _ *os.File) error {
		cmd := exec.Command("sh", "-c", "echo ready; exec sleep 20")
		cmd.Stdout = blockedWriter{release}
		return RunTool(ctx, cmd)
	}
	m := mustRun(t, q, j, false)
	if !strings.Contains(m.Reason, ErrWedged.Error()) {
		t.Fatal(m)
	}
	reason, err := s.Wedged()
	if err != nil || reason == "" {
		t.Fatal(reason, err)
	}
	if err = s.Prune(time.Time{}); !errors.Is(err, ErrWedged) {
		t.Fatal(err)
	}
	r, err := s.Show()
	if err != nil || r.Wedged != reason {
		t.Fatalf("%+v %v", r, err)
	}
}
