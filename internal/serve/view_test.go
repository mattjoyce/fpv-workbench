package serve

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

func entry(typ, raw string) anam.Entry {
	return anam.Entry{Type: typ, Status: "admitted", Payload: json.RawMessage(raw)}
}
func TestSnapshotOwnsPayloadsAndRejectsPoison(t *testing.T) {
	t.Parallel()
	e := entry(typeSession, `{"id":"session:test","at":"2026-01-02T10:00:00+11:00","note":{"x":1}}`)
	s, err := buildSnapshot(anam.Facets{W: 9, Entries: []anam.Entry{e}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.Payload[0] = '!'
	f, ok := s.find(typeSession, "session:test")
	if !ok {
		t.Fatal("lost fact")
	}
	a := f.object()
	a["note"].(map[string]any)["x"] = 2
	if f.object()["note"].(map[string]any)["x"] != float64(1) {
		t.Fatal("object aliases snapshot")
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"id":"x","at":"bad"}`, `{"id":3}`, `{"id":"x","arms":[1]}`} {
		if _, err := buildSnapshot(anam.Facets{Entries: []anam.Entry{entry(typeSession, raw)}}, time.Now()); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
func TestSnapshotIncludesEndorsed(t *testing.T) {
	t.Parallel()
	e := entry(typeSite, `{"id":"site:test"}`)
	e.Status = "endorsed"
	s, err := buildSnapshot(anam.Facets{Entries: []anam.Entry{e}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.find(typeSite, "site:test"); !ok {
		t.Fatal("endorsed not live")
	}
}

func TestSnapshotRequiresOnlyJoinFields(t *testing.T) {
	t.Parallel()
	for _, e := range []anam.Entry{
		entry(typeWeather, `{"site_id":"site:test","time":"2026-01-02T09:00:00+11:00"}`),
		entry(typeEvent, `{"flight_id":"flight:test","at":"2026-01-02T10:00:00+11:00"}`),
		entry(typeFinding, `{"about":["session:test"]}`),
	} {
		t.Run(e.Type, func(t *testing.T) {
			t.Parallel()
			s, err := buildSnapshot(anam.Facets{Entries: []anam.Entry{e}}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if len(s.facts[e.Type]) != 1 {
				t.Fatal("lost payload without unused id")
			}
		})
	}
}

func TestSnapshotRejectsMissingWeatherJoinFields(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"time":"2026-01-02T09:00:00+11:00"}`,
		`{"site_id":"site:test"}`,
		`{"site_id":"site:test","time":"bad"}`,
	} {
		if _, err := buildSnapshot(anam.Facets{Entries: []anam.Entry{entry(typeWeather, raw)}}, time.Now()); err == nil {
			t.Errorf("accepted weather without usable join fields %s", raw)
		}
	}
}
