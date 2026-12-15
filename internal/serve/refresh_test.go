package serve

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func TestRefreshRetainsSnapshotThenRecovers(t *testing.T) {
	t.Parallel()
	var down, poison atomic.Bool
	var watermark atomic.Uint64
	watermark.Store(9)
	var reads atomic.Int32
	fake := localServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer invented" {
			t.Error("wrong dummy token")
		}
		if down.Load() {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/v1/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"w": watermark.Load()})
			return
		}
		reads.Add(1)
		entries := []anam.Entry{}
		if r.URL.Query().Get("type") == typeSession {
			raw := `{"id":"session:test","at":"2026-01-02T10:00:00+11:00"}`
			if poison.Load() {
				raw = `{"id":"bad","at":"oops"}`
			}
			entries = append(entries, entry(typeSession, raw))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"w": watermark.Load(), "entries": entries})
	}))
	defer fake.Close()
	token := filepath.Join(t.TempDir(), "reader.token")
	if err := os.WriteFile(token, []byte("invented"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := anam.New(fake.URL, token, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	h := newHolder()
	r := refresher{views: h, reader: anam.NewReader(client), client: client, cfg: config.Config{BlackboxDecode: "absent-decoder", FFmpeg: "absent-ffmpeg"}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r.refresh(context.Background())
	first := h.value.Load()
	if first.Snap == nil || first.Snap.W != 9 || !first.Anam.Answering {
		t.Fatalf("first %+v", first)
	}
	n := reads.Load()
	r.refresh(context.Background())
	if reads.Load() != n || h.value.Load().CheckedAt.Before(first.CheckedAt) {
		t.Fatal("unchanged W reread")
	}
	down.Store(true)
	r.refresh(context.Background())
	bad := h.value.Load()
	if bad.Snap != first.Snap || bad.Anam.Answering || bad.Anam.Problem != anam.ErrNotAnswering.Error() {
		t.Fatalf("down %+v", bad)
	}
	r.refresh(context.Background())
	if !h.value.Load().Anam.Since.Equal(bad.Anam.Since) {
		t.Fatal("failure since moved")
	}
	down.Store(false)
	poison.Store(true)
	watermark.Store(10)
	r.refresh(context.Background())
	if h.value.Load().Snap != first.Snap {
		t.Fatal("poison replaced snapshot")
	}
	poison.Store(false)
	r.refresh(context.Background())
	if v := h.value.Load(); v.Snap.W != 10 || !v.Anam.Answering {
		t.Fatalf("recovery %+v", v)
	}
}

func TestToolRetriesFailuresUntilSuccess(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"decoder", "ffmpeg"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte("invented binary"), 0o700); err != nil {
				t.Fatal(err)
			}
			r := refresher{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			calls := 0
			version := func(context.Context, string) (string, string, error) {
				calls++
				if calls <= 2 {
					return "", "", context.DeadlineExceeded
				}
				return path, "invented-version", nil
			}
			phrase := name + " unavailable"
			var old Tool
			for attempt := 1; attempt <= 2; attempt++ {
				old = r.tool(context.Background(), path, old, version, phrase)
				if calls != attempt || old.Problem != phrase || old.Version != "" || old.Path != "" {
					t.Fatalf("failed check %d made %d version calls and returned %+v", attempt, calls, old)
				}
			}
			recovered := r.tool(context.Background(), path, old, version, phrase)
			if calls != 3 || recovered.Problem != "" || recovered.Version != "invented-version" || recovered.Path != path {
				t.Fatalf("recovery made %d version calls and returned %+v", calls, recovered)
			}
			cached := r.tool(context.Background(), path, recovered, version, phrase)
			if calls != 3 || cached != recovered {
				t.Fatalf("successful check was not cached, calls %d, tool %+v", calls, cached)
			}
		})
	}
}

func localServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: h}}
	srv.Start()
	return srv
}
