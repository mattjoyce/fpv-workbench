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

const qualityDraft = "../../definitions/media.video-quality.json"

func (r *rig) withQuality() *rig {
	r.t.Helper()
	d, err := os.ReadFile(qualityDraft)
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
	r.tr[clipPath+"/picture-stats"] = traces.File{Schema: traces.Schema, Kind: traces.KindPicture, Logs: []traces.Log{l}}
	return r
}

func TestQualityGoldenBytesAndSecondRunUnchanged(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	// A different method identity already on Anam is left standing.
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypeVideoQuality, Source: Source,
		ContentHash: "sha256:old-method", Payload: json.RawMessage(`{"id":"vq:884c356c9aa8/noise-metrics-c320348"}`)})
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
		if f.ID == "vq:884c356c9aa8/noise-metrics-c320348" {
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
		m["at"] != find(t, p, TypeRecording)[0]["at"] || m["no_picture_s"] != 0.68 || m["frames"] != 1901.0 ||
		!reflect.DeepEqual(m["range"], map[string]any{"from_s": 0.0, "to_s": 31.68}) {
		t.Fatalf("payload %+v", m)
	}
	if !reflect.DeepEqual(m["breakup"], map[string]any{"fraction": 0.012, "events": 3.0, "total_s": 0.67, "longest_s": 0.53, "median_s": 0.07}) {
		t.Fatal(m["breakup"])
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

func TestQualityVersion1RejectsWithoutDroppingFields(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	r.record.defs[TypeVideoQuality] = stringMustRead(t, "testdata/definitions/media.video-quality.json")
	p, err := r.propose()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no_picture_s") || len(p.Bytes) != 0 {
		t.Fatalf("%v\n%s", err, p.Bytes)
	}
	if !strings.Contains(err.Error(), "rehearse") || !strings.Contains(err.Error(), "publish") {
		t.Fatal("no definition migration guidance", err)
	}
}

func TestQualityVersion1AcceptsFullMethodParams(t *testing.T) {
	t.Parallel()
	r := newRig(t).withQuality()
	p := r.mustPropose()
	m := find(t, p, TypeVideoQuality)[0]
	delete(m, "no_picture_s")
	r.record.defs[TypeVideoQuality] = stringMustRead(t, "testdata/definitions/media.video-quality.json")
	d, err := r.record.Definition(t.Context(), TypeVideoQuality)
	if err != nil {
		t.Fatal(err)
	}
	def, err := compile(d)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := def.check(m["id"].(string), raw); err != nil {
		t.Fatal(err)
	}
}

func stringMustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestQualityDraftOnlyAddsOptionalNoPictureSeconds(t *testing.T) {
	t.Parallel()
	v1 := readManifest(t, "testdata/definitions/media.video-quality.json")
	if !reflect.DeepEqual(v1, readManifest(t, "../../definitions/history/media.video-quality.v1.json")) {
		t.Fatal("history differs")
	}
	v2 := readManifest(t, qualityDraft)
	if sub(v2, "meta")["definition_version"] != 2.0 {
		t.Fatal("draft is not v2")
	}
	sub(v2, "meta")["definition_version"] = 1.0
	if !reflect.DeepEqual(sub(v1, "meta"), sub(v2, "meta")) {
		t.Fatal("identity or fact time changed")
	}
	delete(sub(v2, "schema", "properties"), "no_picture_s")
	if !reflect.DeepEqual(sub(v1, "schema"), sub(v2, "schema")) {
		t.Fatal("v1 schema changed")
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
	for _, err := range []error{extract.ErrNotExtracted, errors.New("picture-stats failed because the clip is variable rate")} {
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
