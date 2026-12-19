package propose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/events"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// explained builds the records of the rig and explains one id of it.
func explained(t *testing.T, r *recRig, id, kind string) (*ExplainReport, error) {
	t.Helper()
	b, _ := r.must()
	rep := &ExplainReport{Kind: kind, ID: id, Why: []string{}}
	return rep, b.explain(&Proposal{Report: *b.rep}, id, rep)
}

func TestExplainSaysWhatTheDetectorFoundHowTheKindWasGivenAndWhereTheClipIs(t *testing.T) {
	t.Parallel()
	rep, err := explained(t, newRecRig(t), knockID, "event")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != "proposed" || rep.Outcome != OutcomeNew || rep.Detected == nil || rep.Detected.Class != "knock" || rep.Detected.Thresholds == nil ||
		rep.Detected.Method == "" || rep.Mapping == nil || rep.Mapping.Kind != "crash" || rep.Mapping.Why == "" {
		t.Fatalf("%+v", rep)
	}
	if rep.Log == nil || rep.Log.Method != align.MethodThrottle || rep.Verdict == nil || !rep.Verdict.Sent || rep.Bar == nil {
		t.Errorf("the log's placement is not there: %+v", rep.Log)
	}
	if rep.Clip == nil || rep.Clip.Basis != "fitted-on-log" || len(rep.Clips) != 1 || rep.Proposed == nil || rep.OnAnam != nil || rep.Match != nil {
		t.Errorf("%+v", rep)
	}
	text := strings.Join(rep.Why, "\n")
	for _, want := range []string{events.Method, "marked inferred", "twelve digits"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

func TestExplainSaysWhyAnIdIsKeptAndWhatAnamHolds(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const legacy = "event:2026-12-12-pack-2-crash-054651"
	r.holdsRaw(TypeEvent, liveKnock(legacy, "crash", "minor", "knock, flew on"))
	rep, err := explained(t, r, legacy, "event")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Match == nil || rep.OnAnam == nil || rep.Outcome != OutcomeSupersede || rep.Kept == nil || rep.Detected.Class != "knock" {
		t.Fatalf("%+v", rep)
	}
	text := strings.Join(rep.Why, "\n")
	if !strings.Contains(text, "id is the one Anam already holds") || !strings.Contains(text, "what a person wrote or confirmed stands") {
		t.Errorf("%s", text)
	}
}

func TestExplainSaysAnEventWasHeldAndAnEventAnamHoldsThatIsNoLongerFound(t *testing.T) {
	t.Parallel()
	// Anam holds the knock's minted id for another log, so the detected knock cannot take it.
	r := newRecRig(t)
	clash := strings.Replace(liveKnock(knockID, "crash", "minor", "knock"), "bblog:"+boxHex+"/1", "bblog:ffffffffffff/1", 1)
	r.holdsRaw(TypeEvent, clash)
	rep, err := explained(t, r, knockID, "event")
	if err != nil || rep.Status != "held" || rep.Reason != ReasonIDClash {
		t.Fatalf("%v %+v", err, rep)
	}

	r = newRecRig(t)
	const gone = "event:2026-12-12-pack-1-knock-053800"
	r.holdsRaw(TypeEvent, strings.Replace(liveKnock(gone, "crash", "minor", "knock, flew on"), `"offset_s":20.1`, `"offset_s":33.3`, 1))
	rep, err = explained(t, r, gone, "event")
	if err != nil || rep.Status != "left" || rep.OnAnam == nil || !strings.Contains(strings.Join(rep.Why, " "), "retraction") {
		t.Fatalf("%v %+v", err, rep)
	}

	_, err = explained(t, newRecRig(t), "event:2026-12-12-ffffffffffff-1", "event")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestExplainAFlightNamesItsPackAndArms(t *testing.T) {
	t.Parallel()
	rep, err := explained(t, newRecRig(t), flightID, "flight")
	if err != nil || rep.Status != "proposed" || rep.Pack == nil || rep.Pack.Number != 1 || len(rep.Arms) != 2 || !strings.Contains(strings.Join(rep.Why, " "), "flight:<session>-pack-<n>") {
		t.Fatalf("%v %+v", err, rep)
	}
}

func TestExplainAPlacementOfTheAnalysisFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, typ := range RecordTypes {
		raw, err := os.ReadFile(filepath.Join("testdata", "definitions", typ+".json"))
		if err != nil {
			t.Fatal(err)
		}
		r.record.defs[typ] = string(raw)
	}
	p := r.mustPropose()
	series := video.Series{Info: video.Info{Width: 1920, Height: 1080, FPSNum: 60, FPSDen: 1}, Width: 160, Height: 90, Frames: 6000, Time: []int64{0}}
	series.DX, series.DY, series.Roll, series.Quality, series.Contrast = []float64{0}, []float64{0}, []float64{0}, []float64{0}, []float64{0}
	r.tr[clipPath] = series.File()
	in := r.in
	in.Align = r.report
	p, err := WithRecords(context.Background(), in, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, f := range p.Report.Facts {
		if f.Type == TypePlacement {
			id = f.ID
		}
	}
	rep := &ExplainReport{Kind: "placement", ID: id, Why: []string{}}
	if err := p.rec.explain(p, id, rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status != "proposed" || rep.Log == nil || rep.Verdict == nil || !rep.Verdict.Sent || rep.Proposed == nil || rep.Bar == nil || !strings.Contains(strings.Join(rep.Why, " "), "throttle-fit") {
		t.Errorf("%+v", rep)
	}
	if rep.OnAnam != nil {
		t.Errorf("nothing is held yet, but on_anam is %s", rep.OnAnam)
	}
	// Once Anam holds the placement, the report shows what it holds.
	r.record.holds(p)
	p2, err := Propose(context.Background(), r.in)
	if err != nil {
		t.Fatal(err)
	}
	p2, err = WithRecords(context.Background(), in, p2, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep = &ExplainReport{Kind: "placement", ID: id, Why: []string{}}
	if err := p2.rec.explain(p2, id, rep); err != nil {
		t.Fatal(err)
	}
	if rep.OnAnam == nil || rep.Outcome != OutcomeUnchanged || !strings.Contains(string(rep.OnAnam), "throttle-fit") {
		t.Errorf("what Anam holds is not shown: outcome %q on_anam %s", rep.Outcome, rep.OnAnam)
	}
	rep = &ExplainReport{Kind: "placement", ID: strings.Replace(id, "throttle-fit", "sticks-fit", 1), Why: []string{}}
	if err := p.rec.explain(p, rep.ID, rep); !errors.Is(err, ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestExplainFindsTheSessionOfAnIdFromAnamOrFromItsDate(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.holdsRaw(TypeFlight, `{"at":"2026-12-12T05:00:00.000+11:00","id":"flight:2026-12-12-pack-9","pack":9,"session_id":"session:2026-12-12-elsewhere","timing":{"basis":"synced"}}`)
	r.holdsRaw(TypeEvent, strings.Replace(liveKnock("event:2026-12-12-pack-9-knock-1", "crash", "minor", "k"), flightID, "flight:2026-12-12-pack-9", 1))
	got, err := findSession(t.Context(), r.record, t.TempDir(), "event:2026-12-12-pack-9-knock-1", "event", 5*time.Second)
	if err != nil || got != "2026-12-12-elsewhere" {
		t.Fatalf("%q %v", got, err)
	}
	// An id Anam does not hold: the one folder with the date.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "flights", "2026-12-14-peace-park"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err = findSession(t.Context(), r.record, root, "event:2026-12-14-aabbccddeeff-5", "event", 5*time.Second); err != nil || got != "2026-12-14-peace-park" {
		t.Fatalf("%q %v", got, err)
	}
	// Two folders of the date, or none, ask for --session.
	if err := os.MkdirAll(filepath.Join(root, "flights", "2026-12-14-yeo-park"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"event:2026-12-14-aabbccddeeff-5", "event:2026-01-01-aabbccddeeff-5"} {
		if _, err := findSession(t.Context(), r.record, root, id, "event", 5*time.Second); !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "--session") {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestExplainAHeldEventWithoutALogSaysHeld(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.log1.Method = align.MethodFirstRow
	const id = "event:2026-12-12-manual"
	r.holdsRaw(TypeEvent, strings.Replace(liveKnock(id, "crash", "minor", "seen on video"), `"log_id":"bblog:`+boxHex+`/1",`, "", 1))
	rep, err := explained(t, r, id, "event")
	if err != nil || rep.Status != "held" || rep.Reason != ReasonLogNotNamed || rep.OnAnam == nil {
		t.Fatalf("%v %+v", err, rep)
	}
}
