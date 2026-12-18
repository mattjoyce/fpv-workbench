package propose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const qualityV1 = "testdata/definitions/media.video-quality.json"

func (r *rig) withQuality() *rig {
	r.t.Helper()
	d, err := os.ReadFile(qualityV1)
	if err != nil {
		r.t.Fatal(err)
	}
	r.record.defs[TypeVideoQuality] = string(d)
	l := picture.NewLog(720, 480, 60, 1)
	for i := range 1901 {
		s := picture.Stats{LumaMean: 100, LumaSD: 30, Sat: 20, RowJit: 2, HFExc: 3, DiffPrev: f64(2)}
		if i >= 10 && i < 20 || i >= 38 && i < 42 || i >= 61 && i < 65 || i >= 1800 && i < 1804 {
			s.Sat = 1
		}
		if i >= 1860 {
			s.LumaSD = 0
		}
		picture.Append(&l, int64(i)*1000000/60, s)
	}
	r.in.Traces = motionFailure{r.in.Traces, extract.ErrNotExtracted}
	r.tr[clipPath+"/picture-stats"] = traces.File{Schema: traces.Schema, Kind: traces.KindPicture, Logs: []traces.Log{l}}
	return r
}

func TestQualityGoldenBytesAndSecondRunUnchanged(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	// A different method identity already on Anam is left standing.
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypeVideoQuality, Source: Source,
		ContentHash: "sha256:old-method", Payload: json.RawMessage(`{"id":"vq:884c356c9aa8/noise-metrics-c320348"}`)})
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypeVideoQuality, Source: Source,
		ContentHash: "sha256:previous-workbench", Payload: json.RawMessage(`{"id":"vq:0ca407426c1e/workbench-breakup-2"}`)})
	first := r.mustPropose()
	if c := counts(first, TypeVideoQuality); c != (Counts{New: 1}) {
		t.Fatalf("first %+v", c)
	}
	var got []byte
	for _, l := range lines(first) {
		if l.typ == TypeVideoQuality {
			got = append(got, l.payload...)
			got = append(got, '\n')
		}
	}
	want, err := os.ReadFile("testdata/video-quality.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("video-quality golden differs\ngot %s\nwant %s", got, want)
	}
	r.record.holds(first)
	second := r.mustPropose()
	for _, typ := range Types {
		c := counts(second, typ)
		if c.New != 0 || c.Supersede != 0 || c.Unchanged != counts(first, typ).New {
			t.Errorf("%s %+v", typ, c)
		}
	}
	if withoutHeld(first.Bytes) != withoutHeld(second.Bytes) {
		t.Fatal("rerun changed bytes")
	}
	for _, f := range first.Report.Facts {
		if f.ID == "vq:884c356c9aa8/noise-metrics-c320348" || f.ID == "vq:0ca407426c1e/workbench-breakup-2" {
			t.Fatal("old identity proposed")
		}
	}
	// A release changes the header, never the stable method's payload.
	r.in.Version = "another-release"
	if c := counts(r.mustPropose(), TypeVideoQuality); c != (Counts{Unchanged: 1}) {
		t.Fatal(c)
	}
}

func TestQualityHasWholeClipRangeFullParamsAndValidatedShape(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	p := r.mustPropose()
	facts := find(t, p, TypeVideoQuality)
	if len(facts) != 1 {
		t.Fatal(facts)
	}
	m := facts[0]
	if m["id"] != "vq:0ca407426c1e/"+quality.SummaryMethod || m["recording_id"] != "rec:0ca407426c1e" ||
		m["at"] != find(t, p, TypeRecording)[0]["at"] || m["frames"] != 1860.0 ||
		!reflect.DeepEqual(m["range"], map[string]any{"from_s": 0.0, "to_s": 31.68}) {
		t.Fatalf("payload %+v", m)
	}
	if !reflect.DeepEqual(m["breakup"], map[string]any{"fraction": 0.012, "events": 3.0, "total_s": 0.67, "longest_s": 0.53, "median_s": 0.07}) {
		t.Fatal(m["breakup"])
	}
	if _, ok := m["no_picture_s"]; ok || !strings.Contains(m["note"].(string), "No picture 0.68 s.") {
		t.Fatal(m)
	}
	method := m["method"].(map[string]any)
	if method["script"] != "fpv-workbench quality" || method["version"] != quality.SummaryMethod {
		t.Fatal(method)
	}
	raw, err := json.Marshal(quality.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	var full map[string]any
	if err := json.Unmarshal(raw, &full); err != nil {
		t.Fatal(err)
	}
	params := method["params"].(map[string]any)
	for k, v := range full {
		if params[k] != v {
			t.Errorf("Params %s got %v want %v", k, params[k], v)
		}
	}
	if len(params) != len(full)+3 || params["merge_gap_s"] != 0.3 || params["bin_s"] != 30.0 || params["fps"] != 60.0 {
		t.Fatal(params)
	}
	def, err := r.record.Definition(t.Context(), TypeVideoQuality)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := compile(def)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines(p) {
		if l.typ == TypeVideoQuality {
			if err := compiled.check(l.id, l.payload); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type pictureFailure struct {
	Traces
	err error
}

func (f pictureFailure) ReadPicture(_ context.Context, _ session.Evidence) (traces.File, error) {
	return traces.File{}, f.err
}

func TestQualityUnavailablePictureIsHeldWithReason(t *testing.T) {
	t.Parallel()
	for _, err := range []error{extract.ErrNotExtracted, &extract.FailedError{File: clipPath, Reason: "variable rate"}} {
		t.Run(err.Error(), func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.in.Traces = pictureFailure{r.in.Traces, err}
			p := r.mustPropose()
			if len(find(t, p, TypeVideoQuality)) != 0 {
				t.Fatal("unmeasured summary proposed")
			}
			if len(p.Report.Held) != 1 || p.Report.Held[0].Kind != "video quality" || p.Report.Held[0].What != clipPath ||
				p.Report.Held[0].Reason != "picture-stats-unavailable" || p.Report.Held[0].Detail != err.Error() {
				t.Fatal(p.Report.Held)
			}
		})
	}
}

func TestQualityUnplacedClipUsesHeldRecordingStart(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	r.record.holds(r.mustPropose())
	r.report.Results[2].Clip.Outcome = "unplaced"
	r.report.Results[2].Clip.Reason = "no-pack-connected"
	p := r.mustPropose()
	if len(find(t, p, TypeRecording)) != 0 || counts(p, TypeVideoQuality) != (Counts{Unchanged: 1}) {
		t.Fatalf("recording or summary %+v", p.Report)
	}
}

func TestQualityMissingStartOrDigestAndEmptyPictureAreHeld(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, reason string }{
		{"start", "recording-time-unavailable"}, {"digest", "digest-unavailable"}, {"empty", "picture-stats-unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t).withQuality()
			r.report.Results[2].Clip.Outcome = "unplaced"
			r.report.Results[2].Clip.Reason = "no-pack-connected"
			switch tc.name {
			case "digest":
				r.report.Results = r.report.Results[:2]
			case "empty":
				r.tr[clipPath+"/picture-stats"].Logs[0].Rows = 0
			}
			p := r.mustPropose()
			if len(find(t, p, TypeVideoQuality)) != 0 || len(heldFor(p, tc.reason)) != 1 {
				t.Fatal(p.Report.Held)
			}
		})
	}
}

func TestQualityCancellationWritesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.in.Align = r.report
	p, err := Propose(ctx, r.in)
	if !errors.Is(err, ErrNotAnswering) || !errors.Is(err, context.Canceled) || len(p.Bytes) > 0 {
		t.Fatalf("%v %s", err, p.Bytes)
	}
}

func TestQualityReadFailuresBlockWithRetry(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"picture-stats", "camera-motion"} {
		for _, readErr := range []error{extract.ErrCache, extract.ErrUnverified, errors.New("verification failed"), &extract.FailedError{File: clipPath, Reason: "decoder stopped", RetryMayHelp: true}} {
			t.Run(input+"/"+readErr.Error(), func(t *testing.T) {
				t.Parallel()
				r := newRig(t).withQuality()
				if input == "picture-stats" {
					r.in.Traces = pictureFailure{r.in.Traces, readErr}
				} else {
					r.in.Traces = motionFailure{r.in.Traces, readErr}
				}
				p, err := r.propose()
				if !errors.Is(err, ErrIncomplete) || !errors.Is(err, ErrRetryable) || len(p.Bytes) != 0 || p.Report.OK {
					t.Fatalf("%v %+v", err, p.Report)
				}
				held := heldFor(p, ReasonFileFailed)
				if len(held) != 1 || !strings.Contains(held[0].Detail, readErr.Error()) {
					t.Fatal(p.Report.Held)
				}
			})
		}
	}
}

type motionFailure struct {
	Traces
	err error
}

func (f motionFailure) Read(ctx context.Context, ev session.Evidence) (traces.File, error) {
	if ev.Path == clipPath {
		return traces.File{}, f.err
	}
	return f.Traces.Read(ctx, ev)
}

func TestQualityOnlyMissingMotionAllowsLowerBound(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	r.in.Traces = motionFailure{r.in.Traces, extract.ErrNotExtracted}
	p := r.mustPropose()
	if got := find(t, p, TypeVideoQuality); len(got) != 1 || !strings.Contains(got[0]["note"].(string), "lower bound") {
		t.Fatal(got)
	}
}

func TestQualityAtRejectsMalformedRecordingJSON(t *testing.T) {
	t.Parallel()
	for _, live := range []bool{false, true} {
		b := &build{live: map[string]anam.Entry{}}
		if live {
			b.live[TypeRecording+"\x00rec:test"] = anam.Entry{Payload: json.RawMessage(`{"at":42}`)}
		} else {
			b.lines = []line{{typ: TypeRecording, id: "rec:test", payload: json.RawMessage(`{"at":`)}}
		}
		if _, err := b.qualityAt("rec:test"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("live %v got %v", live, err)
		}
	}
}

func TestQualityFPSUsesSamePrecisionAndEmptyBinsAreOptional(t *testing.T) {
	t.Parallel()
	s := quality.Summary{FPS: 30000.0 / 1001, NoPictureSeconds: 30}
	q, err := qualityPayload("rec:0ca407426c1e", "2026-12-12T05:33:28+11:00", s, quality.ClipQuality{}, quality.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if q.FPS.String() != q.Method.Params["fps"].String() || q.FPS.String() != "29.97" {
		t.Fatal(q)
	}
	raw, err := marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord(t)
	def, err := compile(mustDef(t, r, TypeVideoQuality))
	if err != nil {
		t.Fatal(err)
	}
	if err := def.check(q.ID, raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"bins"`)) {
		t.Fatal(string(raw))
	}
}

func TestQualityNoPicturePayloadValidatesAgainstV1(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	l := &r.tr[clipPath+"/picture-stats"].Logs[0]
	col, ok := l.Column("luma_sd")
	if !ok {
		t.Fatal("no luma_sd")
	}
	for i := range col.Data {
		col.Data[i] = 0
	}
	p := r.mustPropose()
	got := find(t, p, TypeVideoQuality)[0]
	if got["frames"] != 0.0 || got["bins"] != nil || !strings.Contains(got["note"].(string), "No picture 31.68 s.") {
		t.Fatal(got)
	}
}

func TestQualityRowShiftCoverageNote(t *testing.T) {
	t.Parallel()
	for _, measured := range []int{59, 60} {
		q := quality.ClipQuality{Seconds: []quality.Second{{PictureFrames: 60, MatchedFrames: 60, RegionalMeasuredFrames: 60, RowShiftMeasuredFrames: measured}}}
		got, err := qualityPayload("rec:test", "2026-12-18T00:00:00Z", quality.Summary{FPS: 60}, q, quality.DefaultParams())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.Note, "Horizontal row alignment is missing") != (measured < 60) {
			t.Fatal(got.Note)
		}
	}
}
