package propose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
	"github.com/mattjoyce/fpv-workbench/internal/writer"
)

var regexpEventID = regexp.MustCompile(`^event:[a-z0-9][a-z0-9-]*$`)

var (
	boxHex     = boxSHA[:12]
	clipHex    = clipSHA[:12]
	blockedHex = blockedSHA[:12]
	flightID   = "flight:" + sessionName + "-pack-1"
	knockID    = "event:2026-12-12-" + boxHex + "-20000"
	crashID    = "event:2026-12-12-" + boxHex + "-57000"
	turtleID   = "event:2026-12-12-" + boxHex + "-2-0"
	blockedID  = "event:2026-12-12-" + blockedHex + "-0"
	// Each arm gives an arm and a disarm, named for their log and offset like the rest
	// and for their kind after it, since the arm is at the turtle's millisecond.
	arm1ID    = "event:2026-12-12-" + boxHex + "-0-arm"
	disarm1ID = "event:2026-12-12-" + boxHex + "-60000-disarm"
	arm2ID    = "event:2026-12-12-" + boxHex + "-2-0-arm"
	disarm2ID = "event:2026-12-12-" + boxHex + "-2-10000-disarm"
	// The ids the events of the first four classes had before arms and disarms were events.
	earlierIDs = []string{knockID, crashID, turtleID, blockedID}
)

func TestAFirstProposalNamesNewEventsForTheirLogAndOffsetAndMarksThemInferred(t *testing.T) {
	t.Parallel()
	b, rep := newRecRig(t).must()
	got := payloads(t, b)
	for _, id := range append([]string{flightID, arm1ID, disarm1ID, arm2ID, disarm2ID}, earlierIDs...) {
		if got[id] == nil {
			t.Fatalf("no %s among %v", id, keysOf(got))
		}
	}
	// The turtle flip is detected and waits: the test definition does not name its kind.
	if len(got) != 9 {
		t.Fatalf("%d facts: %v", len(got), keysOf(got))
	}
	if c := rep.Summary[TypeEvent]; c != (Counts{New: 8}) {
		t.Errorf("events %+v", c)
	}
	if c := rep.Summary[TypeFlight]; c != (Counts{New: 1}) {
		t.Errorf("flights %+v", c)
	}

	k := got[knockID]
	for field, want := range map[string]any{"kind": "crash", "severity": "minor", "title": "knock, flew on", "flight_id": flightID,
		"log_id": "bblog:" + boxHex + "/1", "recording_id": "rec:" + clipHex, "inferred": true, "offset_s": 20.0, "video_time_s": 25.0} {
		if !reflect.DeepEqual(k[field], want) {
			t.Errorf("knock %s = %v, want %v", field, k[field], want)
		}
	}
	if note, _ := k["note"].(string); !strings.Contains(note, "not yet checked on video") || !strings.Contains(note, events.Method) {
		t.Errorf("note %q", note)
	}
	if !reflect.DeepEqual(k["evidence"], []any{"blackbox"}) || !reflect.DeepEqual(k["timing"], map[string]any{"basis": "inherited"}) {
		t.Errorf("evidence %v timing %v", k["evidence"], k["timing"])
	}
	if v, _ := k["values"].(map[string]any); v["jolts"] != 1.0 || v["peak_g"] != 6.1 || v["width_ms"] != 20.0 {
		t.Errorf("values %v", k["values"])
	}
	if c := got[crashID]; c["kind"] != "crash" || c["severity"] != "major" || c["title"] != "crash, ended upside down" {
		t.Errorf("crash %v", c)
	}
	if tu := got[turtleID]; tu["kind"] != "turtle" || tu["duration_s"] != 10.0 || tu["offset_s"] != 0.0 || tu["log_id"] != "bblog:"+boxHex+"/2" {
		t.Errorf("turtle %v", tu)
	}
	bl := got[blockedID]
	if bl["kind"] != "rearm-attempt" || bl["inferred"] != nil || bl["note"] != nil || bl["log_id"] != "txlog:"+blockedHex ||
		!reflect.DeepEqual(bl["evidence"], []any{"radio-log"}) || bl["flight_id"] != flightID {
		t.Errorf("blocked %v", bl)
	}
	// A class with no kind is a suggestion and never a line (review 4.1 H3).
	for _, class := range []events.Class{events.TurtleFlip} {
		if !slices.ContainsFunc(rep.Records.Suggestions, func(s events.Suggestion) bool { return s.Class == class && s.Found > 0 }) {
			t.Errorf("no suggestion for %s: %+v", class, rep.Records.Suggestions)
		}
	}
	if !slices.ContainsFunc(rep.Records.Suggestions, func(s events.Suggestion) bool { return s.Class == events.ModeChange }) {
		t.Error("mode-change is not among the suggestions")
	}

	f := got[flightID]
	if f["session_id"] != "session:"+sessionName || f["pack"] != 1.0 || f["armed_s"] != 70.0 || f["armed_s_complete"] != true {
		t.Errorf("flight %v", f)
	}
	if !reflect.DeepEqual(f["arms"], []any{map[string]any{"log_id": "bblog:" + boxHex + "/1", "role": "flight"}, map[string]any{"log_id": "bblog:" + boxHex + "/2", "role": "turtle"}}) {
		t.Errorf("arms %v", f["arms"])
	}
	if !reflect.DeepEqual(f["recordings"], []any{map[string]any{"recording_id": "rec:" + clipHex, "log_id": "bblog:" + boxHex + "/1", "arm_at_s": 5.0, "covers": "whole"}}) {
		t.Errorf("recordings %v", f["recordings"])
	}
	if f["at"] != stamp(recStart, "+11:00") || f["ended_at"] != stamp(recStart+65_000+10_000, "+11:00") {
		t.Errorf("at %v ended %v", f["at"], f["ended_at"])
	}
	if !reflect.DeepEqual(f["timing"], map[string]any{"basis": "synced", "note": "First arm and last disarm from the blackbox placed on the radio clock."}) {
		t.Errorf("timing %v", f["timing"])
	}
}

func keysOf[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestTheFileHasTheAnalysisFilesHeaderAndIsTheRecordsSource(t *testing.T) {
	t.Parallel()
	b, rep := newRecRig(t).must()
	text := string(b.bytes)
	for _, want := range []string{"// source: fpv-records\n", "// watermark: 453\n", "// workbench: test\n", "// session: session:" + sessionName + "\n", "// definitions: activity.flight v1, activity.flight-event v1\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if b.rel != "2026-12-12/workbench-"+sessionName+"-fpv-records.jsonl" || len(rep.Files) != 1 || rep.Files[0].Source != SourceRecords || rep.Files[0].Lines != 9 {
		t.Errorf("%s %+v", b.rel, rep.Files)
	}
	if err := writer.Allowed(b.rel); err != nil {
		t.Error(err)
	}
	// Flights come before the events that name them, and the events are in time.
	var types []string
	for _, l := range b.lines {
		types = append(types, l.typ)
	}
	if types[0] != TypeFlight {
		t.Errorf("the first line is %s", types[0])
	}
}

func TestARerunAgainstItsOwnSubmissionChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	first, _ := r.must()
	r.holdsRecords(first)
	again, rep := r.must()
	if withoutHeld(first.bytes) != withoutHeld(again.bytes) {
		t.Fatal("a rerun is not the same bytes")
	}
	for typ, want := range map[string]Counts{TypeFlight: {Unchanged: 1}, TypeEvent: {Unchanged: 8}} {
		if c := rep.Summary[typ]; c != want {
			t.Errorf("%s %+v, want %+v", typ, c, want)
		}
	}
	// Every id was found again by where it is, and none is new.
	if rep.Records.Events.Matched != 8 || rep.Records.Events.Minted != 0 || rep.Records.Flights.Matched != 1 {
		t.Errorf("%+v %+v", rep.Records.Events, rep.Records.Flights)
	}
}

// The lesson of 12-12, review H2: the radio-clock time moves when alignment
// improves, and an id must not move with it.
func TestABetterAlignmentMovesTheTimeAndNotTheId(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	first, _ := r.must()
	r.holdsRecords(first)
	r.log1.StartMs += 8
	r.log2.StartMs += 8
	moved, rep := r.must()
	if !reflect.DeepEqual(keysOf(payloads(t, first)), keysOf(payloads(t, moved))) {
		t.Fatalf("the ids changed: %v and %v", keysOf(payloads(t, first)), keysOf(payloads(t, moved)))
	}
	if rep.Summary[TypeEvent].New != 0 {
		t.Errorf("a new event: %+v", rep.Summary[TypeEvent])
	}
	f := factOf(rep, knockID)
	if f.Outcome != OutcomeSupersede || len(f.Changes) == 0 || f.Changes[0].Path != "/at" || f.Changes[0].Kind != "time" || *f.Changes[0].DeltaMs != 8 {
		t.Errorf("knock %+v", f)
	}
	// A radio log's event is not on the log's placement, and does not move.
	if o := factOf(rep, blockedID).Outcome; o != OutcomeUnchanged {
		t.Errorf("blocked %s", o)
	}
}

const handEditedNote = "Published at first as a crash; reclassed as a knock: the crash that ended the arm came 2.6 s later. The id keeps its first name."

// liveKnock is an event on Anam at the knock's place, as the 12-12 events are.
func liveKnock(id, kind, severity, title string) string {
	return fmt.Sprintf(`{"at":"2026-12-12T05:37:54.450+11:00","detail":"Jolt of 4.8 g (22 ms wide at half peak), then flying went on.","evidence":["blackbox"],"flight_id":%q,"id":%q,`+
		`"inferred":true,"kind":%q,"log_id":"bblog:%s/1","note":%q,"offset_s":20.1,"recording_id":"rec:%s","severity":%q,"timing":{"basis":"inherited"},"title":%q,`+
		`"values":{"jolts":1,"peak_g":4.8,"width_ms":22},"video_time_s":25.1}`, flightID, id, kind, boxHex, handEditedNote, clipHex, severity, title)
}

// The event the detector calls a knock has `crash` in its id, a title that says
// knock and a note that is the only record of how it got there. Matching by place
// finds it, so it does not become a second fact, and what a person wrote stands.
func TestTheHandEditedEventKeepsItsIdAndItsJudgedFieldsAndIsNotASecondFact(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const legacy = "event:2026-12-12-pack-2-crash-054651"
	r.holdsRaw(TypeEvent, liveKnock(legacy, "crash", "minor", "knock, flew on"))
	b, rep := r.must()
	got := payloads(t, b)
	if got[knockID] != nil {
		t.Fatalf("a second fact for one jolt: %v", keysOf(got))
	}
	if n := rep.Summary[TypeEvent].New; n != 7 {
		t.Errorf("%d new events, want the other seven", n)
	}
	e := got[legacy]
	if e == nil {
		t.Fatalf("the event is not proposed under its own id: %v", keysOf(got))
	}
	for field, want := range map[string]any{"kind": "crash", "severity": "minor", "title": "knock, flew on", "note": handEditedNote, "inferred": true} {
		if e[field] != want {
			t.Errorf("%s = %v, want %v", field, e[field], want)
		}
	}
	// The measured fields are the evidence's.
	if e["offset_s"] != 20.0 || e["at"] != stamp(recStart+20_000, "+11:00") {
		t.Errorf("offset %v at %v", e["offset_s"], e["at"])
	}
	f := factOf(rep, legacy)
	if f.Outcome != OutcomeSupersede {
		t.Errorf("%+v", f)
	}
	for _, c := range f.Changes {
		if slices.Contains([]string{"/kind", "/severity", "/title", "/note", "/evidence", "/inferred"}, c.Path) {
			t.Errorf("a judged field would change: %+v", c)
		}
	}
	m := rep.Records.Matches
	i := slices.IndexFunc(m, func(x Match) bool { return x.ID == legacy })
	if i < 0 || m[i].Basis != basisOffset || m[i].DistanceS == nil || *m[i].DistanceS != 0.1 {
		t.Errorf("%+v", m)
	}
	if rep.Records.Events.Matched != 1 || rep.Records.Events.Minted != 7 {
		t.Errorf("%+v", rep.Records.Events)
	}
}

// What a person set on an event Anam holds stands even where the detector says
// otherwise. A correction of a kind is Matt's, and is his to supersede with.
func TestAJudgedSeverityAndTitleOnAnamStandAgainstTheDetectorAndAreReported(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const id = "event:2026-12-12-pack-1-knock-053754"
	r.holdsRaw(TypeEvent, liveKnock(id, "crash", "major", "tumbled and flew on"))
	b, rep := r.must()
	e := payloads(t, b)[id]
	if e["kind"] != "crash" || e["severity"] != "major" || e["title"] != "tumbled and flew on" {
		t.Errorf("%v", e)
	}
	i := slices.IndexFunc(rep.Records.Kept, func(k Kept) bool { return k.ID == id })
	if i < 0 {
		t.Fatalf("nothing kept: %+v", rep.Records.Kept)
	}
	want := []Differ{{"severity", "major", "minor"}, {"title", "tumbled and flew on", "knock, flew on"}}
	if !reflect.DeepEqual(rep.Records.Kept[i].Differ, want) {
		t.Errorf("%+v", rep.Records.Kept[i].Differ)
	}
}

// The session file speaks last, for an event that is new and one that is not.
func TestTheSessionFilesJudgementIsTheTitleDetailAndNoteAndSpeaksLast(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const legacy = "event:2026-12-12-pack-2-crash-054651"
	r.holdsRaw(TypeEvent, liveKnock(legacy, "crash", "minor", "knock, flew on"))
	r.in.Meta = &session.Metadata{Version: 1, Judgement: map[string]session.Judgement{
		crashID:                           {Title: "hit the gate", Summary: "Clipped the gate frame at speed.", Note: "Seen on video."},
		legacy:                            {Note: "An older note from the session file."},
		flightID:                          {Summary: "Two arms.", Outcome: "crashed", Note: "Pack one."},
		"event:2026-12-12-0000000000aa-0": {Title: "a typo"},
	}}
	b, rep := r.must()
	got := payloads(t, b)
	if c := got[crashID]; c["title"] != "hit the gate" || c["detail"] != "Clipped the gate frame at speed." || c["note"] != "Seen on video." {
		t.Errorf("%v", c)
	}
	// What a person wrote on Anam is not undone by the session file: the hand-edited
	// event keeps the note that says how it was reclassed, and the clash is reported.
	if got[legacy]["note"] != handEditedNote || got[legacy]["title"] != "knock, flew on" {
		t.Errorf("%v", got[legacy])
	}
	if want := []Conflict{{Type: TypeEvent, ID: legacy, Field: "note", Anam: handEditedNote, Session: "An older note from the session file."}}; !reflect.DeepEqual(rep.Records.Conflicts, want) {
		t.Errorf("%+v", rep.Records.Conflicts)
	}
	if f := got[flightID]; f["summary"] != "Two arms." || f["outcome"] != "crashed" || f["note"] != "Pack one." {
		t.Errorf("%v", f)
	}
	if !reflect.DeepEqual(rep.Records.UnusedJudgement, []string{"event:2026-12-12-0000000000aa-0"}) {
		t.Errorf("%v", rep.Records.UnusedJudgement)
	}
	// A title or a summary is a judgement in somebody's name: it is listed so that the
	// caller asks Matt before it submits (review Q4). Flight outcomes and notes also need approval.
	if want := []string{flightID, crashID}; !reflect.DeepEqual(rep.Records.NeedsOK, want) {
		t.Errorf("needs ok %v, want %v", rep.Records.NeedsOK, want)
	}
	if rep.Records.W != 453 {
		t.Errorf("W %d", rep.Records.W)
	}
	// Without the judgement a new event's title is the detector's default.
	plain, _ := newRecRig(t).must()
	if payloads(t, plain)[crashID]["title"] != "crash, ended upside down" {
		t.Error("no default title")
	}
}

func TestAnEventAnamHoldsThatTheDetectorNoLongerFindsIsLeftAloneAndSaid(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const gone = "event:2026-12-12-pack-1-knock-053800"
	r.holdsRaw(TypeEvent, strings.Replace(liveKnock(gone, "crash", "minor", "knock, flew on"), `"offset_s":20.1`, `"offset_s":33.3`, 1))
	b, rep := r.must()
	if payloads(t, b)[gone] != nil {
		t.Error("an event the detector does not find was proposed")
	}
	if len(rep.Records.NotFound) != 1 || rep.Records.NotFound[0].ID != gone {
		t.Errorf("%+v", rep.Records.NotFound)
	}
	// The knock it was 13 s from is a new event, not a match.
	if payloads(t, b)[knockID] == nil {
		t.Error("the knock did not get an id of its own")
	}
}

func TestAnEventOfAnotherSessionIsNeitherMatchedNorReported(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	other := strings.NewReplacer(boxHex, "ffffffffffff", flightID, "flight:2026-12-11-pack-1").Replace(liveKnock("event:2026-12-11-x", "crash", "minor", "knock"))
	r.holdsRaw(TypeEvent, other)
	b, rep := r.must()
	if len(rep.Records.NotFound) != 0 || payloads(t, b)[knockID] == nil {
		t.Errorf("%+v", rep.Records)
	}
}

func TestALogThatIsNotPlacedOrWhosePlacementIsHeldHoldsItsEventsAndLeavesItsArmOutOfTheFlight(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.log2.Method = align.MethodFirstRow // a guess is never sent (review 3.3 H3)
	b, rep := r.must()
	got := payloads(t, b)
	if got[turtleID] != nil {
		t.Error("an event of a held log was proposed")
	}
	i := slices.IndexFunc(rep.Held, func(h Held) bool { return h.Reason == ReasonLogHeld && h.Kind == "event" })
	if i < 0 {
		t.Fatalf("%+v", rep.Held)
	}
	f := got[flightID]
	if arms, _ := f["arms"].([]any); len(arms) != 1 || f["armed_s"] != 60.0 || f["armed_s_complete"] != false {
		t.Errorf("%v", f)
	}

	// A log align did not place has no instant, so its events have none.
	r = newRecRig(t)
	ar := r.align()
	ar.Results[2].Placements = []align.Placement{r.log1}
	ar.Results[2].Unplaced = []align.Unplaced{{Log: 2, Reason: "no fit"}}
	ar.Results[2].Status = align.StatusFailed
	ar.Results[2].Reason = "1 of 2 logs could not be placed"
	r.in.Align = ar
	rep2 := r.rep
	rep2.Definitions, rep2.Summary = map[string]int{}, map[string]Counts{}
	b2, err := buildRecords(context.Background(), r.in, &rep2)
	if err != nil {
		t.Fatal(err)
	}
	if payloads(t, b2)[turtleID] != nil || !slices.ContainsFunc(rep2.Held, func(h Held) bool { return h.Reason == ReasonNotPlaced }) {
		t.Errorf("%+v", rep2.Held)
	}
}

func TestAPackThatNoFlightCanBeMadeOfHoldsItsEvents(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.rep.Facts = nil // neither log's fact is on the record, so no arm can be named
	b, rep := r.must()
	if len(b.lines) != 0 || len(b.bytes) != 0 {
		t.Errorf("%d lines", len(b.lines))
	}
	reasons := map[string]int{}
	for _, h := range rep.Held {
		reasons[h.Reason]++
	}
	if reasons[ReasonNoFlight] < 1 {
		t.Errorf("%v", reasons)
	}
}

func TestPacksThatDisagreeWithTheSessionFileProposeNoFlightAndNoEvent(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	ar := r.align()
	ar.Packs.Status, ar.Packs.Reason = "disagree", "the session file lists 2 packs and the logs show 1"
	r.in.Align = ar
	rep := r.rep
	rep.Definitions, rep.Summary = map[string]int{}, map[string]Counts{}
	b, err := buildRecords(context.Background(), r.in, &rep)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.lines) != 0 || !slices.ContainsFunc(rep.Held, func(h Held) bool { return h.Reason == ReasonPacksDisagree }) {
		t.Errorf("%d lines, %+v", len(b.lines), rep.Held)
	}
}

func TestAFlightAnamHoldsKeepsItsIdAndItsJudgedFields(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const id = "flight:2026-12-12-pack-7"
	r.holdsRaw(TypeFlight, fmt.Sprintf(`{"armed_s":999.0,"arms":[{"log_id":"bblog:%s/1","role":"recovery","inferred":true}],"at":"2026-12-12T05:00:00.000+11:00","craft":"item:air75",`+
		`"id":%q,"outcome":"landed","pack":7,"purpose":"practice","session_id":"session:%s","summary":"One good flight.","timing":{"basis":"synced"}}`, boxHex, id, sessionName))
	b, rep := r.must()
	got := payloads(t, b)
	if got[flightID] != nil {
		t.Fatalf("a second flight for one pack: %v", keysOf(got))
	}
	f := got[id]
	for field, want := range map[string]any{"craft": "item:air75", "outcome": "landed", "purpose": "practice", "summary": "One good flight.", "pack": 1.0, "armed_s": 70.0} {
		if f[field] != want {
			t.Errorf("%s = %v, want %v", field, f[field], want)
		}
	}
	arms, _ := f["arms"].([]any)
	if first, _ := arms[0].(map[string]any); first["role"] != "recovery" || first["inferred"] != true {
		t.Errorf("the role and inference a person gave an arm do not stand: %v", arms)
	}
	// The events follow it.
	if got[knockID]["flight_id"] != id {
		t.Errorf("%v", got[knockID])
	}
	if rep.Records.Flights.Matched != 1 || rep.Records.Flights.Minted != 0 {
		t.Errorf("%+v", rep.Records.Flights)
	}
}

func TestAFlightIdThatAnamHoldsForOtherArmsIsNotTakenOver(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.holdsRaw(TypeFlight, fmt.Sprintf(`{"arms":[{"log_id":"bblog:ffffffffffff/1"}],"at":"2026-12-12T05:00:00.000+11:00","id":%q,"pack":1,"session_id":"session:%s","timing":{"basis":"synced"}}`, flightID, sessionName))
	b, rep := r.must()
	if len(b.lines) != 0 {
		t.Errorf("%v", keysOf(payloads(t, b)))
	}
	if !slices.ContainsFunc(rep.Held, func(h Held) bool { return h.Reason == ReasonFlightIDTaken }) {
		t.Errorf("%+v", rep.Held)
	}
}

func TestTwoTurtlesAtTheStartOfTwoLogsOfOneFileAreTwoFacts(t *testing.T) {
	t.Parallel()
	src := func(log int) events.Source {
		return events.Source{Type: "blackbox", File: boxPath, SHA256: boxSHA, Log: log}
	}
	if a, b := mintEventID("2026-12-12", src(1), "turtle", 0), mintEventID("2026-12-12", src(2), "turtle", 0); a == b ||
		a != "event:2026-12-12-"+boxHex+"-0" || b != "event:2026-12-12-"+boxHex+"-2-0" {
		t.Errorf("%s %s", a, b)
	}
	for _, id := range []string{mintEventID("2026-12-12", src(1), "turtle", 104312), mintEventID("2026-12-12", src(9), "turtle", 5), "event:2026-12-12-pack-2-crash-054651"} {
		if !regexpEventID.MatchString(id) {
			t.Errorf("%s is not an id Anam admits", id)
		}
	}
}

func TestAnamNotAnsweringWritesNoRecordsAndNoAnalysisFileEither(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.record.down = errors.New("connection refused")
	r.in.Align = r.align()
	rep := r.rep
	rep.Definitions, rep.Summary = map[string]int{}, map[string]Counts{}
	p := &Proposal{Report: rep, Rel: "2026-12-12/workbench-x-fpv-analysis.jsonl", Bytes: []byte("{}\n")}
	p, err := WithRecords(context.Background(), r.in, p, nil)
	if !errors.Is(err, ErrNotAnswering) || len(p.Bytes) != 0 || p.Records != nil || p.Report.OK {
		t.Fatalf("%v %v", err, p)
	}
}

func TestATableThatTheLiveDefinitionRefusesStopsBothFiles(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.record.defs[TypeEvent] = strings.Replace(r.record.defs[TypeEvent], `"turtle",`, ``, 1)
	_, _, err := r.records()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "turtle") {
		t.Fatalf("%v", err)
	}
}

func TestACommittedRecordsFileIsWrittenOnceAndLeftAlone(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.in.Align = r.align()
	rep := r.rep
	rep.Definitions, rep.Summary = map[string]int{}, map[string]Counts{}
	p, err := WithRecords(context.Background(), r.in, &Proposal{Report: rep}, nil)
	if err != nil || p.Records == nil {
		t.Fatalf("%v %+v", err, p.Records)
	}
	w, err := writer.New(t.TempDir(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Commit(w); err != nil || p.Report.Files[0].Outcome != string(writer.Written) {
		t.Fatalf("%v %+v", err, p.Report.Files)
	}
	if err := p.Commit(w); err != nil || p.Report.Files[0].Outcome != string(writer.Unchanged) {
		t.Fatalf("%v %+v", err, p.Report.Files)
	}
}

func TestNoRecordsPayloadTypeHasAFloat(t *testing.T) {
	t.Parallel()
	for _, v := range []any{FlightEvent{}, Flight{}} {
		if err := wire.NoFloats(reflect.TypeOf(v)); err != nil {
			t.Errorf("%T: %v", v, err)
		}
	}
}

func TestTheJudgedAndMeasuredFieldsOfAnEventAreTheWholeOfItsSchema(t *testing.T) {
	t.Parallel()
	for typ, lists := range map[string][][]string{TypeEvent: {eventMeasured, eventJudged}, TypeFlight: {flightMeasured, flightJudged}} {
		var props struct {
			Schema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schema"`
		}
		text, err := os.ReadFile(filepath.Join("testdata", "definitions", typ+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(text, &props); err != nil {
			t.Fatal(err)
		}
		var all []string
		for _, l := range lists {
			all = append(all, l...)
		}
		for name := range props.Schema.Properties {
			if !slices.Contains(all, name) {
				t.Errorf("%s: the field %s is neither measured nor judged", typ, name)
			}
		}
		for _, name := range all {
			if _, ok := props.Schema.Properties[name]; !ok {
				t.Errorf("%s: %s is not in the definition", typ, name)
			}
		}
	}
}

func TestAnEventWithNoTitleOfItsOwnIsNamedForItsKind(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	b, _ := r.must()
	e := b.facts[crashID].Detected
	blank := *e
	blank.Title, blank.Kind = "", "failed-takeoff"
	if got := b.measureEvent("event:2026-12-12-aa-1", flightID, "bblog:aa/1", blank).Title; got != "failed takeoff" {
		t.Errorf("%q", got)
	}
}

// failing is a cache that cannot read one file.
type failing struct {
	fakeTraces
	path string
	err  error
}

func (f failing) Read(ctx context.Context, ev session.Evidence) (traces.File, error) {
	if ev.Path == f.path {
		return traces.File{}, f.err
	}
	return f.fakeTraces.Read(ctx, ev)
}

// A file the detector cannot read leaves its events missing, so the proposal is
// not whole: a failure no retry would fix still writes the rest and is not ok
// (exit 1), and one a retry may fix writes nothing (exit 3), as the analysis
// proposal does for a file that failed.
func TestAFileTheDetectorCannotReadMakesTheProposalPartialOrStopsIt(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.in.Traces = failing{r.in.Traces.(fakeTraces), blockedPath, errors.New("the traces are damaged")}
	b, rep, err := r.records()
	if !errors.Is(err, ErrIncomplete) || !errors.Is(err, ErrPartial) || errors.Is(err, ErrRetryable) {
		t.Fatalf("%v", err)
	}
	if b == nil || len(b.bytes) == 0 || payloads(t, b)[knockID] == nil || payloads(t, b)[blockedID] != nil {
		t.Errorf("the rest of the session was not proposed: %v", keysOf(payloads(t, b)))
	}
	if !slices.ContainsFunc(rep.Held, func(h Held) bool { return h.Reason == ReasonFileFailed && strings.Contains(h.Detail, "damaged") }) {
		t.Errorf("%+v", rep.Held)
	}
	// WithRecords keeps the file and says the run is not ok.
	r.in.Align = r.align()
	rep2 := r.rep
	rep2.Definitions, rep2.Summary = map[string]int{}, map[string]Counts{}
	p, err := WithRecords(context.Background(), r.in, &Proposal{Report: rep2}, nil)
	if !errors.Is(err, ErrPartial) || p.Records == nil || p.Report.OK {
		t.Errorf("%v %+v", err, p.Records)
	}

	r = newRecRig(t)
	r.in.Traces = failing{r.in.Traces.(fakeTraces), blockedPath, fmt.Errorf("%w: the share did not answer", extract.ErrCache)}
	r.in.Align = r.align()
	rep3 := r.rep
	rep3.Definitions, rep3.Summary = map[string]int{}, map[string]Counts{}
	p, err = WithRecords(context.Background(), r.in, &Proposal{Report: rep3, Bytes: []byte("{}\n"), Rel: "x"}, nil)
	if !errors.Is(err, ErrRetryable) || len(p.Bytes) != 0 || p.Records != nil {
		t.Errorf("%v %v", err, p)
	}
}

func TestACancelledRunProposesNothing(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.in.Align = r.align()
	rep := r.rep
	rep.Definitions, rep.Summary = map[string]int{}, map[string]Counts{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b, err := buildRecords(ctx, r.in, &rep)
	if !errors.Is(err, ErrNotAnswering) || len(b.lines) != 0 {
		t.Errorf("%v %d", err, len(b.lines))
	}
}

// A new flight is named for its session, since two sessions of one day each have a
// pack 1; one Anam holds keeps its name through the arms it shares.
func TestTwoSessionsOfOneDayGetFlightsOfTheirOwn(t *testing.T) {
	t.Parallel()
	a, b := newRecRig(t), newRecRig(t)
	b.in.Session = "2026-12-12-yeo-park"
	ba, _ := a.must()
	bb, _ := b.must()
	if payloads(t, ba)["flight:2026-12-12-test-field-pack-1"] == nil || payloads(t, bb)["flight:2026-12-12-yeo-park-pack-1"] == nil {
		t.Errorf("%v %v", keysOf(payloads(t, ba)), keysOf(payloads(t, bb)))
	}
	// Even a log copied into both folders cannot move the other session’s flight.
	a.holdsRaw(TypeFlight, `{"arms":[{"log_id":"bblog:`+boxHex+`/1"}],"at":"2026-12-12T05:00:00.000+11:00","id":"flight:2026-12-12-yeo-park-pack-1","pack":1,"session_id":"session:2026-12-12-yeo-park","timing":{"basis":"synced"}}`)
	a.holdsRaw(TypeEvent, strings.ReplaceAll(liveKnock("event:elsewhere", "crash", "minor", "knock"), flightID, "flight:2026-12-12-yeo-park-pack-1"))
	got, _ := a.must()
	if payloads(t, got)[flightID] == nil || payloads(t, got)["event:elsewhere"] != nil {
		t.Error("another session's flight stopped this one")
	}
}

// A kind that differs where an event stands is held, and is Anam's still.
func TestAnEventOfAnotherKindAtTheSamePlaceIsHeldAndNotMintedBeside(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	const id = "event:2026-12-12-pack-1-knock-053754"
	r.holdsRaw(TypeEvent, liveKnock(id, "tumble", "major", "tumbled and flew on"))
	b, rep := r.must()
	got := payloads(t, b)
	if got[id] != nil || got[knockID] != nil {
		t.Errorf("an event of another kind took or duplicated the id: %v", keysOf(got))
	}
	if !slices.ContainsFunc(rep.Held, func(h Held) bool { return h.Reason == ReasonKindDiffers && h.What == id }) ||
		!slices.ContainsFunc(rep.Records.HeldOnAnam, func(h HeldOnAnam) bool { return h.ID == id }) || len(rep.Records.NotFound) != 0 {
		t.Errorf("%+v %+v", rep.Held, rep.Records)
	}
}

// The detector joins jolts within 2 s, so a regrouping moves where an incident
// begins by more than the tolerance while the jolt Anam named is inside it: the
// offset is matched against the whole span, and no duplicate is minted.
func TestARegroupedIncidentKeepsTheIdOfAJoltInsideItsSpan(t *testing.T) {
	t.Parallel()
	d := det("bblog:a/1", "crash", 20.0)
	d.lastS = 21.4 // jolts at 20.0 and 21.4, now one incident
	live := []liveAt{held("second", "bblog:a/1", "crash", 21.4), held("first", "bblog:a/1", "crash", 20.0)}
	got := matchEvents([]detectedAt{d}, live, MatchToleranceS)
	if got[0].live != 1 || got[0].distance != 0 {
		t.Errorf("%+v", got)
	}
	// A live offset just past the span is matched within the tolerance, and one beyond is not.
	if _, ok := matchEvents([]detectedAt{d}, []liveAt{held("x", "bblog:a/1", "crash", 21.85)}, MatchToleranceS)[0]; !ok {
		t.Error("a jolt 0.45 s after the span is not matched")
	}
	if _, ok := matchEvents([]detectedAt{d}, []liveAt{held("x", "bblog:a/1", "crash", 21.95)}, MatchToleranceS)[0]; ok {
		t.Error("a jolt 0.55 s after the span is matched")
	}
}

// Anam holds an event on a log whose placement is held now: it is held, and not an
// event the detector no longer finds.
func TestAnEventAnamHoldsOnAHeldLogIsHeldAndNotNotFound(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.log1.Method = align.MethodFirstRow
	const id = "event:2026-12-12-pack-1-knock-053754"
	r.holdsRaw(TypeEvent, liveKnock(id, "crash", "minor", "knock, flew on"))
	_, rep := r.must()
	if len(rep.Records.NotFound) != 0 || !slices.ContainsFunc(rep.Records.HeldOnAnam, func(h HeldOnAnam) bool { return h.ID == id && h.Reason == ReasonLogHeld }) {
		t.Errorf("%+v", rep.Records)
	}
}

// A flight that Anam holds keeps an arm and a recording this run did not find.
func TestAFlightKeepsTheArmsAndRecordingsAnamHoldsThatThisRunDidNotFind(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.holdsRaw(TypeFlight, fmt.Sprintf(`{"arms":[{"log_id":"bblog:%s/1"},{"log_id":"bblog:eeeeeeeeeeee/1","role":"flight"}],"at":"2026-12-12T05:00:00.000+11:00","id":"flight:old","pack":1,`+
		`"recordings":[{"recording_id":"rec:%s","log_id":"bblog:%s/1"},{"recording_id":"rec:dddddddddddd","log_id":"bblog:eeeeeeeeeeee/1"}],"session_id":"session:%s","timing":{"basis":"synced"}}`, boxHex, clipHex, boxHex, sessionName))
	b, rep := r.must()
	f := payloads(t, b)["flight:old"]
	arms, _ := f["arms"].([]any)
	recs, _ := f["recordings"].([]any)
	if len(arms) != 3 || len(recs) != 2 || f["armed_s_complete"] != false {
		t.Errorf("%v %v", f["arms"], f["recordings"])
	}
	if !slices.ContainsFunc(rep.Carried, func(c Carried) bool { return c.Type == TypeFlight && c.Field == "arms" }) {
		t.Errorf("%+v", rep.Carried)
	}
}

// The header lines of the file: a line for each fact the session file's words change,
// and for each supersession the hash Anam holds.
func TestTheHeaderNamesWhatNeedsMattsWordAndWhatEachSupersessionWasMadeAgainst(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	first, _ := r.must()
	r.holdsRecords(first)
	r.log1.StartMs += 8
	r.in.Meta = &session.Metadata{Version: 1, Judgement: map[string]session.Judgement{crashID: {Title: "hit the gate"}}}
	b, rep := r.must()
	text := string(b.bytes)
	wantHeld := "// held: " + TypeEvent + " " + knockID + " " + factOf(rep, knockID).Held + "\n"
	if !strings.Contains(text, "// needs-ok: "+TypeEvent+" "+crashID+"\n") || !strings.Contains(text, wantHeld) || !strings.HasPrefix(factOf(rep, knockID).Held, "sha256:") {
		t.Errorf("%s", text)
	}
	if n := strings.Count(text, "// held: "); n != len(b.lines) {
		t.Errorf("%d held lines", n)
	}
	r.holdsRecords(b)
	again, next := r.must()
	if len(next.Records.NeedsOK) != 0 || strings.Contains(string(again.bytes), "// needs-ok:") {
		t.Fatal("already admitted judgement still requires approval")
	}
}

// A stale records file of an earlier run is said, and left.
func TestAStaleRecordsFileIsReportedWhenThisRunWritesNone(t *testing.T) {
	t.Parallel()
	out := t.TempDir()
	rel := "2026-12-12/workbench-" + sessionName + "-fpv-records.jsonl"
	if err := os.MkdirAll(filepath.Join(out, "2026-12-12"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, filepath.FromSlash(rel)), []byte("// old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &Proposal{}
	markStale(out, sessionName, p, false, time.Second)
	if p.Report.Records == nil || p.Report.Records.StaleFile != rel {
		t.Errorf("%+v", p.Report.Records)
	}
	q := &Proposal{}
	markStale(out, sessionName, q, true, time.Second)
	markStale(t.TempDir(), sessionName, q, false, time.Second)
	if q.Report.Records != nil {
		t.Errorf("%+v", q.Report.Records)
	}
}

func TestMovingAReadLogFromPackTwoToThreeDoesNotCarryItBack(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	r.holdsRaw(TypeFlight, fmt.Sprintf(`{"arms":[{"log_id":"bblog:%s/1"},{"log_id":"bblog:%s/2"}],"at":"2026-12-12T05:00:00.000+11:00","id":"flight:old","pack":2,"recordings":[{"recording_id":"rec:dddddddddddd","log_id":"bblog:%s/2"}],"session_id":"session:%s","timing":{"basis":"synced"}}`, boxHex, boxHex, boxHex, sessionName))
	r.in.Align = r.align()
	r.in.Align.Packs.List = []align.Pack{
		{Number: 2, Arms: []align.ArmRef{{File: boxPath, Log: 1}}},
		{Number: 3, Arms: []align.ArmRef{{File: boxPath, Log: 2}}},
	}
	rep := r.rep
	b, err := buildRecords(context.Background(), r.in, &rep)
	if err != nil {
		t.Fatal(err)
	}
	got := payloads(t, b)
	for id, want := range map[string]struct {
		log             int
		start, duration int64
	}{
		"flight:old":                        {1, recStart, 60_000},
		"flight:" + sessionName + "-pack-3": {2, recStart + 65_000, 10_000},
	} {
		f := got[id]
		arms, _ := f["arms"].([]any)
		if len(arms) != 1 || arms[0].(map[string]any)["log_id"] != fmt.Sprintf("bblog:%s/%d", boxHex, want.log) {
			t.Errorf("%s arms %v", id, arms)
		}
		if f["at"] != stamp(want.start, "+11:00") || f["ended_at"] != stamp(want.start+want.duration, "+11:00") || f["armed_s"] != float64(want.duration)/1000 {
			t.Errorf("%s times %v %v %v", id, f["at"], f["ended_at"], f["armed_s"])
		}
		if recs, _ := f["recordings"].([]any); id == "flight:old" && !slices.ContainsFunc(recs, func(v any) bool { return v.(map[string]any)["recording_id"] == "rec:dddddddddddd" }) {
			t.Errorf("%s lost a recording whose clip was not placed", id)
		}
	}
}

func TestAFlightCarriesARecordingUnlessItsClipWasPlacedThisRun(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"below bar", "cache miss", "placed elsewhere"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			r := newRecRig(t)
			first, _ := r.must()
			r.holdsRecords(first)
			r.in.Align = r.align()
			clip := &r.in.Align.Results[3]
			switch scenario {
			case "below bar":
				clip.Clip.Outcome = "unplaced"
				clip.ClipPlacements = nil
			case "cache miss":
				delete(r.in.Traces.(fakeTraces), clipPath)
			case "placed elsewhere":
				clip.Clip.StartMs = recStart + 120_000
				clip.ClipPlacements[0].OffsetMs = 120_000
			}
			rep := r.rep
			b, err := buildRecords(t.Context(), r.in, &rep)
			if err != nil && (scenario != "cache miss" || !errors.Is(err, ErrPartial)) {
				t.Fatal(err)
			}
			f := payloads(t, b)[flightID]
			recs, _ := f["recordings"].([]any)
			carried := slices.ContainsFunc(rep.Carried, func(c Carried) bool {
				return c.Type == TypeFlight && c.Field == "recordings" && slices.Contains(c.Facts, flightID)
			})
			wantCarry := scenario != "placed elsewhere"
			if (len(recs) == 1) != wantCarry || carried != wantCarry {
				t.Errorf("recordings %v, carried %v, want carry %v", recs, carried, wantCarry)
			}
			if len(f["arms"].([]any)) != 2 {
				t.Errorf("read log arms changed %v", f["arms"])
			}
		})
	}
}

func TestAFlightsOutcomeOrNoteAloneNeedsApproval(t *testing.T) {
	t.Parallel()
	for _, judgement := range []session.Judgement{{Outcome: "crashed"}, {Note: "Seen on video."}} {
		r := newRecRig(t)
		r.in.Meta = &session.Metadata{Version: 1, Judgement: map[string]session.Judgement{flightID: judgement}}
		b, rep := r.must()
		if !slices.Contains(rep.Records.NeedsOK, flightID) || !strings.Contains(string(b.bytes), "// needs-ok: "+TypeFlight+" "+flightID+"\n") {
			t.Errorf("judgement %+v does not need approval", judgement)
		}
	}
}

func TestAReadArmWhosePlacementIsHeldIsNotCarriedIntoItsOldFlight(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	first, _ := r.must()
	r.holdsRecords(first)
	r.log2.Method = align.MethodFirstRow
	b, _ := r.must()
	f := payloads(t, b)[flightID]
	arms, _ := f["arms"].([]any)
	if len(arms) != 1 || f["armed_s"] != 60.0 || f["armed_s_complete"] != false || f["ended_at"] != stamp(recStart+60_000, "+11:00") {
		t.Errorf("flight with a read but held arm %v", f)
	}
}

// withoutKinds is the definition of the event type with some kinds taken out of its
// enumeration, as it stood before Anam named them.
func withoutKinds(t *testing.T, kinds ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "definitions", TypeEvent+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	kind := d["schema"].(map[string]any)["properties"].(map[string]any)["kind"].(map[string]any)
	var keep []any
	for _, k := range kind["enum"].([]any) {
		if !slices.Contains(kinds, k.(string)) {
			keep = append(keep, k)
		}
	}
	kind["enum"] = keep
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The ids come from the log and the offset, and from the kind only for an arm, a
// disarm and a turtle flip. So events proposed while the definition lacked those
// kinds keep their ids when it names them, and the rerun adds only the new ones.
func TestARerunOnceTheDefinitionNamesArmAndDisarmAddsOnlyThoseEvents(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	full := r.record.defs[TypeEvent]
	r.record.defs[TypeEvent] = withoutKinds(t, "arm", "disarm", "turtle-flip")
	before, rep := r.must()
	if got := payloads(t, before); len(got) != 5 || got[arm1ID] != nil || got[disarm1ID] != nil {
		t.Fatalf("the events of a definition without the kinds: %v", keysOf(got))
	}
	if rep.Records.Events.Detected != 9 || rep.Records.Events.Proposable != 4 || rep.Records.Events.Proposed != 4 {
		t.Errorf("%+v", rep.Records.Events)
	}
	r.holdsRecords(before)

	r.record.defs[TypeEvent] = full
	after, rep := r.must()
	got := payloads(t, after)
	for _, id := range append([]string{arm1ID, disarm1ID, arm2ID, disarm2ID}, earlierIDs...) {
		if got[id] == nil {
			t.Fatalf("no %s among %v", id, keysOf(got))
		}
	}
	if c := rep.Summary[TypeEvent]; c != (Counts{New: 4, Unchanged: 4}) {
		t.Errorf("events %+v", c)
	}
	for _, id := range earlierIDs {
		if o := factOf(rep, id).Outcome; o != OutcomeUnchanged {
			t.Errorf("%s is %s", id, o)
		}
	}
	for _, id := range []string{arm1ID, disarm1ID, arm2ID, disarm2ID} {
		if o := factOf(rep, id).Outcome; o != OutcomeNew {
			t.Errorf("%s is %s", id, o)
		}
	}
	if rep.Records.Events.Matched != 4 || rep.Records.Events.Minted != 4 {
		t.Errorf("%+v", rep.Records.Events)
	}
}

func TestAnArmAndADisarmAreNamedForTheirKindAndTheRestAreNamedAsBefore(t *testing.T) {
	t.Parallel()
	src := events.Source{Type: "blackbox", File: boxPath, SHA256: boxSHA, Log: 1}
	for _, c := range []struct {
		kind   string
		offset int64
		want   string
	}{
		{"turtle", 0, "event:2026-12-12-" + boxHex + "-0"},
		{"arm", 0, "event:2026-12-12-" + boxHex + "-0-arm"},
		{"disarm", 60000, "event:2026-12-12-" + boxHex + "-60000-disarm"},
		{"turtle-flip", 4500, "event:2026-12-12-" + boxHex + "-4500-turtle-flip"},
		{"crash", 57000, "event:2026-12-12-" + boxHex + "-57000"},
		{"landing", 57000, "event:2026-12-12-" + boxHex + "-57000"},
		{"manoeuvre", 12000, "event:2026-12-12-" + boxHex + "-12000"},
	} {
		got := mintEventID("2026-12-12", src, c.kind, c.offset)
		if got != c.want || !regexpEventID.MatchString(got) {
			t.Errorf("%s at %d is %s, want %s", c.kind, c.offset, got, c.want)
		}
	}
	if a, b := mintEventID("2026-12-12", src, "arm", 0), mintEventID("2026-12-12", src, "turtle", 0); a == b {
		t.Errorf("an arm and a turtle at the start of a log are one id: %s", a)
	}
}

func TestFlightModesIncludeEverySustainedModeInOneArm(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	// Replace log1's flight_mode with angle (10 s) -> horizon transit (0.3 s) -> acro (49.7 s).
	mode, _ := r.in.Traces.(fakeTraces)[boxPath].Logs[0].Column("flight_mode")
	for i := range mode.Data {
		tSec := float64(i) / 100.0
		switch {
		case tSec < 10.0:
			mode.Data[i] = 2 // angle
		case tSec < 10.3:
			mode.Data[i] = 3 // horizon (< 1 s)
		default:
			mode.Data[i] = 1 // acro
		}
	}
	b, _ := r.must()
	f := payloads(t, b)[flightID]
	if !reflect.DeepEqual(f["flight_modes"], []any{"acro", "angle"}) {
		t.Fatalf("flight_modes = %v, want [acro angle]", f["flight_modes"])
	}
}

func TestUnplacedBlackboxLogMarksFlightArmedTimeIncomplete(t *testing.T) {
	t.Parallel()
	r := newRecRig(t)
	ar := r.align()
	// Leave pack 1 with only log 1 placed, and log 2 unplaced outside any pack
	// (as align produces when a log fails to pair with a radio log).
	ar.Packs.List[0].Arms = ar.Packs.List[0].Arms[:1]
	ar.Results[2].Placements = []align.Placement{r.log1}
	ar.Results[2].Unplaced = []align.Unplaced{{Log: 2, Reason: "no armed radio log pairs with it"}}
	ar.Results[2].Status = align.StatusFailed
	ar.Results[2].Reason = "1 of 2 logs could not be placed"
	r.in.Align = ar
	rep := r.rep
	rep.Definitions, rep.Summary = map[string]int{}, map[string]Counts{}
	b, err := buildRecords(context.Background(), r.in, &rep)
	if err != nil {
		t.Fatal(err)
	}
	f := payloads(t, b)[flightID]
	if f["armed_s_complete"] != false {
		t.Fatalf("armed_s_complete = %v, want false when a session blackbox log is unplaced", f["armed_s_complete"])
	}
}
