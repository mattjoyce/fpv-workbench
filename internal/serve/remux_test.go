package serve

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"golang.org/x/sys/unix"
)

func TestRealRemuxMissThenCachedRangesBypassExternalSlot(t *testing.T) {
	// The synthetic clip is the only media file processed by this test.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	root := t.TempDir()
	cache := filepath.Join(t.TempDir(), "cache")
	source := filepath.Join(root, "clip.mov")
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=32x32:r=10:d=0.3", "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "0.3", "-c:v", "mpeg4", "-c:a", "pcm_s16le", source)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic clip %s %v", b, err)
	}
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(b))
	path, version, err := video.Version(context.Background(), ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	store, err := jobs.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: 15 * time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	snap := fixture(t)
	f := snap.facts[typeRecording][0]
	f.Path = "clip.mov"
	f.SHA256 = digest
	snap.facts[typeRecording][0] = f
	tools := Tools{FFmpeg: Tool{Path: path, Version: version}}
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{views: h, store: store, queue: q, cfg: config.Config{DataRoot: root, CacheDir: cache, JobTimeout: 15 * time.Second}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	// Hold the slot from another descriptor before the first open.
	busy, err := os.OpenFile(filepath.Join(cache, "heavy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(busy.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/video/cccccccccccc", nil)
	w := httptest.NewRecorder()
	response := make(chan struct{})
	go func() { srv.handler().ServeHTTP(w, r); close(response) }()
	select {
	case <-response:
		t.Fatal("busy miss returned before slot release")
	case <-time.After(100 * time.Millisecond):
	}
	if err := unix.Flock(int(busy.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	<-response
	if w.Code != 200 || w.Body.Len() == 0 {
		t.Fatalf("remux %d %s", w.Code, w.Body.String())
	}
	key, err := remuxKey(f, tools)
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.Lookup(key)
	if err != nil || m.Result != "ok" {
		t.Fatalf("manifest %v %v", m, err)
	}
	// The source vanishes and an external descriptor holds the heavy slot.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(cache, "heavy.lock"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()
	for _, span := range []string{"bytes=0-1", "bytes=8-15", "bytes=-8", fmt.Sprintf("bytes=%d-", m.OutputBytes)} {
		r = httptest.NewRequest("GET", "/video/cccccccccccc", nil)
		r.Header.Set("Range", span)
		w = httptest.NewRecorder()
		start := time.Now()
		srv.handler().ServeHTTP(w, r)
		want := 206
		if span == fmt.Sprintf("bytes=%d-", m.OutputBytes) {
			want = 416
		}
		if w.Code != want || time.Since(start) > time.Second {
			t.Fatalf("cached %s %d %s", span, w.Code, time.Since(start))
		}
	}
}
