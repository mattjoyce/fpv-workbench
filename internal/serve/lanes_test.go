package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"golang.org/x/sys/unix"
)

func TestLanesReadOnlyWhileSlotHeld(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	store, err := jobs.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		q.Close()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	snap := fixture(t)
	tools := Tools{Decoder: Tool{Version: "invented-decoder"}}
	for _, typ := range []string{typeRadio, typeBlackbox} {
		id, kind := "tx:test", traces.KindRadio
		if typ == typeBlackbox {
			id, kind = "bb:first", traces.KindBlackbox
		}
		f, _ := snap.find(typ, id)
		key, err := telemetryKey(f, typ, tools)
		if err != nil {
			t.Fatal(err)
		}
		log := fixtureLog(t, typ == typeRadio)
		// A second log in the blackbox file must not leak into the first log's lanes.
		logs := []traces.Log{log}
		if typ == typeBlackbox {
			other := log
			other.Index = 3
			logs = append(logs, other)
		}
		m, err := q.Do(context.Background(), jobs.Job{Key: key, Run: func(_ context.Context, out *os.File) error {
			return traces.Write(out, traces.File{Kind: kind, Logs: logs})
		}}, false)
		if err != nil || m.Result != "ok" {
			t.Fatalf("publish %v %v", m, err)
		}
	}
	// Hold the real cross-process lock, independently of the request's queue.
	lock, err := os.OpenFile(filepath.Join(cache, "heavy.lock"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	counted := &countingQueue{jobQueue: q}
	srv := server{views: h, store: store, queue: counted, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, tc := range []struct {
		id, kind string
		count    int
	}{{"tx:test", traces.KindRadio, 4}, {"bb:first", traces.KindBlackbox, 4}} {
		path := "/api/v2/lanes?id=" + tc.id
		w := httptest.NewRecorder()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(ctx))
		cancel()
		if w.Code != 200 {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		var got lanesResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		want, err := quality.Bin(tc.kind, fixtureLog(t, tc.kind == traces.KindRadio))
		if err != nil {
			t.Fatal(err)
		}
		expected, err := json.Marshal(lanesResponse{Schema: quality.Schema, ID: tc.id, BinS: 1, Lanes: want})
		if err != nil {
			t.Fatal(err)
		}
		if w.Body.String() != string(expected) || len(got.Lanes) != tc.count {
			t.Fatalf("lanes %s", w.Body.String())
		}
		etag := w.Header().Get("ETag")
		if etag != fmt.Sprintf(`"%x"`, sha256.Sum256(w.Body.Bytes())) {
			t.Fatalf("etag %q", etag)
		}
		for _, validator := range []string{etag, `"other", W/` + etag, "*"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("If-None-Match", validator)
			cached := httptest.NewRecorder()
			srv.handler().ServeHTTP(cached, r)
			if cached.Code != 304 || cached.Body.Len() != 0 || cached.Header().Get("ETag") != etag {
				t.Fatalf("conditional %d %s", cached.Code, cached.Body.String())
			}
		}
		// A superseded placement cannot change a source-relative representation.
		typ := typeRadio
		if tc.kind == traces.KindBlackbox {
			typ = typeBlackbox
		}
		f := snap.facts[typ][0]
		f.At = "2026-01-02T10:00:05+11:00"
		snap.facts[typ][0] = f
		moved := httptest.NewRecorder()
		srv.handler().ServeHTTP(moved, httptest.NewRequest("GET", path, nil))
		if moved.Header().Get("ETag") != etag {
			t.Fatal("placement changed lanes")
		}
	}
	for path, code := range map[string]int{"/api/v2/lanes?id=bb:second": 404, "/api/v2/lanes?id=unknown": 404, "/api/v2/lanes": 400, "/api/v1/lanes?id=tx:test": 404} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	if counted.calls.Load() != 0 {
		t.Fatal("lane request started a job")
	}
}

func TestLanesMissingCache(t *testing.T) {
	t.Parallel()
	store, _ := testStore(t)
	snap := fixture(t)
	// This fact is known, but its content has no entry at all.
	f := snap.facts[typeRadio][0]
	f.File.SHA256 = strings.Repeat("f", 64)
	snap.facts[typeRadio][0] = f
	h := newHolder()
	h.value.Store(&View{Snap: snap})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/v2/lanes?id=tx:test", nil))
	if w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
