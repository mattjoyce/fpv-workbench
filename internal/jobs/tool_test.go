//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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

// A tool must not outlive the workbench with the slot free. The test runs the
// workbench side in a child process, kills that process outright, and then looks
// for the tool: it may be gone, or it may be running with the slot still taken.
func TestToolKeepsTheSlotWhenTheWorkbenchDies(t *testing.T) {
	t.Parallel()
	if cache := os.Getenv("WORKBENCH_TEST_ORPHAN"); cache != "" {
		s, err := Open(cache)
		if err != nil {
			t.Fatal(err)
		}
		q, err := NewQueue(s, Policy{time.Minute, 1, time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		j := job()
		j.Run = func(ctx context.Context, _ *os.File) error {
			return RunTool(ctx, exec.Command("sh", "-c", "echo $$ > \"$WORKBENCH_TEST_PIDFILE\"; exec sleep 29"))
		}
		_, _ = q.Do(t.Context(), j, false)
		return
	}
	cache := t.TempDir()
	pidfile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestToolKeepsTheSlotWhenTheWorkbenchDies$")
	cmd.Env = append(os.Environ(), "WORKBENCH_TEST_ORPHAN="+cache, "WORKBENCH_TEST_PIDFILE="+pidfile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for range 500 {
		if b, err := os.ReadFile(pidfile); err == nil {
			if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the tool never started")
	}
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	s, err := Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for range 150 {
		lock, err := s.slot()
		if err == nil {
			// The slot is free, so the tool must be gone.
			if unix.Kill(pid, 0) == nil {
				t.Fatal("the heavy slot is free while the orphaned tool still runs")
			}
			if err = releaseSlot(lock); err != nil {
				t.Fatal(err)
			}
			return
		}
		if !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Still busy after 3 s: the tool holds the slot, as it should on macOS.
	if unix.Kill(pid, 0) != nil {
		t.Fatal("the slot is held but the tool is gone")
	}
}

// Closing the queue, as the command line does on Ctrl-C, stops the tool and
// leaves no scratch file and no failure behind.
func TestCloseStopsTheToolAndStoresNothing(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	pidfile := filepath.Join(t.TempDir(), "pid")
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error {
		return RunTool(ctx, exec.Command("sh", "-c", "echo $$ > "+pidfile+"; exec sleep 28"))
	}
	done := make(chan error, 1)
	go func() { _, err := q.Do(t.Context(), j, false); done <- err }()
	var pid int
	for range 500 {
		if b, err := os.ReadFile(pidfile); err == nil {
			if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the tool never started")
	}
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	q.Close()
	if err := <-done; err == nil {
		t.Fatal("the job reported success after close")
	}
	for range 100 {
		if unix.Kill(pid, 0) != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if unix.Kill(pid, 0) == nil {
		t.Fatal("the tool survived the close")
	}
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an interrupted job left a result: %v", err)
	}
	path, _ := j.Path()
	if left, err := fs.ReadDir(s.root.FS(), path); err != nil || len(left) != 0 {
		t.Fatalf("scratch files left: %v %v", left, err)
	}
	if reason, err := s.Wedged(); err != nil || reason != "" {
		t.Fatalf("a clean stop marked the slot wedged: %q %v", reason, err)
	}
}
