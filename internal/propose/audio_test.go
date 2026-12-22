package propose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

const (
	wavPath = "flights/" + sessionName + "/evidence/audio/261212_001.WAV"
	wavSHA  = "6c7ef168f26177722fd6471dbbe62d2ce2618c9d988f0f912a95b239ac282044"
)

// withWAV adds a recording to the rig's folder and to what align says of it: one
// placement on the session's log.
func (r *rig) withWAV() *rig {
	r.t.Helper()
	full := r.root + "/" + wavPath
	if err := writeFile(full, "RIFF-not-really"); err != nil {
		r.t.Fatal(err)
	}
	folder, err := session.ReadFolder(r.root, sessionName)
	if err != nil {
		r.t.Fatal(err)
	}
	r.in.Folder = folder
	unc := int64(40)
	chain := unc + 10
	rate := 12.5
	ap := align.AudioPlacement{Schema: align.PlacementSchema, Kind: "audio", File: wavPath, SHA256: wavSHA,
		ReferenceFile: boxPath, ReferenceSHA256: boxSHA, ReferenceLog: 1, RadioFile: radioPath,
		StartMs: radioStartMs - 20 - 313_764, OffsetMs: -313_764, UncertaintyMs: unc, ChainUncertaintyMs: &chain,
		Method: align.MethodMotorTone, Correlation: 0.0299, ScoreZ: 12.5, MarginZ: 9.3, Confidence: align.High, RatePPM: &rate}
	sum := &align.AudioSummary{Outcome: "placed", Confidence: align.High, HeaderStart: "2026-12-12T05:35:00.000+11:00",
		Recording: align.AudioFormat{DurationS: 1819.164, SampleRate: 48000, Channels: 4, Bits: 24}}
	r.report.Results = append(r.report.Results, align.Result{Job: align.AudioJob, File: wavPath, SHA256: wavSHA, Status: align.StatusOK,
		AudioPlacements: []align.AudioPlacement{ap}, Audio: sum})
	return r
}

func (r *rig) admitsSound() *rig {
	r.t.Helper()
	r.v2()
	r.record.defs[TypeRecording] = strings.Replace(r.record.defs[TypeRecording], `"dvr"`, `"dvr", "sound"`, 1)
	if !strings.Contains(r.record.defs[TypeRecording], `"sound"`) {
		r.t.Fatal("the definition was not changed")
	}
	return r
}

// Under the definitions as they stand a sound recording is held, and the
// proposal is the one it was before the recording was measured: the bytes are
// the same.
func TestASoundRecordingIsHeldUntilTheDefinitionAdmitsOne(t *testing.T) {
	t.Parallel()
	before := newRig(t).mustPropose()
	p := newRig(t).withWAV().mustPropose()
	if string(p.Bytes) != string(before.Bytes) {
		t.Fatalf("the proposal changed\n%s\n%s", before.Bytes, p.Bytes)
	}
	held := heldFor(p, ReasonAwaitingDefinition)
	if len(held) != 2 || held[0].Kind != "recording" || held[0].What != wavPath || held[1].Kind != "placement" ||
		!strings.Contains(held[0].Detail, "not admitted") || !strings.Contains(held[0].Detail, "dvr, onboard, ground, screen") || !strings.Contains(held[0].Detail, "placed on 1 logs, at high confidence") ||
		!strings.Contains(held[1].Detail, "-313764 ms") {
		t.Fatalf("%+v", held)
	}
	if find(t, p, TypeRecording)[0]["kind"] != "dvr" || len(find(t, p, TypeRecording)) != 1 {
		t.Fatalf("a recording of sound was written: %+v", find(t, p, TypeRecording))
	}
}

func TestAnUnplacedAndAFailedSoundRecordingAreHeldToo(t *testing.T) {
	t.Parallel()
	r := newRig(t).withWAV()
	r.report.Results[len(r.report.Results)-1] = align.Result{Job: align.AudioJob, File: wavPath, SHA256: wavSHA, Status: align.StatusOK,
		Audio: &align.AudioSummary{Outcome: "unplaced", Reason: align.ReasonTooShort, Detail: "2.5 s"}}
	p := r.mustPropose()
	if h := heldFor(p, ReasonAwaitingDefinition); len(h) != 1 || !strings.Contains(h[0].Detail, "unplaced (too-short)") {
		t.Fatalf("%+v", p.Report.Held)
	}
	// A recording extract has not reached does not stop the proposal of the rest:
	// nothing is written for sound, so nothing waits on it.
	r = newRig(t).withWAV()
	r.report.Results[len(r.report.Results)-1] = align.Result{Job: align.AudioJob, File: wavPath, Status: align.StatusSkipped, Reason: "no cached traces", RetryMayHelp: true}
	p = r.mustPropose()
	if len(heldFor(p, ReasonAwaitingDefinition)) != 1 || len(p.Report.Held) == 0 {
		t.Fatalf("%+v", p.Report.Held)
	}
}

// Once the live definition lists a kind for sound, the recording and its
// placement are written, valid against it, with the time resting on the
// placement with the least chain uncertainty.
func TestASoundRecordingIsWrittenWhenTheDefinitionAdmitsOne(t *testing.T) {
	t.Parallel()
	p := newRig(t).admitsSound().withWAV().mustPropose()
	var rec map[string]any
	for _, f := range find(t, p, TypeRecording) {
		if f["id"] == "rec:6c7ef168f261" {
			rec = f
		}
	}
	if rec == nil {
		t.Fatalf("no recording: %+v", p.Report.Held)
	}
	if rec["kind"] != "sound" || rec["container"] != "wav" || rec["duration_s"] != 1819.16 || rec["device_timestamp"] != "2026-12-12T05:35:00.000+11:00" {
		t.Errorf("%+v", rec)
	}
	audio := rec["audio"].(map[string]any)
	if audio["codec"] != "pcm_s24le" || audio["sample_rate_hz"] != 48000.0 || audio["channels"] != 4.0 {
		t.Errorf("%+v", audio)
	}
	timing := rec["timing"].(map[string]any)
	if timing["basis"] != "synced" || !strings.Contains(timing["note"].(string), "motor-tone-fit on bblog:") || timing["earliest"] == nil {
		t.Errorf("%+v", timing)
	}
	var pl map[string]any
	for _, f := range find(t, p, TypePlacement) {
		if t, _ := f["target"].(map[string]any); t != nil && t["id"] == "rec:6c7ef168f261" {
			pl = f
		}
	}
	if pl == nil || pl["method"] != "motor-tone-fit" || pl["offset_ms"] != -313764.0 || pl["uncertainty_ms"] != 40.0 || pl["rate_ppm"] != 13.0 || pl["correlation"] != 0.03 {
		t.Fatalf("%+v", pl)
	}
	if h := heldFor(p, ReasonAwaitingDefinition); len(h) != 0 {
		t.Errorf("%+v", h)
	}
	// Against its own submission it changes nothing.
	r := newRig(t).admitsSound().withWAV()
	first := r.mustPropose()
	r.record.holds(first)
	again := r.mustPropose()
	if withoutHeld(again.Bytes) != withoutHeld(first.Bytes) {
		t.Errorf("a rerun differs")
	}
	// A placement of low confidence is reported and never sent.
	r = newRig(t).admitsSound().withWAV()
	r.report.Results[len(r.report.Results)-1].AudioPlacements[0].Confidence = align.Low
	low := r.mustPropose()
	if len(heldFor(low, ReasonLowConfidence)) != 1 || len(heldFor(low, ReasonBelowThreshold)) != 1 {
		t.Fatalf("%+v", low.Report.Held)
	}
}

func writeFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(data), 0o644)
}

// A recording that align was not asked about (the live definition admits no sound,
// so nothing was fitted or hashed) is held from what the folder lists.
func TestARecordingNotMeasuredIsHeldFromTheFolderAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t).withWAV()
	r.report.Results = r.report.Results[:len(r.report.Results)-1] // align did not measure it
	p := r.mustPropose()
	h := heldFor(p, ReasonAwaitingDefinition)
	if len(h) != 1 || h[0].What != wavPath || !strings.Contains(h[0].Detail, "not measured in this run") {
		t.Fatalf("%+v", p.Report.Held)
	}
	if string(p.Bytes) != string(newRig(t).mustPropose().Bytes) {
		t.Fatal("the proposal changed")
	}
}

func TestOnlyADefinitionWithASoundKindAsksAlignForRecordings(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		r    *rig
		want bool
	}{"today's": {newRig(t), false}, "one with field": {newRig(t).admitsSound(), true}} {
		if got := admitsSound(t.Context(), c.r.record); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
