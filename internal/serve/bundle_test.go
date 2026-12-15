package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

func fixture(t *testing.T) *Snapshot {
	t.Helper()
	b, err := os.ReadFile("testdata/v1/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var record map[string][]json.RawMessage
	if err := json.Unmarshal(b, &record); err != nil {
		t.Fatal(err)
	}
	all := anam.Facets{W: 42}
	for _, typ := range facetTypes {
		for _, raw := range record[typ] {
			all.Entries = append(all.Entries, entry(typ, string(raw)))
		}
	}
	s, err := buildSnapshot(all, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func equalGolden(t *testing.T, name string, got any) {
	t.Helper()
	b, err := os.ReadFile("testdata/v1/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var want, value any
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("%s differs\ngot %s\nwant %s", name, encoded, b)
	}
}
func TestSessionGoldensAndImmutableBundles(t *testing.T) {
	t.Parallel()
	s := fixture(t)
	before, _ := json.Marshal(s.facts)
	list, err := sessionList(s)
	if err != nil {
		t.Fatal(err)
	}
	equalGolden(t, "sessions", list)
	for range 2 {
		b, err := bundle(s, "session:test", func(fact) (bool, error) { return true, nil })
		if err != nil {
			t.Fatal(err)
		}
		equalGolden(t, "session", b)
	}
	after, _ := json.Marshal(s.facts)
	if !bytes.Equal(before, after) {
		t.Fatal("bundle edited snapshot")
	}
}
func TestSessionRoutesAndQuerySemantics(t *testing.T) {
	t.Parallel()
	h := newHolder()
	h.value.Store(&View{Snap: fixture(t)})
	srv := server{views: h, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for path, code := range map[string]int{"/api/sessions": 200, "/api/v1/sessions": 200, "/api/session?id=missing&id=session:test&id=": 200, "/api/session?id=session:test&id=missing": 500, "/api/session": 500, "/api/session?id=unknown": 500} {
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
}
