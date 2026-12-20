//go:build darwin || linux

package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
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
	return Job{Key: resolver.Key{Source: strings.Repeat("a", 64), Job: "noop", Version: "1", Tools: map[string]string{"tool": "release 1/2"}}, Run: func(_ context.Context, f *os.File) error { _, err := f.WriteString("done"); return err }}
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
	if _, err = s.Prune(time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	r, err = s.Show()
	if err != nil || r.Entries != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err = s.Prune(time.Time{}); err != nil {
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
		if _, err = s.Prune(time.Time{}); !errors.Is(err, ErrBusy) {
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

// runs counts how many times a job's function runs.
func counting(j Job, n *atomic.Int32) Job {
	run := j.Run
	j.Run = func(ctx context.Context, f *os.File) error { n.Add(1); return run(ctx, f) }
	return j
}

func TestDamagedEntriesAreDerivedAgain(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(t *testing.T, s *Store, dir string){
		"empty manifest": func(t *testing.T, s *Store, dir string) {
			if err := s.root.WriteFile(filepath.Join(dir, "manifest.json"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"manifest of braces": func(t *testing.T, s *Store, dir string) {
			if err := s.root.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"manifest of another key": func(t *testing.T, s *Store, dir string) {
			other := job().Key
			other.Version = "2"
			data, _ := json.Marshal(Manifest{Key: other, Result: "ok"})
			if err := s.root.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"output truncated": func(t *testing.T, s *Store, dir string) {
			if err := s.root.WriteFile(filepath.Join(dir, "output"), []byte("do"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"output altered": func(t *testing.T, s *Store, dir string) {
			if err := s.root.WriteFile(filepath.Join(dir, "output"), []byte("DONE"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"output gone": func(t *testing.T, s *Store, dir string) {
			if err := s.root.Remove(filepath.Join(dir, "output")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, q := fixture(t, policy())
			var runs atomic.Int32
			j := counting(job(), &runs)
			mustRun(t, q, j, false)
			dir, err := j.Path()
			if err != nil {
				t.Fatal(err)
			}
			damage(t, s, dir)
			if sum, err := s.Show(); err != nil {
				t.Fatalf("cache show failed on a damaged entry: %v", err)
			} else if name == "empty manifest" && sum.Damaged != 1 {
				t.Fatalf("damaged entry not counted: %+v", sum)
			}
			m := mustRun(t, q, j, false)
			if m.Result != "ok" || runs.Load() != 2 {
				t.Fatalf("%+v after %d runs, want a second run", m, runs.Load())
			}
			f, err := s.OpenOutput(j.Key)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(f)
			if err = errors.Join(err, f.Close()); err != nil || string(b) != "done" {
				t.Fatalf("%q %v", b, err)
			}
			mustRun(t, q, j, false)
			if runs.Load() != 2 {
				t.Fatal("the repaired entry was derived again")
			}
		})
	}
}

func TestManifestRecordsTheOutput(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	m := mustRun(t, q, j, false)
	sum := sha256.Sum256([]byte("done"))
	if m.OutputBytes != 4 || m.OutputSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%+v", m)
	}
	got, err := s.Lookup(j.Key)
	if err != nil || got.OutputSHA256 != m.OutputSHA256 || got.OutputBytes != m.OutputBytes || got.Result != m.Result {
		t.Fatalf("%+v %v", got, err)
	}
}

// A failure after an earlier success must not leave the old output beside it.
func TestFailureRemovesStaleOutput(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	mustRun(t, q, j, false)
	dir, _ := j.Path()
	if err := s.root.Remove(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	j.Run = func(context.Context, *os.File) error { return errors.New("bad input") }
	if m := mustRun(t, q, j, false); m.Result != "failed" {
		t.Fatal(m)
	}
	if _, err := s.root.Stat(filepath.Join(dir, "output")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale output kept: %v", err)
	}
}

func TestOnlyTheInputsOwnFailureIsSticky(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err       error
		retryable bool
	}{
		"will not decode":   {errors.New("bad input"), false},
		"disk full":         {fmt.Errorf("writing output: %w", syscall.ENOSPC), true},
		"quota":             {fmt.Errorf("writing output: %w", syscall.EDQUOT), true},
		"unreadable input":  {Transient(errors.New("read: i/o error")), true},
		"transient, joined": {errors.Join(errors.New("copy"), Transient(errors.New("share went away"))), true},
		"timed out":         {context.DeadlineExceeded, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, q := fixture(t, policy())
			var runs atomic.Int32
			j := counting(job(), &runs)
			j.Run = func(ctx context.Context, f *os.File) error {
				runs.Add(1)
				_, _ = f.WriteString("partial")
				return tc.err
			}
			m := mustRun(t, q, j, false)
			if m.Result != "failed" || m.Retryable != tc.retryable {
				t.Fatalf("%+v", m)
			}
			stored, err := s.Lookup(j.Key)
			if err != nil || stored.Retryable != tc.retryable || stored.Reason == "" {
				t.Fatalf("stored %+v %v", stored, err)
			}
			mustRun(t, q, j, false)
			if got, want := runs.Load(), map[bool]int32{true: 2, false: 1}[tc.retryable]; got != want {
				t.Fatalf("%d runs after two requests, want %d", got, want)
			}
			mustRun(t, q, j, true)
			if got, want := runs.Load(), map[bool]int32{true: 3, false: 2}[tc.retryable]; got != want {
				t.Fatalf("%d runs after a retry, want %d", got, want)
			}
		})
	}
}

// A job that really times out is retryable, and a stop asked for by the caller
// stores nothing at all.
func TestTimeoutIsRetryableAndCancelStoresNothing(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 100 * time.Millisecond
	_, q := fixture(t, p)
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error { <-ctx.Done(); return ctx.Err() }
	if m := mustRun(t, q, j, false); !m.Retryable || m.Result != "failed" {
		t.Fatalf("%+v", m)
	}
	c := job()
	c.Source = strings.Repeat("c", 64)
	started := make(chan struct{})
	c.Run = func(ctx context.Context, _ *os.File) error { close(started); <-ctx.Done(); return ctx.Err() }
	s2, q2 := fixture(t, policy())
	go func() { <-started; q2.Close() }()
	if _, err := q2.Do(t.Context(), c, false); err == nil {
		t.Fatal("a stopped job reported success")
	}
	if _, err := s2.Lookup(c.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a cancelled job stored a result: %v", err)
	}
}

// The filesystem is asked about the nearest directory that exists, before
// anything is made, so a cache on the NAS is refused and left untouched.
func TestRemoteCacheIsRefusedBeforeAnythingIsCreated(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	path := filepath.Join(base, "a", "b")
	var asked string
	kind := "smbfs"
	kindOf := func(dir string) (string, error) { asked = dir; return kind, nil }
	if s, err := open(path, kindOf); err == nil || !strings.Contains(err.Error(), "requires local disk") {
		t.Fatalf("a cache on smbfs was opened: %v %v", s, err)
	}
	if asked != base {
		t.Fatalf("asked about %q, want the nearest existing directory %q", asked, base)
	}
	if _, err := os.Stat(filepath.Join(base, "a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused cache was created: %v", err)
	}
	kind = "apfs"
	s, err := open(path, kindOf)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}

// A function that returns nil as its deadline passes has finished, and its
// output is the result. It is not stored as a timeout.
func TestSuccessAtTheDeadlineWins(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 100 * time.Millisecond
	s, q := fixture(t, p)
	j := job()
	j.Run = func(ctx context.Context, f *os.File) error {
		<-ctx.Done()
		_, err := f.WriteString("done")
		return err
	}
	m := mustRun(t, q, j, false)
	if m.Result != "ok" || m.Retryable || m.Reason != "" {
		t.Fatalf("%+v", m)
	}
	if got, err := s.Lookup(j.Key); err != nil || got.Result != "ok" {
		t.Fatalf("%+v %v", got, err)
	}
}

// A job that closes its own output has not failed.
func TestJobMayCloseItsOwnOutput(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	j.Run = func(_ context.Context, f *os.File) error {
		_, err := f.WriteString("done")
		return errors.Join(err, f.Close())
	}
	m := mustRun(t, q, j, false)
	if m.Result != "ok" || m.OutputBytes != 4 {
		t.Fatalf("%+v", m)
	}
	f, err := s.OpenOutput(j.Key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err = errors.Join(err, f.Close()); err != nil || string(b) != "done" {
		t.Fatalf("%q %v", b, err)
	}
}

// A run that died leaves its temp files in the entry. The next run, which holds
// the slot, sweeps them, and leaves the published files alone.
func TestStaleTempFilesAreSwept(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	dir, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.root.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".tmp-crashed", ".tmp-crashed.json"} {
		if err = s.root.WriteFile(filepath.Join(dir, name), []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if m := mustRun(t, q, j, false); m.Result != "ok" {
		t.Fatal(m)
	}
	left, err := fs.ReadDir(s.root.FS(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range left {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"manifest.json", "output"}) {
		t.Fatalf("entry holds %v, want only manifest.json and output", names)
	}
}

// Prune deletes what is below v1, so it trusts only a directory this program
// marked. A directory with other files in it, such as a source tree that
// cache_dir was pointed at by mistake, is refused and left as it was.
func TestPruneOnlyTouchesAMarkedCache(t *testing.T) {
	t.Parallel()
	tree := t.TempDir()
	source := filepath.Join(tree, "v1", "handlers", "users", "main.go")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("package users\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(tree); !errors.Is(err, ErrNotCache) {
		t.Fatalf("opened a source tree as a cache: %v %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(tree, markerName)); err == nil {
		t.Fatal("a refused directory was marked")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}

	// An unmarked directory that holds only what this program makes is adopted.
	old := t.TempDir()
	entry := filepath.Join(old, "v1", "noop", strings.Repeat("ab", 32))
	if err := os.MkdirAll(entry, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "heavy.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(old)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(old, markerName)); err != nil || string(b) != markerBody {
		t.Fatalf("%q %v", b, err)
	}
	// A directory that lost its marker after it was opened is refused by Prune.
	if err = s.root.Remove(markerName); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prune(time.Time{}); !errors.Is(err, ErrNotCache) {
		t.Fatalf("prune ran without a marker: %v", err)
	}
	if _, err = os.Stat(entry); err != nil {
		t.Fatalf("prune deleted an entry without a marker: %v", err)
	}
	if err = s.root.WriteFile(markerName, []byte("fpv-workbench cache layout 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prune(time.Time{}); !errors.Is(err, ErrNotCache) {
		t.Fatalf("prune ran on another layout: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(old); !errors.Is(err, ErrNotCache) {
		t.Fatalf("opened a directory of another layout: %v", err)
	}
}

func TestShowNamesTheFilesystem(t *testing.T) {
	t.Parallel()
	s, _ := fixture(t, policy())
	r, err := s.Show()
	if err != nil || r.Filesystem == "" || r.Filesystem == "remote" {
		t.Fatalf("%+v %v", r, err)
	}
}

// A job's context is the queue's, so closing the queue cancels a job in flight.
// The timeout is long here, so only the queue can be what ends it.
func TestCloseCancelsTheJobsContext(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = time.Minute
	_, q := fixture(t, p)
	started := make(chan struct{})
	ended := make(chan error, 1)
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error {
		close(started)
		select {
		case <-ctx.Done():
			ended <- ctx.Err()
			return ctx.Err()
		case <-time.After(5 * time.Second):
			ended <- errors.New("the job's context was not cancelled by Close")
			return nil
		}
	}
	go func() { _, _ = q.Do(t.Context(), j, false) }()
	<-started
	q.Close()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// A callback that ignores its context is abandoned when the queue closes. Close
// does not wait for it, nothing is stored, the slot is free and not wedged.
func TestCloseAbandonsACallbackThatIgnoresItsContext(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	s.env.bound = 50 * time.Millisecond
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	j := job()
	j.Run = func(context.Context, *os.File) error { close(started); <-release; return nil }
	done := make(chan error, 1)
	go func() { _, err := q.Do(t.Context(), j, false); done <- err }()
	<-started
	closed := make(chan struct{})
	go func() { q.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for a callback that ignores its context")
	}
	if err := <-done; err == nil {
		t.Fatal("the abandoned job reported success")
	}
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an abandoned job stored a result: %v", err)
	}
	if reason, err := s.Wedged(); err != nil || reason != "" {
		t.Fatalf("an abandoned callback wedged the slot: %q %v", reason, err)
	}
	q2, err := NewQueue(s, policy())
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	other := job()
	other.Source = strings.Repeat("b", 64)
	if m := mustRun(t, q2, other, false); m.Result != "ok" {
		t.Fatalf("the slot stayed taken: %+v", m)
	}
}

func TestRemoteKindsAreRefused(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"9p", "ceph", "afs"} {
		if err := checkLocal("/cache", kind); err == nil {
			t.Error(kind, "was accepted")
		}
	}
	for _, kind := range []string{"apfs", "ext4", "unknown (magic 0x12345678)"} {
		if err := checkLocal("/cache", kind); err != nil {
			t.Error(kind, err)
		}
	}
}

// A caller that leaves while its job is copying its input must not take the
// input away: the queue holds the job's Release until Run has returned.
func TestTheQueueOwnsAJobsInputUntilRunReturns(t *testing.T) {
	t.Parallel()
	_, q := fixture(t, policy())
	input, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := input.WriteString("the staged log"); err != nil {
		t.Fatal(err)
	}
	copying, proceed, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releases atomic.Int32
	j := job()
	j.Release = func() {
		releases.Add(1)
		_ = input.Close()
		close(released)
	}
	copied := make(chan error, 1)
	j.Run = func(_ context.Context, out *os.File) error {
		close(copying)
		<-proceed // the caller is cancelled in the middle of the copy
		_, err := io.Copy(out, io.NewSectionReader(input, 0, 14))
		copied <- err
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-copying; cancel() }()
	if _, err := q.Do(ctx, j, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	select {
	case <-released:
		t.Fatal("the input was released while the job was still copying it")
	default:
	}
	close(proceed)
	if err := <-copied; err != nil {
		t.Fatalf("the copy failed: %v", err)
	}
	<-released
	// The finished job is cached, and a cache hit releases its input at once.
	again := job()
	again.Release = func() { releases.Add(1) }
	if m := mustRun(t, q, again, false); m.Result != "ok" || releases.Load() != 2 {
		t.Fatalf("%+v, %d releases", m, releases.Load())
	}
}

// listing names every path below dir, so a test can see that nothing changed.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d %v", p, info.Size(), info.Mode()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Reading a cache never makes it, marks it or locks it, so inspecting a
// directory never claims it for Prune.
func TestReaderChangesNothing(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "cache")
	if _, err := OpenReader(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if sum, err := ShowAt(missing); err != nil || sum.Entries != 0 || sum.Filesystem == "" {
		t.Fatalf("%+v %v", sum, err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("reading made the cache directory")
	}

	empty := t.TempDir()
	before := listing(t, empty)
	r, err := OpenReader(empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Lookup(job().Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if why, err := r.Wedged(); why != "" || err != nil {
		t.Fatal(why, err)
	}
	if sum, err := r.Show(); err != nil || sum.Entries != 0 {
		t.Fatalf("%+v %v", sum, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ShowAt(empty); err != nil {
		t.Fatal(err)
	}
	if after := listing(t, empty); !slices.Equal(before, after) {
		t.Fatalf("reading changed the directory: %v, was %v", after, before)
	}

	tree := t.TempDir()
	if err := os.WriteFile(filepath.Join(tree, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReader(tree); !errors.Is(err, ErrNotCache) {
		t.Fatalf("read a source tree as a cache: %v", err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, markerName), []byte("fpv-workbench cache layout 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReader(other); !errors.Is(err, ErrNotCache) {
		t.Fatalf("read another layout: %v", err)
	}

	// A cache the store wrote reads back.
	s, q := fixture(t, policy())
	m := mustRun(t, q, job(), false)
	r, err = OpenReader(s.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if got, err := r.Lookup(job().Key); err != nil || got.OutputSHA256 != m.OutputSHA256 {
		t.Fatalf("%+v %v", got, err)
	}
	// Its output reads back checked, and a result that is not there does not.
	stored := listing(t, s.root.Name())
	if b, err := r.ReadVerified(job().Key); err != nil || string(b) != "done" {
		t.Fatalf("%q %v", b, err)
	}
	absent := job()
	absent.Version = "absent"
	if _, err := r.ReadVerified(absent.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%v", err)
	}
	if after := listing(t, s.root.Name()); !slices.Equal(stored, after) {
		t.Fatalf("reading an output changed the cache: %v, was %v", after, stored)
	}
}

// Verify checks the output as a cached run does: a manifest whose output is
// gone, truncated or altered is damaged, and a failed result has no output.
func TestReaderVerifiesTheOutput(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	mustRun(t, q, j, false)
	dir, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	r, err := OpenReader(s.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if m, err := r.Verify(j.Key); err != nil || m.Result != "ok" {
		t.Fatalf("%+v %v", m, err)
	}
	for _, damage := range []func() error{
		func() error { return s.root.WriteFile(filepath.Join(dir, "output"), []byte("DONE"), 0o600) },
		func() error { return s.root.WriteFile(filepath.Join(dir, "output"), []byte("do"), 0o600) },
		func() error { return s.root.Remove(filepath.Join(dir, "output")) },
	} {
		if err := damage(); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Verify(j.Key); !errors.Is(err, ErrDamaged) {
			t.Fatalf("a damaged output verified: %v", err)
		}
		if _, err := r.ReadVerified(j.Key); !errors.Is(err, ErrDamaged) {
			t.Fatalf("a damaged output was returned: %v", err)
		}
		// Lookup reads only the manifest, which still says ok.
		if m, err := r.Lookup(j.Key); err != nil || m.Result != "ok" {
			t.Fatalf("%+v %v", m, err)
		}
	}
	failed := job()
	failed.Version = "failing"
	failed.Run = func(context.Context, *os.File) error { return errors.New("bad input") }
	mustRun(t, q, failed, false)
	if m, err := r.Verify(failed.Key); err != nil || m.Result != "failed" {
		t.Fatalf("%+v %v", m, err)
	}
}

// An output the filesystem refuses is that failure, not a damaged entry: the
// entry may be fine, and only the disk is not.
func TestVerifyKeepsAFilesystemFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens every file")
	}
	s, q := fixture(t, policy())
	j := job()
	mustRun(t, q, j, false)
	dir, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(s.root.Name(), dir, "output")
	if err := os.Chmod(output, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(output, 0o600) })
	r, err := OpenReader(s.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := r.Verify(j.Key); err == nil || errors.Is(err, ErrDamaged) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("%v", err)
	}
}

// A manifest an older version wrote records no output digest. Its output cannot
// be checked, so it is derived again, and the error says why.
func TestVerifyNamesAnOlderManifest(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	mustRun(t, q, j, false)
	dir, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(Manifest{Key: j.Key, Result: "ok"})
	if err := s.root.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenReader(s.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := r.Verify(j.Key); !errors.Is(err, ErrNoOutputDigest) || !errors.Is(err, ErrDamaged) {
		t.Fatalf("%v", err)
	}
}

// Showing a cache that is not made yet applies the local-disk rule to where it
// would be made, so a missing cache on NFS is refused as extract would refuse
// it, and nothing is created.
func TestShowOfAMissingRemoteCacheIsRefused(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	path := filepath.Join(base, "cache")
	nfs := func(string) (string, error) { return "nfs", nil }
	if sum, err := showAt(path, nfs); err == nil || !strings.Contains(err.Error(), "requires local disk") || sum.Filesystem != "nfs" {
		t.Fatalf("%+v %v", sum, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("showing made the cache: %v", err)
	}
	if sum, err := showAt(path, dirKind); err != nil || sum.Entries != 0 {
		t.Fatalf("%+v %v", sum, err)
	}
}

// releases counts the calls of a job's Release and signals the first.
type releases struct {
	n    atomic.Int32
	done chan struct{}
}

func newReleases() *releases { return &releases{done: make(chan struct{})} }

func (r *releases) release() {
	if r.n.Add(1) == 1 {
		close(r.done)
	}
}

// A Run that ignores its context is abandoned, and the job is settled while Run
// still runs, so the input it reads must stay until Run returns, however late.
func TestReleaseWaitsForAnAbandonedRunThatReturnsLate(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 50 * time.Millisecond
	s, q := fixture(t, p)
	s.env.bound = 10 * time.Millisecond
	started, proceed := make(chan struct{}), make(chan struct{})
	rel := newReleases()
	j := job()
	j.Release = rel.release
	j.Run = func(context.Context, *os.File) error { close(started); <-proceed; return nil }
	if m, err := q.Do(t.Context(), j, false); err == nil && m.Result == "ok" {
		t.Fatalf("an abandoned job reported success: %+v", m)
	}
	<-started
	if n := rel.n.Load(); n != 0 {
		t.Fatalf("the input was released %d times while Run was still running", n)
	}
	close(proceed)
	select {
	case <-rel.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the input was never released after the abandoned Run returned")
	}
	// Once, and not again by anything that settles the job later.
	time.Sleep(50 * time.Millisecond)
	if n := rel.n.Load(); n != 1 {
		t.Fatalf("released %d times", n)
	}
}

// A Run that would start after its input was released is refused as transient,
// and does not run, since what it reads is gone.
func TestARunThatWouldStartAfterReleaseIsRefused(t *testing.T) {
	t.Parallel()
	rel := newReleases()
	own := &ownership{release: rel.release}
	ran := false
	run := own.wrap(func(context.Context, *os.File) error { ran = true; return nil })
	own.settle()
	if n := rel.n.Load(); n != 1 {
		t.Fatalf("settling an idle job released %d times", n)
	}
	err := run(t.Context(), nil)
	if ran || !IsTransient(err) || !strings.Contains(err.Error(), "released before it ran") {
		t.Fatalf("ran %v, error %v", ran, err)
	}
	own.settle()
	if n := rel.n.Load(); n != 1 {
		t.Fatalf("released %d times", n)
	}
}

// A job the worker never takes is released at once, and its Run never runs: the
// caller left while the worker was busy, or the queue was closed, or the worker
// is down.
func TestAJobTheWorkerNeverTakesIsReleasedOnce(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T, q *Queue, ctx context.Context, want error) {
		t.Helper()
		rel := newReleases()
		j := job()
		j.Source = strings.Repeat("e", 64)
		j.Release = rel.release
		j.Run = func(context.Context, *os.File) error { t.Error("a refused job ran"); return nil }
		if _, err := q.Do(ctx, j, false); !errors.Is(err, want) {
			t.Fatalf("%v, want %v", err, want)
		}
		if n := rel.n.Load(); n != 1 {
			t.Fatalf("released %d times, want once", n)
		}
	}
	t.Run("the caller left while the worker was busy", func(t *testing.T) {
		t.Parallel()
		_, q := fixture(t, policy())
		started, proceed := make(chan struct{}), make(chan struct{})
		busy := job()
		busy.Run = func(context.Context, *os.File) error { close(started); <-proceed; return nil }
		finished := make(chan error, 1)
		go func() { _, err := q.Do(t.Context(), busy, false); finished <- err }()
		<-started
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		refused(t, q, ctx, context.Canceled)
		close(proceed)
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the queue was closed", func(t *testing.T) {
		t.Parallel()
		_, q := fixture(t, policy())
		q.Close()
		refused(t, q, t.Context(), context.Canceled)
	})
	t.Run("the worker is down", func(t *testing.T) {
		t.Parallel()
		_, q := fixture(t, policy())
		crash := job()
		crash.Run = func(context.Context, *os.File) error { runtime.Goexit(); return nil }
		for i := range 2 {
			crash.Version = strings.Repeat("1", i+1)
			mustRun(t, q, crash, true)
		}
		refused(t, q, t.Context(), ErrDown)
		if !q.Down() {
			t.Fatal("the queue is not down")
		}
	})
}

// A caller whose context is already cancelled gets that error and no job runs.
// The idle worker is always ready to take a request, and select chooses at
// random among ready cases, so many calls make the bug certain to show.
func TestDoRunsNothingForACancelledContext(t *testing.T) {
	t.Parallel()
	_, q := fixture(t, policy())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var ran, released atomic.Int32
	for i := range 200 {
		j := job()
		j.Source = fmt.Sprintf("%064x", i)
		j.Run = func(context.Context, *os.File) error { ran.Add(1); return nil }
		j.Release = func() { released.Add(1) }
		if _, err := q.Do(ctx, j, false); !errors.Is(err, context.Canceled) {
			t.Fatalf("call %d: got %v", i, err)
		}
	}
	if n := ran.Load(); n != 0 {
		t.Fatalf("%d jobs ran for a cancelled caller", n)
	}
	if n := released.Load(); n != 200 {
		t.Fatalf("%d of 200 jobs released their input", n)
	}
}

func TestARefusedJobStoresNothingAndIsAskedAgain(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	j := job()
	var runs atomic.Int32
	j.Run = func(_ context.Context, f *os.File) error {
		runs.Add(1)
		_, _ = f.WriteString("partial")
		return Refuse(errors.New("not the file that was named"))
	}
	for range 2 {
		_, err := q.Do(t.Context(), j, false)
		if err == nil || !IsRefused(err) || !strings.Contains(err.Error(), "not the file") {
			t.Fatalf("err %v", err)
		}
	}
	// Nothing is remembered, so the second request ran the job again.
	if runs.Load() != 2 {
		t.Fatalf("ran %d times", runs.Load())
	}
	path, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(s.root.FS(), path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the entry directory is left behind: %v", err)
	}
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lookup: %v", err)
	}
	// A job that is put right is derived from.
	j.Run = job().Run
	if m := mustRun(t, q, j, false); m.Result != "ok" {
		t.Fatal(m)
	}
}
