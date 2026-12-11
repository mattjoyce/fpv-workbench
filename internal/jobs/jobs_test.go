//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func fixture(t *testing.T, p Policy) (*Store, *Queue) {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	q, err := NewQueue(s, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	return s, q
}
func policy() Policy { return Policy{3 * time.Second, 1, time.Minute} }
func job() Job {
	return Job{resolver.Key{Source: strings.Repeat("a", 64), Job: "noop", Version: "1", Tools: map[string]string{"tool": "release 1/2"}}, func(_ context.Context, f *os.File) error { _, err := f.WriteString("done"); return err }}
}
func mustRun(t *testing.T, q *Queue, j Job, retry bool) Manifest {
	t.Helper()
	m, err := q.Do(t.Context(), j, retry)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
func TestPublishFailureRetryAndPrune(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	j.Run = func(_ context.Context, f *os.File) error {
		_, err := f.WriteString("partial")
		return errors.Join(errors.New("bad input"), err)
	}
	if m := mustRun(t, q, j, false); m.Result != "failed" || m.Reason != "bad input" {
		t.Fatal(m)
	}
	path, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	contents, err := fs.ReadDir(s.root.FS(), path)
	if err != nil || len(contents) != 1 || contents[0].Name() != "manifest.json" {
		t.Fatalf("%v %v", contents, err)
	}
	j.Run = job().Run
	if m := mustRun(t, q, j, false); m.Result != "failed" {
		t.Fatal(m)
	}
	j.Tools["tool"] = "release 2"
	if m := mustRun(t, q, j, false); m.Result != "ok" {
		t.Fatal(m)
	}
	r, err := s.Show()
	if err != nil || r.Bytes < 4 || r.Entries != 2 || r.Failures != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	j = job()
	if m := mustRun(t, q, j, true); m.Result != "ok" || m.Version != "1" || m.Tools["tool"] != "release 1/2" {
		t.Fatal(m)
	}
	f, err := s.OpenOutput(j.Key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err = errors.Join(err, f.Close()); err != nil || string(b) != "done" {
		t.Fatalf("%q %v", b, err)
	}
	outside := filepath.Join(t.TempDir(), "keep")
	if err = os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.root.Symlink(outside, filepath.Join(path, "link")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err = s.root.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err = s.Prune(time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	r, err = s.Show()
	if err != nil || r.Entries != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if err = s.Prune(time.Time{}); err != nil {
		t.Fatal(err)
	}
	r, err = s.Show()
	if err != nil || r.Entries != 0 || r.Bytes != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if b, err = os.ReadFile(outside); err != nil || string(b) != "keep" {
		t.Fatalf("%q %v", b, err)
	}
}
func TestCallerLeaves(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	ready := make(chan struct{})
	release := make(chan struct{})
	j.Run = func(ctx context.Context, _ *os.File) error {
		close(ready)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := q.Do(ctx, j, false); first <- err }()
	<-ready
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	second := make(chan result, 1)
	go func() { m, err := q.Do(t.Context(), j, false); second <- result{m, err} }()
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	if r := <-second; r.err != nil || r.manifest.Result != "ok" {
		t.Fatal(r)
	}
}
func TestSupervisor(t *testing.T) {
	t.Parallel()
	_, q := fixture(t, policy())
	j := job()
	crash := j
	crash.Version = "2"
	crash.Run = func(context.Context, *os.File) error { runtime.Goexit(); return nil }
	for i := range 2 {
		if m := mustRun(t, q, crash, true); m.Result != "failed" {
			t.Fatal("lost worker exit")
		}
		if i == 0 && mustRun(t, q, j, false).Result != "ok" {
			t.Fatal("worker did not restart")
		}
	}
	if _, err := q.Do(t.Context(), crash, true); !errors.Is(err, ErrDown) || !q.Down() {
		t.Fatal(err)
	}
	if mustRun(t, q, j, false).Result != "ok" {
		t.Fatal("cached read needs worker")
	}
}
func TestRestartWindow(t *testing.T) {
	t.Parallel()
	_, q := fixture(t, Policy{3 * time.Second, 1, 300 * time.Millisecond})
	crash := job()
	crash.Run = func(context.Context, *os.File) error { runtime.Goexit(); return nil }
	for i := range 3 {
		crash.Version = strings.Repeat("1", i+1)
		if m := mustRun(t, q, crash, false); m.Result != "failed" || q.Down() {
			t.Fatalf("crash %d: %+v down %v", i, m, q.Down())
		}
		// The budget is one restart per window, so wait the window out.
		time.Sleep(400 * time.Millisecond)
	}
	crash.Version = "9"
	mustRun(t, q, crash, false)
	crash.Version = "99"
	mustRun(t, q, crash, false)
	if _, err := q.Do(t.Context(), job(), true); !errors.Is(err, ErrDown) {
		t.Fatal("two crashes in one window did not take the worker down", err)
	}
}
func TestSlotAcrossProcesses(t *testing.T) {
	t.Parallel()
	if root := os.Getenv("WORKBENCH_TEST_SLOT"); root != "" {
		s, err := Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
		if err = s.Prune(time.Time{}); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		if _, err = s.slot(); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		return
	}
	s, q := fixture(t, policy())
	j := job()
	mustRun(t, q, j, false)
	lock, err := s.slot()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if mustRun(t, q, j, false).Result != "ok" {
		t.Fatal("cache hit waited for slot")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSlotAcrossProcesses$")
	cmd.Env = append(os.Environ(), "WORKBENCH_TEST_SLOT="+s.root.Name())
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v", b, err)
	}
}
func TestLocalDisk(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"nfs", "smbfs", "cifs", "afpfs", "osxfuse", "fuse.sshfs", "remote"} {
		if err := checkLocal("/cache", kind); err == nil || !strings.Contains(err.Error(), "/cache") {
			t.Fatal(kind, err)
		}
	}
}
