package propose

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// Rung 3.4: analysis.placement version 2 and the clip placements. The draft
// definition is in definitions/, the live version 1 is the cut in testdata, and
// every test of the clip wave runs against the draft.

const draftV2 = "../../definitions/analysis.placement.json"

func readManifest(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func sub(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		m = m[k].(map[string]any)
	}
	return m
}

// v2 makes the rig's Anam hold the draft version 2 of analysis.placement.
func (r *rig) v2() *rig {
	r.t.Helper()
	raw, err := os.ReadFile(draftV2)
	if err != nil {
		r.t.Fatal(err)
	}
	r.record.defs[TypePlacement] = string(raw)
	return r
}

var newFields = []string{"rate_ppm", "residual_px", "sticks_residual_us"}

// Anam refuses a new version that changes the identity or the fact time, and
// the definition is meant to be nothing but additions, so the draft is held to
// that here: the live version 1, as held in history, is a part of it.
func TestTheDraftIsTheLiveVersion1PlusThreeOptionalMustUnderstandFields(t *testing.T) {
	t.Parallel()
	live := readManifest(t, filepath.Join("testdata", "definitions", "analysis.placement.json"))
	if !reflect.DeepEqual(live, readManifest(t, "../../definitions/history/analysis.placement.v1.json")) {
		t.Fatal("definitions/history holds a version 1 that is not the live one")
	}
	d := readManifest(t, draftV2)
	if sub(live, "meta")["definition_version"] != 1.0 || sub(d, "meta")["definition_version"] != 2.0 {
		t.Fatalf("versions %v and %v", sub(live, "meta")["definition_version"], sub(d, "meta")["definition_version"])
	}
	// Identity, the fact time, classification and the rest of meta are as they were.
	m1, m2 := copyMap(sub(live, "meta")), copyMap(sub(d, "meta"))
	delete(m1, "definition_version")
	delete(m2, "definition_version")
	if !reflect.DeepEqual(m1, m2) {
		t.Fatalf("meta moved besides its version:\n%v\n%v", m1, m2)
	}
	s1, s2 := sub(live, "schema"), sub(d, "schema")
	p1, p2 := sub(s1, "properties"), sub(s2, "properties")
	for k, v := range p1 {
		if !reflect.DeepEqual(v, p2[k]) {
			t.Errorf("version 1's %s changed", k)
		}
	}
	var added []string
	for k := range p2 {
		if _, ok := p1[k]; !ok {
			added = append(added, k)
		}
	}
	slices.Sort(added)
	if !reflect.DeepEqual(added, newFields) {
		t.Fatalf("added %v", added)
	}
	if !reflect.DeepEqual(s1["required"], s2["required"]) {
		t.Error("required changed, so a version 1 payload may no longer be valid")
	}
	for _, k := range []string{"type", "additionalProperties", "$schema"} {
		if !reflect.DeepEqual(s1[k], s2[k]) {
			t.Errorf("schema %s changed", k)
		}
	}
	// The placed branch is as it was, and the unplaced one refuses the rate too.
	b1, b2 := s1["oneOf"].([]any), s2["oneOf"].([]any)
	if !reflect.DeepEqual(b1[0], b2[0]) {
		t.Error("the placed branch changed")
	}
	un := sub(b2[1].(map[string]any), "properties")
	if un["rate_ppm"] != false {
		t.Errorf("unplaced allows a rate: %v", un["rate_ppm"])
	}
	delete(un, "rate_ppm")
	if !reflect.DeepEqual(b1[1], b2[1]) {
		t.Error("the unplaced branch changed besides the rate")
	}
	// Each new field says it must be understood, in the schema's words and in the
	// handling block, the one place Anam lets a type declare what its readers must do.
	h1, h2 := sub(live, "handling"), sub(d, "handling")
	if h1["label"] != h2["label"] || !strings.HasPrefix(h2["guidance"].(string), h1["guidance"].(string)) {
		t.Error("the label or the version 1 guidance changed")
	}
	var must []string
	for _, f := range h2["must_understand"].([]any) {
		must = append(must, f.(string))
	}
	slices.Sort(must)
	if !reflect.DeepEqual(must, newFields) {
		t.Errorf("must_understand is %v", must)
	}
	for _, k := range newFields {
		if !strings.HasPrefix(sub(p2, k)["description"].(string), "Must be understood") {
			t.Errorf("%s does not say it must be understood", k)
		}
		if slices.Contains(s2["required"].([]any), any(k)) {
			t.Errorf("%s is required, and every field of version 2 is optional", k)
		}
	}
}

func copyMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// The payload type and the definition name the same fields, so a field cannot be
// added to one and forgotten in the other.
func TestThePlacementPayloadAndTheDraftNameTheSameFields(t *testing.T) {
	t.Parallel()
	var fields []string
	typ := reflect.TypeFor[Placement]()
	for i := range typ.NumField() {
		fields = append(fields, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	var props []string
	for k := range sub(readManifest(t, draftV2), "schema", "properties") {
		props = append(props, k)
	}
	slices.Sort(fields)
	slices.Sort(props)
	if !reflect.DeepEqual(fields, props) {
		t.Fatalf("payload %v, definition %v", fields, props)
	}
}

// Every placement that version 1 allowed is a version 2 placement, so the log
// placements Anam holds are valid under the new definition, and unchanged in bytes.
func TestEveryVersion1PlacementIsAVersion2PlacementAndStaysTheSameBytes(t *testing.T) {
	t.Parallel()
	old, now := newRig(t), newRig(t).v2()
	a, b := old.mustPropose(), now.mustPropose()
	logOld, logNow := find(t, a, TypePlacement)[0], find(t, b, TypePlacement)[0]
	if !reflect.DeepEqual(logOld, logNow) {
		t.Fatalf("the log placement is not the same under the two definitions:\n%v\n%v", logOld, logNow)
	}
	for _, f := range newFields {
		if _, ok := logNow[f]; ok {
			t.Errorf("a log placement carries %s, which would supersede what Anam holds", f)
		}
	}
	// The pack-power-on and the retired shapes too, each checked against version 2.
	d, err := compile(mustDef(t, now.record, TypePlacement))
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 2 {
		t.Fatalf("version %d", d.Version)
	}
	pl := &old.report.Results[1].Placements[0]
	pl.Method, pl.UncertaintyMs, pl.ResidualUs, pl.SticksResidualUs, pl.Correlation = align.MethodPackPowerOn, i64(28), nil, f64(35.3), f64(0.981)
	for _, p := range []*Proposal{a, old.mustPropose()} {
		for _, l := range lines(p) {
			if l.typ == TypePlacement {
				if err := d.check(l.id, l.payload); err != nil {
					t.Errorf("version 1's payload is not a version 2 payload: %v", err)
				}
			}
		}
	}
	old.record.holds(a)
	retired := old.mustPropose() // pack-power-on now, so the throttle placement is sent unplaced
	if len(unplacedReasons(t, retired)) != 1 {
		t.Fatal("no placement was retired")
	}
	for _, l := range lines(retired) {
		if l.typ == TypePlacement {
			if err := d.check(l.id, l.payload); err != nil {
				t.Errorf("an unplaced payload is refused: %v", err)
			}
		}
	}
}

func TestVersion2RefusesWhatItIsMeantToRefuse(t *testing.T) {
	t.Parallel()
	d, err := compile(mustDef(t, newRig(t).v2().record, TypePlacement))
	if err != nil {
		t.Fatal(err)
	}
	const head = `{"id":"placement:fpv-analysis|media.recording|rec:0ca407426c1e|fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/1|gyro-motion-fit","session_at":"2026-12-11T13:00:00Z",` +
		`"target":{"source":"fpv-analysis","type":"media.recording","id":"rec:0ca407426c1e"},"reference":{"source":"fpv-analysis","type":"activity.flight.betaflight","id":"bblog:48f9da638566/1"},"method":"gyro-motion-fit",`
	id := "placement:fpv-analysis|media.recording|rec:0ca407426c1e|fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/1|gyro-motion-fit"
	good := head + `"status":"placed","offset_ms":-245097,"uncertainty_ms":40,"correlation":0.93,"residual_px":0.2,"rate_ppm":1000}`
	if err := d.check(id, []byte(good)); err != nil {
		t.Fatalf("a clip placement is refused: %v", err)
	}
	for name, p := range map[string]string{
		"an unplaced clip with a rate":      head + `"status":"unplaced","reason":"below-threshold","rate_ppm":1000}`,
		"a rate beyond ten per cent":        head + `"status":"placed","offset_ms":1,"rate_ppm":100001}`,
		"a rate that is not a number":       head + `"status":"placed","offset_ms":1,"rate_ppm":"1000"}`,
		"a negative picture residual":       head + `"status":"placed","offset_ms":1,"residual_px":-0.1}`,
		"a negative sticks residual":        head + `"status":"placed","offset_ms":1,"sticks_residual_us":-1.0}`,
		"a field that nobody declared":      head + `"status":"placed","offset_ms":1,"clip_rate":1.001}`,
		"a placed clip with no offset":      head + `"status":"placed","rate_ppm":1000}`,
		"a placed clip with a reason":       head + `"status":"placed","offset_ms":1,"reason":"x"}`,
		"an unplaced clip with an offset":   head + `"status":"unplaced","reason":"below-threshold","offset_ms":1}`,
		"an unplaced clip with no reason":   head + `"status":"unplaced"}`,
		"an unplaced clip with uncertainty": head + `"status":"unplaced","reason":"x","uncertainty_ms":1}`,
	} {
		if err := d.check(id, []byte(p)); err == nil {
			t.Errorf("%s was admitted", name)
		}
	}
	// Version 1 refuses the clip placement, which is why nothing is written
	// until the live definition is version 2.
	v1, err := compile(mustDef(t, newRig(t).record, TypePlacement))
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.check(id, []byte(good)); err == nil {
		t.Fatal("version 1 admitted a rate")
	}
}

func TestTheRateIsInPartsPerMillionAboveOne(t *testing.T) {
	t.Parallel()
	for rate, want := range map[float64]int64{1.001: 1000, 1: 0, 1.001001: 1001, 0.999: -1000, 1.0000004: 0, 1.0000006: 1} {
		if got := ratePPM(rate); got != want {
			t.Errorf("%v: %d, want %d", rate, got, want)
		}
	}
}

// With version 2 live, a clip's placement is written after its recording, with
// the rate the offset needs, and the report says so.
func TestAClipPlacementIsWrittenWithItsRateWhenVersion2IsLive(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	p := r.mustPropose()
	got := find(t, p, TypePlacement)
	if len(got) != 2 || counts(p, TypePlacement) != (Counts{New: 2}) {
		t.Fatalf("%d placements, %+v", len(got), counts(p, TypePlacement))
	}
	clip := got[1]
	want := map[string]any{
		"id":         "placement:fpv-analysis|media.recording|rec:0ca407426c1e|fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/1|gyro-motion-fit",
		"session_at": "2026-12-11T13:00:00Z", "method": "gyro-motion-fit", "status": "placed",
		"target":    map[string]any{"source": "fpv-analysis", "type": "media.recording", "id": "rec:0ca407426c1e"},
		"reference": map[string]any{"source": "fpv-analysis", "type": "activity.flight.betaflight", "id": "bblog:48f9da638566/1"},
		"offset_ms": -245097.0, "uncertainty_ms": 40.0, "correlation": 0.93, "residual_px": 0.2, "rate_ppm": 1001.0,
	}
	if !reflect.DeepEqual(clip, want) {
		t.Fatalf("%v", clip)
	}
	if ls := lines(p); ls[3].typ != TypeRecording || ls[4].typ != TypePlacement {
		t.Fatalf("a clip's placement does not follow its recording: %s then %s", ls[3].typ, ls[4].typ)
	}
	if c := p.Report.ClipPlacements; len(c) != 1 || c[0].Status != "written, and the recording's time rests on it" {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(string(p.Bytes), "analysis.placement v2") {
		t.Fatal("the header does not name version 2")
	}
	// Sent again, with Anam holding it, it is a no-op and the bytes are the same.
	r.record.holds(p)
	again := r.mustPropose()
	for _, typ := range Types {
		if c := counts(again, typ); c != (Counts{Unchanged: counts(p, typ).New}) {
			t.Errorf("%s: %+v", typ, c)
		}
	}
	if string(again.Bytes) != string(p.Bytes) {
		t.Fatal("the bytes moved")
	}
}

func TestWhileVersion1IsLiveNoClipPlacementIsWrittenAndTheReportSaysWhy(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	if n := len(find(t, p, TypePlacement)); n != 1 {
		t.Fatalf("%d placements", n)
	}
	c := p.Report.ClipPlacements
	if len(c) != 1 || c[0].Status != "not written: the live analysis.placement is version 1 and a clip's clock rate needs version 2" {
		t.Fatalf("%+v", c)
	}
}

// Every placement of the clip that clears the bars on a placed log is written, in
// the order of its id, and the recording's time rests on the best of them.
func TestEveryClipPlacementThatClearsTheBarsIsWritten(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.secondLog()
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	p := r.mustPropose()
	var ids []string
	for _, m := range find(t, p, TypePlacement) {
		ids = append(ids, m["id"].(string))
	}
	// Two log placements, then the clip's two, each group in id order.
	if len(ids) != 4 || !slices.IsSorted(ids[2:]) || !strings.HasSuffix(ids[2], "bblog:48f9da638566/1|gyro-motion-fit") || !strings.HasSuffix(ids[3], "bblog:48f9da638566/2|gyro-motion-fit") {
		t.Fatalf("%q", ids)
	}
	var status []string
	for _, c := range p.Report.ClipPlacements {
		status = append(status, c.Reference+": "+c.Status)
	}
	want := []string{"bblog:48f9da638566/1: written, and the recording's time rests on it", "bblog:48f9da638566/2: written"}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("%q", status)
	}
}

// A placement that fails a bar, or sits on a log that is not placed, is held and
// not written, and one Anam holds is sent again as unplaced with the reason.
func TestAClipPlacementThatNoLongerClearsABarIsRetiredWithTheReason(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.secondLog()
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	r.record.holds(r.mustPropose())

	r.report.Results[2].ClipPlacements[1].Correlation = 0.2
	p := r.mustPropose()
	got := unplacedReasons(t, p)
	id := "placement:fpv-analysis|media.recording|rec:0ca407426c1e|fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/2|gyro-motion-fit"
	if !reflect.DeepEqual(got, map[string]string{id: ReasonBelowThreshold}) {
		t.Fatalf("%v", got)
	}
	// The clip still has its time and its other placement, unchanged.
	if rec := factsOf(p, TypeRecording); len(rec) != 1 || rec[0].Outcome != OutcomeUnchanged {
		t.Fatalf("%+v", rec)
	}
	if c := counts(p, TypePlacement); c.Supersede != 1 || c.New != 0 {
		t.Fatalf("%+v", c)
	}
	r.record.holds(p)
	if c := counts(r.mustPropose(), TypePlacement); c.Supersede != 0 || c.New != 0 {
		t.Fatalf("retiring twice is not a no-op: %+v", c)
	}
}

func TestAClipPlacementAlignNoLongerMakesIsRetiredAsNoPartner(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.secondLog()
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	r.record.holds(r.mustPropose())
	r.report.Results[2].ClipPlacements = r.report.Results[2].ClipPlacements[:1]
	got := unplacedReasons(t, r.mustPropose())
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	for id, reason := range got {
		if !strings.Contains(id, "rec:0ca407426c1e") || reason != ReasonNoPartner {
			t.Fatalf("%s %s", id, reason)
		}
	}
}

// A clip that is now unplaced as a whole retires every placement it had, for the
// reason align gives, and a log that is not placed takes its clip's placement with it.
func TestAClipThatIsNowUnplacedRetiresItsPlacementsForAlignsReason(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.record.holds(r.mustPropose())
	r.report.Results[2] = align.Result{Job: align.VideoJob, File: clipPath, SHA256: clipSHA, Status: align.StatusOK,
		Clip: &align.ClipSummary{Outcome: "unplaced", Reason: "no-pack-connected", Detail: "flat picture"}}
	got := unplacedReasons(t, r.mustPropose())
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	for id, reason := range got {
		if !strings.Contains(id, "rec:0ca407426c1e") || reason != "no-pack-connected" {
			t.Fatalf("%s %s", id, reason)
		}
	}
}

func TestAClipPlacementOnALogThatIsNotPlacedIsHeldAndRetired(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.secondLog()
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	r.record.holds(r.mustPropose())
	// Log 2's own placement now fails a bar, so the clip's placement on it has no log to rest on.
	r.report.Results[1].Placements[1].Correlation = f64(0.5)
	p := r.mustPropose()
	got := unplacedReasons(t, p)
	reasons := map[string]string{}
	for id, reason := range got {
		switch {
		case strings.Contains(id, "rec:0ca407426c1e"):
			reasons["clip"] = reason
		case strings.Contains(id, "bblog:48f9da638566/2"):
			reasons["log"] = reason
		}
	}
	if !reflect.DeepEqual(reasons, map[string]string{"clip": ReasonReferenceNotPlaced, "log": ReasonBelowThreshold}) {
		t.Fatalf("%v", got)
	}
}

// Gone from the folder, a clip's placements are retired as evidence-missing, as a
// log's are, and a clip that merely failed to read keeps its placements.
func TestAClipGoneFromTheFolderIsRetiredAsEvidenceMissing(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.record.holds(r.mustPropose())
	if err := os.Remove(filepath.Join(r.root, filepath.FromSlash(clipPath))); err != nil {
		t.Fatal(err)
	}
	folder, err := session.ReadFolder(r.root, sessionName)
	if err != nil {
		t.Fatal(err)
	}
	r.in.Folder = folder
	r.report.Results = r.report.Results[:2]
	p := r.mustPropose()
	got := unplacedReasons(t, p)
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	for id, reason := range got {
		if !strings.Contains(id, "rec:0ca407426c1e") || reason != ReasonEvidenceMissing {
			t.Fatalf("%s %s", id, reason)
		}
	}
	if !p.Report.OK {
		t.Fatal(p.Report.Error)
	}
}

func TestAClipThatFailedToReadKeepsItsPlacementsAndTheyAreListedAsNotJudged(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.record.holds(r.mustPropose())
	res := r.report.Results[2]
	r.report.Results[2] = align.Result{Job: res.Job, File: res.File, SHA256: res.SHA256, Status: align.StatusFailed, Reason: "the picture is damaged"}
	p, err := r.propose()
	if err == nil {
		t.Fatal("a failed clip is not a whole proposal")
	}
	if got := unplacedReasons(t, p); len(got) != 0 {
		t.Fatalf("a placement was retired: %v", got)
	}
	if h := heldFor(p, ReasonNotJudged); len(h) != 1 || !strings.Contains(h[0].What, "rec:0ca407426c1e") {
		t.Fatalf("%+v", p.Report.Held)
	}
}

// A placement of the clip on a log, held by a bar, is reported with the reason
// and has no fact, as before.
func TestAHeldClipPlacementIsReportedAndNotWritten(t *testing.T) {
	t.Parallel()
	r := newRig(t).v2()
	r.secondLog()
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	r.report.Results[2].ClipPlacements[1].ResidualPx = 0.9
	p := r.mustPropose()
	if n := len(find(t, p, TypePlacement)); n != 3 {
		t.Fatalf("%d placements, want two logs and one clip", n)
	}
	var held []string
	for _, c := range p.Report.ClipPlacements {
		if strings.HasPrefix(c.Status, "held") {
			held = append(held, c.Status)
		}
	}
	if len(held) != 1 || !strings.Contains(held[0], ReasonBelowThreshold) {
		t.Fatalf("%q", held)
	}
}
