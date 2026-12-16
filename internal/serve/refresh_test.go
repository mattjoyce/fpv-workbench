package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestRefreshRetainsSnapshotThenRecovers(t *testing.T) {
	t.Parallel()
	var down, poison atomic.Bool
	var logs bytes.Buffer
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
		if watermark.Load() == 10 && !poison.Load() {
			switch r.URL.Query().Get("type") {
			case typeWeather:
				entries = append(entries, entry(typeWeather, `{"time":"2026-01-02T09:00:00+11:00"}`))
			case typeEvent:
				entries = append(entries, entry(typeEvent, `{"at":"2026-01-02T10:00:00+11:00"}`), entry(typeEvent, `[]`))
			}
		}
		if r.URL.Query().Get("type") == typeSession {
			typ := typeSession
			if poison.Load() {
				// A bad fact is skipped, but a facet of a type the explorer
				// does not read fails the whole snapshot.
				typ = "invented.unknown"
			}
			entries = append(entries, entry(typ, `{"id":"session:test","at":"2026-01-02T10:00:00+11:00"}`))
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
	r := refresher{views: h, reader: anam.NewReader(client), client: client, cfg: config.Config{BlackboxDecode: "absent-decoder", FFmpeg: "absent-ffmpeg"}, log: slog.New(slog.NewTextHandler(&logs, nil))}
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
	logs.Reset()
	r.refresh(context.Background())
	if v := h.value.Load(); v.Snap.W != 10 || !v.Anam.Answering {
		t.Fatalf("recovery %+v", v)
	}
	if got := strings.Count(logs.String(), "Anam facts skipped"); got != 1 {
		t.Fatalf("skip summaries %d: %s", got, &logs)
	}
	checkSkippedStatus(t, h, map[string]int{typeWeather: 1, typeEvent: 2})
	r.refresh(context.Background())
	if got := strings.Count(logs.String(), "Anam facts skipped"); got != 1 {
		t.Fatalf("unchanged snapshot logged skips again: %s", &logs)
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

func TestToolLogsOnlyAvailabilityChanges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, banner string
		version      func(context.Context, string) (string, string, error)
	}{
		{"decoder", "Blackbox flight log decoder (invented)", blackbox.Version},
		{"ffmpeg", "ffmpeg version invented", video.Version},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), tc.name)
			var logs bytes.Buffer
			r := refresher{log: slog.New(slog.NewTextHandler(&logs, nil))}
			phrase := tc.name + " unavailable"
			var state Tool
			check := func(missing bool, failures, recoveries int) {
				t.Helper()
				state = r.tool(context.Background(), path, state, tc.version, phrase)
				if missing {
					if state.Problem != phrase || state.Path != "" || state.Version != "" {
						t.Fatalf("missing tool: %+v", state)
					}
				} else if state.Problem != "" || state.Path != path || state.Version == "" {
					t.Fatalf("available tool: %+v", state)
				}
				if got := strings.Count(logs.String(), phrase); got != failures {
					t.Fatalf("failure logs %d, want %d: %s", got, failures, &logs)
				}
				if got := strings.Count(logs.String(), "tool available"); got != recoveries {
					t.Fatalf("recovery logs %d, want %d: %s", got, recoveries, &logs)
				}
			}
			install := func() {
				t.Helper()
				script := "#!/bin/sh\nprintf '%s\\n' '" + tc.banner + "'\n"
				if err := os.WriteFile(path, []byte(script), 0o700); err != nil { //nolint:gosec,nolintlint // Executable test script in a temporary directory.
					t.Fatal(err)
				}
			}
			check(true, 1, 0)
			check(true, 1, 0)
			install()
			check(false, 1, 1)
			check(false, 1, 1)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			check(true, 2, 1)
			check(true, 2, 1)
			install()
			check(false, 2, 2)
			check(false, 2, 2)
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

func checkSkippedStatus(t *testing.T, h *holder, want map[string]int) {
	t.Helper()
	srv := server{views: h, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, path := range []string{"/api/status", "/api/v1/status"} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var got struct {
			Skipped map[string]int `json:"skipped_facts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || !reflect.DeepEqual(got.Skipped, want) {
			t.Fatalf("status %d %s, want %v", w.Code, w.Body.String(), want)
		}
	}
}

func TestSkippedFactsBelongToPublishedSnapshot(t *testing.T) {
	t.Parallel()
	h := newHolder()
	checkSkippedStatus(t, h, map[string]int{})
	all := anam.Facets{W: 12, Entries: []anam.Entry{
		entry(typeSession, `{"id":"good","at":"2026-01-02T10:00:00+11:00"}`),
		entry(typeEvent, `{"at":"2026-01-02T10:00:00+11:00"}`),
		entry(typeWeather, `{"time":"2026-01-02T10:00:00+11:00"}`),
	}}
	want := map[string]int{typeEvent: 1, typeWeather: 1}
	for _, typ := range facetTypes {
		for _, raw := range []string{`null`, `[]`, `42`, `"text"`} {
			all.Entries = append(all.Entries, entry(typ, raw))
			want[typ]++
		}
	}
	dead := entry(typeEvent, `null`)
	dead.Status = "retracted"
	all.Entries = append(all.Entries, dead)
	snap, err := buildSnapshot(all, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.facts[typeSession]) != 1 || len(snap.facts[typeEvent]) != 0 {
		t.Fatalf("facts: %v", snap.facts)
	}
	h.value.Store(&View{Snap: snap})
	checkSkippedStatus(t, h, want)
	clean := snapshotOf(t, map[string][]string{})
	h.value.Store(&View{Snap: clean})
	checkSkippedStatus(t, h, map[string]int{})
}
