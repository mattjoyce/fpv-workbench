package serve

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

func TestCachedVideoRangesAndValidators(t *testing.T) {
	t.Parallel()
	store, q := testStore(t)
	snap := fixture(t)
	tools := Tools{FFmpeg: Tool{Version: "invented-ffmpeg"}}
	rec, _ := snap.find(typeRecording, "rec:cccccccccccc")
	key, err := remuxKey(rec, tools)
	if err != nil {
		t.Fatal(err)
	}
	m, err := q.Do(context.Background(), jobs.Job{Key: key, Run: func(_ context.Context, out *os.File) error { _, err := io.WriteString(out, "0123456789"); return err }}, false)
	if err != nil {
		t.Fatal(err)
	}
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, c := range []struct {
		span               string
		code               int
		body, contentRange string
	}{{"", 200, "0123456789", ""}, {"bytes=0-1", 206, "01", "bytes 0-1/10"}, {"bytes=3-5", 206, "345", "bytes 3-5/10"}, {"bytes=-3", 206, "789", "bytes 7-9/10"}, {"bytes=10-", 416, "", "bytes */10"}} {
		r := httptest.NewRequest("GET", "/video/cccccccccccc", nil)
		r.Header.Set("Range", c.span)
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, r)
		if w.Code != c.code || (c.body != "" && w.Body.String() != c.body) || w.Header().Get("Content-Range") != c.contentRange {
			t.Errorf("%s %d %s %s", c.span, w.Code, w.Body.String(), w.Header().Get("Content-Range"))
		}
		wantETag := `"` + m.OutputSHA256 + `"`
		if c.code == 416 {
			// ServeContent clears representation headers on range errors.
			wantETag = ""
		}
		if w.Header().Get("ETag") != wantETag || w.Header().Get("Last-Modified") != "" {
			t.Fatalf("validators for %q status %d: ETag %q, Last-Modified %q", c.span, w.Code, w.Header().Get("ETag"), w.Header().Get("Last-Modified"))
		}
	}
	for _, method := range []string{"GET", "HEAD"} {
		r := httptest.NewRequest(method, "/video/cccccccccccc", nil)
		r.Header.Set("If-None-Match", `"`+m.OutputSHA256+`"`)
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, r)
		if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != `"`+m.OutputSHA256+`"` || w.Header().Get("Last-Modified") != "" {
			t.Fatalf("conditional %d", w.Code)
		}
	}
	r := httptest.NewRequest("HEAD", "/video/cccccccccccc", nil)
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, r)
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "10" {
		t.Fatal("HEAD")
	}
	// A busy worker must not be reached by a cached range.
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	other := key
	other.Source = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	go func() {
		_, err := q.Do(context.Background(), jobs.Job{Key: other, Run: func(ctx context.Context, _ *os.File) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}, false)
		done <- err
	}()
	<-entered
	r = httptest.NewRequest("GET", "/video/cccccccccccc", nil)
	r.Header.Set("Range", "bytes=0-1")
	w = httptest.NewRecorder()
	start := time.Now()
	srv.handler().ServeHTTP(w, r)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second || w.Code != 206 {
		t.Fatalf("cached range waited %s %d", time.Since(start), w.Code)
	}
}
