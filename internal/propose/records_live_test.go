package propose

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

// liveSession is what Anam holds of a session's flights and events, by id.
func liveSession(t *testing.T, rec Record) (flights, evs map[string]anam.Entry) {
	t.Helper()
	got, err := rec.Facets(t.Context(), TypeFlight, TypeEvent)
	if err != nil {
		t.Fatal(err)
	}
	flights, evs = map[string]anam.Entry{}, map[string]anam.Entry{}
	for _, e := range got.Entries {
		var p struct {
			ID        string
			SessionID string `json:"session_id"`
			FlightID  string `json:"flight_id"`
		}
		if json.Unmarshal(e.Payload, &p) != nil {
			continue
		}
		switch {
		case e.Type == TypeFlight && p.SessionID == "session:"+parity:
			flights[p.ID] = e
		case e.Type == TypeEvent && strings.HasPrefix(p.FlightID, "flight:2026-12-12-"):
			evs[p.ID] = e
		}
	}
	return flights, evs
}

// The 12-12 events and flights against the live record, with nothing posted and
// nothing written. The detector finds the 39 events Anam holds, each takes the id
// Anam gave it (the hand-edited one too, so that no jolt is two facts), and what a
// person wrote or confirmed on any of them stands. What moves is what is measured,
// and only by what a better alignment moves it.
//
// The test holds to properties, and not to counts of supersessions, since those
// are what Anam holds at the moment: once the records are submitted a rerun is a
// no-op, and this still passes.
func TestLiveRecordsOf1212AreTheEventsAndFlightsOnAnam(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	rec := liveRecordForTest(t, cfg)
	p, err := Run(t.Context(), cfg, parity, Options{Version: "test", DryRun: true})
	if err != nil {
		t.Fatalf("%v\n%+v", err, p.Report)
	}
	rr := p.Report.Records
	if rr == nil || p.Records == nil {
		t.Fatal("no records proposal")
	}
	flights, evs := liveSession(t, rec)
	if len(flights) != 5 || len(evs) != 39 {
		t.Fatalf("Anam holds %d flights and %d events of 12-12, the card counted 5 and 39", len(flights), len(evs))
	}
	if rr.Events.Matched != 39 || rr.Events.Minted != 0 || rr.Events.Held != 0 || rr.Flights.Matched != 5 || rr.Flights.Minted != 0 || len(rr.NotFound) != 0 {
		t.Fatalf("%+v %+v not found %+v", rr.Events, rr.Flights, rr.NotFound)
	}
	for typ, want := range map[string]int{TypeFlight: 5, TypeEvent: 39} {
		c := p.Report.Summary[typ]
		t.Logf("%-22s new %2d supersede %2d unchanged %2d", typ, c.New, c.Supersede, c.Unchanged)
		if c.New != 0 || c.New+c.Supersede+c.Unchanged != want {
			t.Errorf("%s: %+v", typ, c)
		}
	}
	if len(p.Report.Files) != 2 || p.Report.Files[1].Source != SourceRecords || p.Report.Files[1].Lines != 44 {
		t.Fatalf("%+v", p.Report.Files)
	}

	// Every proposed id is one Anam holds, and its judged fields are Anam's.
	mine := lines(&Proposal{Bytes: p.Records.Bytes})
	if len(mine) != 44 {
		t.Fatalf("%d lines", len(mine))
	}
	for _, l := range mine {
		held, ok := flights[l.id]
		judged := flightJudged
		if l.typ == TypeEvent {
			held, ok = evs[l.id]
			judged = eventJudged
		}
		if !ok {
			t.Errorf("%s %s is not on Anam: a second fact", l.typ, l.id)
			continue
		}
		var now, was map[string]json.RawMessage
		_ = json.Unmarshal(l.payload, &now)
		_ = json.Unmarshal(held.Payload, &was)
		for _, k := range judged {
			if a, b := now[k], was[k]; !bytes.Equal(a, b) {
				t.Errorf("%s: the judged field %s is %s and Anam holds %s", l.id, k, a, b)
			}
		}
	}

	// The hand-edited event: id, kind, severity, title and the note that says how it
	// got there are all still what Anam holds.
	const edited = "event:2026-12-12-pack-2-crash-054651"
	var got, was map[string]any
	for _, l := range mine {
		if l.id == edited {
			_ = json.Unmarshal(l.payload, &got)
		}
	}
	_ = json.Unmarshal(evs[edited].Payload, &was)
	for _, k := range []string{"kind", "severity", "title", "note", "inferred"} {
		if got[k] == nil || got[k] != was[k] {
			t.Errorf("%s: %v, Anam holds %v", k, got[k], was[k])
		}
	}
	if got["kind"] != "crash" || got["title"] != "knock, flew on" || !strings.Contains(got["note"].(string), "The id keeps its first name.") {
		t.Errorf("%v", got)
	}

	// Only measured fields change, and by what a better alignment moves them.
	measured := append(slices.Clone(eventMeasured), flightMeasured...)
	for _, f := range p.Report.Facts {
		if f.Type != TypeEvent && f.Type != TypeFlight {
			continue
		}
		for _, c := range f.Changes {
			top := strings.Split(strings.TrimPrefix(c.Path, "/"), "/")[0]
			if !slices.Contains(measured, top) {
				t.Errorf("%s: %s changes, and it is not a measured field", f.ID, c.Path)
			}
			if c.Path == "/at" && c.DeltaMs != nil && (*c.DeltaMs < -20 || *c.DeltaMs > 20) {
				t.Errorf("%s moved by %d ms", f.ID, *c.DeltaMs)
			}
		}
	}
	// The judged fields are said to be kept, and the 12-12 judgement is the only
	// source of notes: the session file names no event.
	if len(rr.UnusedJudgement) != 0 {
		t.Errorf("%v", rr.UnusedJudgement)
	}
	t.Logf("kept on %d events; carried %+v", len(rr.Kept), p.Report.Carried)
}

// A second run reads everything again and gives the same bytes.
func TestTwoLiveRunsOfTheRecordsGiveTheSameBytes(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	liveRecordForTest(t, cfg)
	a, err := Run(t.Context(), cfg, parity, Options{Version: "test", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Run(t.Context(), cfg, parity, Options{Version: "test", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Records.Bytes, b.Records.Bytes) || !bytes.Equal(a.Bytes, b.Bytes) {
		t.Error("two runs differ")
	}
}
