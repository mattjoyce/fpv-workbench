//go:build darwin || linux

package extract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// bigFile makes a sparse file of n zero bytes under the data root and returns
// its path relative to the root and its sha256.
func bigFile(t *testing.T, root string, n int64) (string, string) {
	t.Helper()
	rel := "flights/s/evidence/blackbox/big.bbl"
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path) //nolint:gosec,nolintlint // A test file in a temp dir.
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	zeros := make([]byte, 1<<20)
	for range n >> 20 {
		_, _ = h.Write(zeros)
	}
	if err := errors.Join(f.Truncate(n), f.Close()); err != nil {
		t.Fatal(err)
	}
	return rel, hex.EncodeToString(h.Sum(nil))
}

// allocated is the bytes the process allocates while f runs.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Not parallel: it measures what the whole process allocates, and the parallel
// tests wait until the sequential ones are done.
func TestTracesDigestKeepsNoneOfTheBytes(t *testing.T) {
	root := t.TempDir()
	rel, want := bigFile(t, root, 64<<20)
	cfg := config.Config{DataRoot: root, CacheDir: filepath.Join(t.TempDir(), "cache"), JobTimeout: time.Minute}
	tr, err := OpenTraces(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	var got string
	n := allocated(func() { got, err = tr.Digest(t.Context(), session.Evidence{Path: rel}) })
	if err != nil || got != want {
		t.Fatalf("%q %v", got, err)
	}
	if n > 4<<20 {
		t.Fatalf("hashing a 64 MB file allocated %d bytes", n)
	}
}

func TestABoundedReadThatDoesNotAnswerIsAbandoned(t *testing.T) {
	t.Parallel()
	unblock := make(chan struct{})
	released := make(chan string, 1)
	read := func() (string, error) { <-unblock; return "late", nil }
	start := time.Now()
	_, err := bounded(t.Context(), 50*time.Millisecond, "x.bbl", read, func(v string) { released <- v })
	if !errors.Is(err, config.ErrNotAnswering) || time.Since(start) > 5*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
	// The read that finally answers has what it made freed.
	close(unblock)
	select {
	case v := <-released:
		if v != "late" {
			t.Fatal(v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an abandoned read was never released")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	block := make(chan struct{})
	defer close(block)
	if _, err := bounded(ctx, time.Minute, "x.bbl", func() (int, error) { <-block; return 0, nil }, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}
