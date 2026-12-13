//go:build darwin || linux

package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// A named pipe with no writer blocks open(2), as a dead mount would.
func TestHungConfigFileIsReportedNotWaitedFor(t *testing.T) {
	shortDeadline(t)
	pipe := filepath.Join(t.TempDir(), "config.yaml")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	t.Cleanup(func() { // let the abandoned reader finish
		if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			_ = f.Close()
		}
	})
	t.Setenv("PATH", t.TempDir())
	start := time.Now()
	r := Check(pipe, nil, "test")
	if time.Since(start) > 3*time.Second {
		t.Fatalf("check waited %s", time.Since(start))
	}
	if r.OK || r.ExitCode() != 3 || r.Error == "" || r.Checks[0].OK {
		t.Fatalf("%+v", r)
	}
	if _, err := Load(pipe, nil); !errors.Is(err, ErrNotAnswering) {
		t.Fatal(err)
	}
}

// hung, when set, is a channel the data-root calls wait on, as they would wait
// on a dead mount. The calls are set once, in init, so no test writes a
// variable that an abandoned goroutine may still read.
var hung atomic.Pointer[chan struct{}]

// failing holds the paths whose stat fails, each with its error, as a share
// that answers with EIO would. It names paths, so tests that use it stay apart.
var failing sync.Map // path -> error

func init() {
	statPath = func(path string) (os.FileInfo, error) {
		if ch := hung.Load(); ch != nil {
			<-*ch
		}
		if err, ok := failing.Load(path); ok {
			return nil, &fs.PathError{Op: "stat", Path: path, Err: err.(error)}
		}
		return os.Stat(path)
	}
	openRoot = func(path string) (*os.Root, error) {
		if ch := hung.Load(); ch != nil {
			<-*ch
		}
		return os.OpenRoot(path)
	}
}

// hangUntilCleanup makes the data-root calls block until the test ends. It
// changes package state, so a test that uses it is not parallel.
func hangUntilCleanup(t *testing.T) {
	t.Helper()
	shortDeadline(t)
	release := make(chan struct{})
	hung.Store(&release)
	t.Cleanup(func() { hung.Store(nil); close(release) })
}

// returnsSoon runs fn and fails the test if it does not return in two seconds.
func returnsSoon[T any](t *testing.T, what string, fn func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- fn() }()
	select {
	case v := <-done:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return while the data root hung", what)
		panic("unreachable")
	}
}

func TestHungDataRootIsReportedNotWaitedFor(t *testing.T) {
	hangUntilCleanup(t)
	item := returnsSoon(t, "the data root probe", func() Item { return probe("data_root", Config{DataRoot: "/data"}) })
	if item.OK || !strings.Contains(item.Detail, "not answering") {
		t.Fatalf("%+v", item)
	}
}

// Load compares the cache with the data root, which touches the share, so it is
// bounded too, and a share that does not answer is exit code 3.
func TestHungDataRootDoesNotHangLoad(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hangUntilCleanup(t)
	type loaded struct {
		c   Config
		err error
	}
	got := returnsSoon(t, "Load", func() loaded { c, err := Load(path, nil); return loaded{c, err} })
	if !errors.Is(got.err, ErrNotAnswering) {
		t.Fatal(got.err)
	}
	// No caller gets a cache path that was not proved to lie outside the data
	// root. The other settings come back in the error, so doctor can probe them.
	if got.c.CacheDir != "" || got.c.DataRoot != "" {
		t.Fatalf("Load returned a config beside the error: %+v", got.c)
	}
	var unproven *UnprovenCacheError
	if !errors.As(got.err, &unproven) {
		t.Fatalf("%T %v", got.err, got.err)
	}
	if d := unproven.Dependencies; d.DataRoot != filepath.Join(dir, "data") || d.AnamURL != "http://localhost" || d.FFmpeg != "ffmpeg" {
		t.Fatalf("%+v", d)
	}
	r := returnsSoon(t, "Check", func() Report { return Check(path, nil, "test") })
	if r.ExitCode() != 3 || len(r.Settings) != len(Keys()) {
		t.Fatalf("exit %d, settings %+v", r.ExitCode(), r.Settings)
	}
}

// A failed comparison is not a pass. An EIO on the data root, or on the cache
// directory, while Load proves the cache lies outside the evidence leaves the
// answer unknown: Load fails closed with no cache path, exactly as when the
// data root is silent, and config check exits 3. A data root that is not there
// holds nothing, so that still loads.
func TestFailedContainmentCheckFailsClosed(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, failed := range []string{"data", "cache"} {
		key := filepath.Join(dir, failed)
		failing.Store(key, syscall.EIO)
		c, err := Load(path, nil)
		failing.Delete(key)
		var unproven *UnprovenCacheError
		if !errors.As(err, &unproven) || !errors.Is(err, ErrCacheUnproven) || !errors.Is(err, syscall.EIO) || c.CacheDir != "" {
			t.Fatalf("%s: %+v %v", failed, c, err)
		}
		if unproven.Dependencies.DataRoot != filepath.Join(dir, "data") {
			t.Fatalf("%+v", unproven.Dependencies)
		}
	}
	key := filepath.Join(dir, "data")
	failing.Store(key, syscall.EIO)
	r := Check(path, nil, "test")
	failing.Delete(key)
	if r.ExitCode() != 3 || len(r.Settings) != len(Keys()) {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if c, err := Load(path, nil); err != nil || c.CacheDir != filepath.Join(dir, "cache") {
		t.Fatalf("%+v %v", c, err)
	}
	if err := os.Remove(filepath.Join(dir, "data")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, nil); err != nil {
		t.Fatalf("a data root that is not there: %v", err)
	}
}

// clearEnv keeps settings from the developer's machine out of the test.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range Keys() {
		name := "FPV_WORKBENCH_" + strings.ToUpper(k)
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}
