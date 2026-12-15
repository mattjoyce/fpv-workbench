package serve

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func testStore(t *testing.T) (*jobs.Store, *jobs.Queue) {
	t.Helper()
	store, err := jobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: 10 * time.Second, Restarts: 1, Window: time.Minute})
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
	return store, q
}
func fixtureLog(t *testing.T, radio bool) traces.Log {
	t.Helper()
	name := "blackbox"
	if radio {
		name = "radio"
	}
	b, err := os.ReadFile("testdata/v1/" + name + ".csv")
	if err != nil {
		t.Fatal(err)
	}
	var l traces.Log
	if radio {
		l, err = radiolog.Parse(strings.NewReader(string(b)))
	} else {
		l, err = blackbox.Parse(blackbox.Decoded{Index: 1, CSV: strings.NewReader(string(b))})
	}
	if err != nil {
		t.Fatal(err)
	}
	return l
}
func TestTelemetryGoldens(t *testing.T) {
	t.Parallel()
	bb, err := thinBlackbox("bb:first", "2026-01-02T10:00:00+11:00", fixtureLog(t, false))
	if err != nil {
		t.Fatal(err)
	}
	equalGolden(t, "bb", bb)
	tx, err := radioSeries("tx:test", "2026-01-02T10:00:00+11:00", fixtureLog(t, true))
	if err != nil {
		t.Fatal(err)
	}
	equalGolden(t, "tx", tx)
}
func TestTelemetryUsesExtractKeysAndCurrentPlacement(t *testing.T) {
	t.Parallel()
	store, q := testStore(t)
	snap := fixture(t)
	tools := Tools{Decoder: Tool{Version: "invented-decoder"}}
	for _, typ := range []string{typeBlackbox, typeRadio} {
		radio := typ == typeRadio
		id := "bb:first"
		job := extract.DecodeJob
		kind := traces.KindBlackbox
		if radio {
			id = "tx:test"
			job = extract.RadioJob
			kind = traces.KindRadio
		}
		f, _ := snap.find(typ, id)
		log := fixtureLog(t, radio)
		m, err := q.Do(context.Background(), jobs.Job{Key: extract.KeyFor(job, f.File.SHA256, tools.Decoder.Version), Run: func(_ context.Context, out *os.File) error {
			return traces.Write(out, traces.File{Kind: kind, Logs: []traces.Log{log}})
		}}, false)
		if err != nil || m.Result != "ok" {
			t.Fatalf("publish %v %v", m, err)
		}
	}
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for path, golden := range map[string]string{"/api/bb?id=bb:first": "bb", "/api/v1/tx?id=tx:test": "tx"} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		var got any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		equalGolden(t, golden, got)
	}
	ok, err := srv.hasCSV(snap.facts[typeBlackbox][0], tools)
	if err != nil || !ok {
		t.Fatalf("has_csv %v %v", ok, err)
	}
	// A newly built snapshot supersedes at while the content key stays identical.
	next := fixture(t)
	f := next.facts[typeBlackbox][0]
	f.At = "2026-01-02T10:00:05+11:00"
	next.facts[typeBlackbox][0] = f
	h.value.Store(&View{Snap: next, Tools: tools})
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/bb?id=bb:first", nil))
	var got struct {
		T []float64 `json:"t"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.T) == 0 || got.T[0] != 1767308405 {
		t.Fatalf("placement %s", w.Body.String())
	}
	for path, code := range map[string]int{"/api/bb": 500, "/api/tx?id=unknown": 404, "/api/bb?id=unknown": 404} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s %d", path, w.Code)
		}
	}
}
