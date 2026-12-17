package propose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
	"github.com/mattjoyce/fpv-workbench/internal/writer"
)

// fakeRecord is an invented Anam with the existing manifest cuts from W 453,
// the video quality v2 draft, and the facts it is told it holds.
type fakeRecord struct {
	defs    map[string]string // type -> manifest text, so a test can break one
	entries []anam.Entry
	down    error
	reads   int
}

func newRecord(t *testing.T) *fakeRecord {
	t.Helper()
	r := &fakeRecord{defs: map[string]string{}}
	for _, typ := range Types {
		file := filepath.Join("testdata", "definitions", typ+".json")
		if typ == TypeVideoQuality {
			file = qualityDraft
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		r.defs[typ] = string(raw)
	}
	return r
}

func (r *fakeRecord) Definition(_ context.Context, typ string) (anam.Definition, error) {
	if r.down != nil {
		return anam.Definition{}, r.down
	}
	var m struct {
		Meta struct {
			Version int `json:"definition_version"`
		} `json:"meta"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := json.Unmarshal([]byte(r.defs[typ]), &m); err != nil {
		return anam.Definition{}, err
	}
	return anam.Definition{Type: typ, Version: m.Meta.Version, Schema: m.Schema, Raw: json.RawMessage(r.defs[typ])}, nil
}

func (r *fakeRecord) Facets(_ context.Context, types ...string) (anam.Facets, error) {
	r.reads++
	if r.down != nil {
		return anam.Facets{}, r.down
	}
	out := anam.Facets{W: 453}
	for _, typ := range types {
		for _, e := range r.entries {
			if e.Type == typ {
				out.Entries = append(out.Entries, e)
			}
		}
	}
	return out, nil
}

// holds tells the record it holds a proposal's lines, as a submission would leave it.
func (r *fakeRecord) holds(p *Proposal) {
	for _, l := range lines(p) {
		// One live facet per id: a resend with other bytes supersedes the old.
		r.entries = slices.DeleteFunc(r.entries, func(e anam.Entry) bool {
			var id struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(e.Payload, &id)
			return e.Type == l.typ && id.ID == l.id
		})
		r.entries = append(r.entries, anam.Entry{Type: l.typ, Source: Source, Status: "admitted", ContentHash: l.hash, Payload: l.payload})
	}
}

// lines reads a proposal's file back into its envelopes.
func lines(p *Proposal) []line {
	var out []line
	for _, s := range strings.Split(string(p.Bytes), "\n") {
		if s == "" || strings.HasPrefix(s, "//") {
			continue
		}
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(s), &env); err != nil {
			panic(err)
		}
		h, _ := wire.Hash(env.Payload)
		var id struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(env.Payload, &id)
		out = append(out, line{typ: env.Type, id: id.ID, payload: env.Payload, hash: h})
	}
	return out
}

func find(t *testing.T, p *Proposal, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range lines(p) {
		if l.typ == typ {
			var m map[string]any
			if err := json.Unmarshal(l.payload, &m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
	}
	return out
}

// The synthetic session: one radio log, one blackbox log placed on it, one clip
// placed on that log. The files are empty; what the proposal reads of them comes
// from the traces and the align report below.
const (
	sessionName = "2026-12-12-test-field"
	radioPath   = "flights/" + sessionName + "/evidence/RadioLogs/Air75II-2026-12-12-053733.csv"
	boxPath     = "flights/" + sessionName + "/evidence/blackbox/btfl_001.bbl"
	clipPath    = "flights/" + sessionName + "/evidence/video/VID00002.mov"
	radioSHA    = "50970f2cd9723712fd6daeb8ace5c0009de5cdb71ca5dc875020bd3be9db7b16"
	boxSHA      = "48f9da6385668fe92fd4ac33df14dd6cf067a4972ee2be6a121490d8ddbd5936"
	clipSHA     = "0ca407426c1e2eb01e832245552b466979652584e82863d9eba65aae46cf4adb"
)

// 2026-12-12 05:37:33.450 on the radio clock, read as UTC, as the traces have it.
var radioStartMs = time.Date(2026, 12, 12, 5, 37, 33, 450_000_000, time.UTC).UnixMilli()

type fakeTraces map[string]traces.File

func (f fakeTraces) Read(_ context.Context, ev session.Evidence) (traces.File, error) {
	if t, ok := f[ev.Path]; ok {
		return t, nil
	}
	return traces.File{}, errors.New("no traces for " + ev.Path)
}

func (f fakeTraces) ReadPicture(_ context.Context, ev session.Evidence) (traces.File, error) {
	if p, ok := f[ev.Path+"/picture-stats"]; ok {
		return p, nil
	}
	return traces.File{}, extract.ErrNotExtracted
}

// decoderLabel is the label of a decoder built from a checkout at 49e18ca, which
// is what Anam holds on 12-12.
const decoderLabel = "blackbox-tools 49e18ca"

func (fakeTraces) DecoderLabel(context.Context) (string, error) { return decoderLabel, nil }

// unlabelled is a decoder that git says is not built from a checkout.
type unlabelled struct{ fakeTraces }

func (unlabelled) DecoderLabel(context.Context) (string, error) {
	return "", fmt.Errorf("%w: git says it is in another repository", blackbox.ErrNotCheckout)
}

// gitDown is a machine where git could not be asked.
type gitDown struct{ fakeTraces }

func (gitDown) DecoderLabel(context.Context) (string, error) {
	return "", fmt.Errorf("%w: git stopped: context deadline exceeded", blackbox.ErrGitUnavailable)
}

// fakeProbe is a recording's container. created is its creation_time tag.
type fakeProbe struct {
	err     error
	created string
}

func (f fakeProbe) Probe(context.Context, session.Evidence) (Probed, error) {
	if f.err != nil {
		return Probed{}, f.err
	}
	return Probed{
		Container: video.Container{Format: "mov", DurationS: 280.48, Video: video.ContainerVideo{Codec: "h264", Width: 720, Height: 480, FPSNum: 60, FPSDen: 1},
			Audio: &video.ContainerAudio{Codec: "pcm_s16le", SampleRate: 32000, Channels: 1}, CreationTime: f.created},
	}, nil
}

func col(name string, typ traces.Type, decimals int, data ...int64) traces.Column {
	return traces.Column{Name: name, Type: typ, Decimals: decimals, Data: data}
}

func syntheticRadio() traces.File {
	t0 := radioStartMs
	return traces.File{Schema: traces.Schema, Kind: traces.KindRadio, Logs: []traces.Log{{
		Index: 1, Rows: 4, DurationUs: 300_000,
		Info: map[string]string{"start": "2026-12-12T05:37:33.450", "sensors": "1RSS,2RSS,RQly,RSNR,ANT,RFMD,TPWR,TRSS,TQly,TSNR,Ptch,Roll,Yaw,RxBt,Curr,Capa,Bat%,FM,Rud,TxBat"},
		Columns: []traces.Column{
			col("time_ms", traces.I64, 0, t0, t0+100, t0+200, t0+300),
			col("rss1", traces.I32, 0, -35, -87, -60, -41), col("rqly", traces.I32, 0, 100, 94, 100, 99), col("rsnr", traces.I32, 0, 12, 3, 9, 11),
			col("tpwr", traces.I32, 0, 50, 50, 50, 25), col("trss", traces.I32, 0, -32, -96, -50, -40), col("tqly", traces.I32, 0, 100, 84, 100, 100),
			col("rxbt", traces.I32, 3, 4200, 3300, 3900, 3700), col("curr", traces.I32, 3, 0, 16900, 8000, 2000), col("capa", traces.I32, 0, 1, 148, 100, 148),
			col("txbat", traces.I32, 3, 8000, 8000, 7900, 7900),
			{Name: "fm", Type: traces.I32, Strings: []string{"AIR*", "AIR"}, Data: []int64{0, 1, 1, 0}},
		},
	}}}
}

func syntheticBox() traces.File {
	n := 300
	tm, thr, vb, cur, en, gx, gy, gz, ax, ay, az, rx := make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n)
	for i := range n {
		tm[i] = int64(70_000_000 + i*5000)
		thr[i] = int64(1000 + i*3)
		vb[i] = int64(4150 - i*3)
		cur[i] = int64(2000 + i*50)
		en[i] = int64(i)
		gx[i], gy[i], gz[i] = int64(i-150), int64(-i), 5
		ax[i], ay[i], az[i] = 100, 200, 2048+int64(i)
		if i < 2 {
			rx[i] = 0
		} else {
			rx[i] = 1
		}
	}
	return traces.File{Schema: traces.Schema, Kind: traces.KindBlackbox, Logs: []traces.Log{{
		Index: 1, Rows: n, DurationUs: int64(n-1) * 5000,
		Info: map[string]string{"firmware": "Betaflight 2026.6.0-alpha", "firmware_revision": "e92c10887", "firmware_date": "May 15 2026 06:14:55", "board": "BETAFPVG473_V2",
			"craft_name": "AIR75 F", "acc_1g": "2048", "clean_end": "true", "flight_modes": "acro", "vbat_ref": "421", "vbat_cell_voltage": "330,360,440"},
		Columns: []traces.Column{col("time_us", traces.I64, 0, tm...), col("rc_throttle", traces.I32, 0, thr...), col("vbat", traces.I32, 3, vb...), col("current", traces.I32, 3, cur...),
			col("energy", traces.I32, 0, en...), col("gyro_roll", traces.I32, 0, gx...), col("gyro_pitch", traces.I32, 0, gy...), col("gyro_yaw", traces.I32, 0, gz...),
			col("acc_x", traces.I32, 0, ax...), col("acc_y", traces.I32, 0, ay...), col("acc_z", traces.I32, 0, az...), col("rx_signal", traces.I32, 0, rx...)},
	}}}
}

func f64(x float64) *float64 { return &x }
func i64(x int64) *int64     { return &x }

// syntheticReport is what align says of the session: the log placed by a
// throttle fit and the clip placed on the log.
func syntheticReport() align.Report {
	startMs := radioStartMs - 20
	pl := align.Placement{Schema: align.PlacementSchema, Kind: "blackbox", File: boxPath, SHA256: boxSHA, Log: 1, RadioFile: radioPath,
		StartMs: startMs, OffsetMs: -20, UncertaintyMs: i64(10), Method: align.MethodThrottle, Correlation: f64(0.99866), ResidualUs: f64(20.04), Confidence: align.High}
	clip := align.ClipPlacement{Schema: align.PlacementSchema, Kind: "clip", File: clipPath, SHA256: clipSHA, ReferenceFile: boxPath, ReferenceSHA256: boxSHA, ReferenceLog: 1,
		RadioFile: radioPath, OffsetMs: -245097, UncertaintyMs: 40, StartMs: startMs - 245097, ReferenceUncertaintyMs: i64(10), ChainUncertaintyMs: i64(50),
		Method: align.MethodGyroMotion, Correlation: 0.93, ResidualPx: 0.2, ClipRate: 1.001001, ClipRateBasis: "agreement", Confidence: align.High}
	return align.Report{Schema: align.ReportSchema, Session: sessionName, OK: true, Results: []align.Result{
		{Job: align.RadioJob, File: radioPath, SHA256: radioSHA, Status: align.StatusOK},
		{Job: align.BlackboxJob, File: boxPath, SHA256: boxSHA, Status: align.StatusOK, Placements: []align.Placement{pl}},
		{Job: align.VideoJob, File: clipPath, SHA256: clipSHA, Status: align.StatusOK, ClipPlacements: []align.ClipPlacement{clip}, Clip: &align.ClipSummary{Outcome: "placed"}},
	}}
}

// rig is a session on disk and the parts a proposal reads.
type rig struct {
	root   string
	t      *testing.T
	in     Input
	record *fakeRecord
	report align.Report
	tr     fakeTraces
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	for _, p := range []string{radioPath, boxPath, clipPath} {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(strings.Repeat("x", 10)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := session.ReadFolder(root, sessionName)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{root: root, t: t, record: newRecord(t), report: syntheticReport(),
		tr: fakeTraces{radioPath: syntheticRadio(), boxPath: syntheticBox()}}
	r.in = Input{Session: sessionName, Version: "test", Folder: folder, Traces: r.tr, Probe: fakeProbe{created: "2018-06-05T05:07:04.000000Z"}, Record: r.record}
	return r
}

func (r *rig) propose() (*Proposal, error) {
	r.in.Align = r.report
	return Propose(context.Background(), r.in)
}

func (r *rig) mustPropose() *Proposal {
	r.t.Helper()
	p, err := r.propose()
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

func counts(p *Proposal, typ string) Counts { return p.Report.Summary[typ] }

func TestAFirstProposalIsNewAndAProposalAgainstItsOwnSubmissionChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.mustPropose()
	for _, typ := range []string{TypeRadio, TypeBlackbox, TypeRecording, TypePlacement} {
		if c := counts(first, typ); c != (Counts{New: 1}) {
			t.Errorf("%s: %+v", typ, c)
		}
	}
	if !first.Report.OK || first.Rel != "2026-12-12/workbench-"+sessionName+"-fpv-analysis.jsonl" {
		t.Fatalf("%+v %s", first.Report.OK, first.Rel)
	}
	// The invariant of review B2: after a submission, the live hash of every line
	// is the SHA-256 of its canonical payload, and a second proposal changes nothing.
	r.record.holds(first)
	second := r.mustPropose()
	for _, typ := range []string{TypeRadio, TypeBlackbox, TypeRecording, TypePlacement} {
		if c := counts(second, typ); c != (Counts{Unchanged: 1}) {
			t.Errorf("%s: %+v", typ, c)
		}
	}
	if withoutHeld(second.Bytes) != withoutHeld(first.Bytes) {
		t.Fatal("the same inputs gave other bytes")
	}
}

func TestTheFileHasItsHeaderAndEveryLineInCanonicalForm(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	text := string(p.Bytes)
	for _, want := range []string{"// source: fpv-analysis\n", "// workbench: test\n", "// session: session:" + sessionName + "\n", "// definitions: ", "analysis.placement v1"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in the header", want)
		}
	}
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(l, "//") {
			continue
		}
		canon, err := wire.Canonical([]byte(l))
		if err != nil || string(canon) != l {
			t.Errorf("a line is not in canonical form:\n%s\n%s", l, canon)
		}
	}
	if strings.Contains(text, "T17:") || strings.Contains(text, time.Now().Format("2006-01-02T15")) {
		t.Error("a run time is in the file")
	}
}

func TestEachEvidenceLineIsFollowedByItsPlacement(t *testing.T) {
	t.Parallel()
	var order []string
	for _, l := range lines(newRig(t).mustPropose()) {
		order = append(order, l.typ)
	}
	want := []string{TypeRadio, TypeBlackbox, TypePlacement, TypeRecording}
	if !reflect.DeepEqual(order, want) {
		t.Fatal(order)
	}
}

func TestTheBlackboxFactHasTheMeasuredValuesSpelledAsPythonSpellsThem(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	box := string(lines(p)[1].payload)
	for _, want := range []string{
		`"at":"2026-12-12T05:37:33.430+11:00"`, `"earliest":"2026-12-12T05:37:33.420+11:00"`, `"latest":"2026-12-12T05:37:33.440+11:00"`, `"basis":"synced"`,
		`"frames":300`, `"log_index":1`, `"duration_s":1.5`, `"mah_fc":299.0`, `"gyro_max_dps":299.0`, `"failsafe_s":0.01`,
		`"flight_modes":["acro"]`, `"craft_name":"AIR75 F"`, `"complete":true`, `"version":"2026.6.0-alpha"`, `"revision":"e92c10887"`,
		`"tool":"blackbox_decode"`, `"version":"` + decoderLabel + `"`, `"cells":1`, `"args":"--unit-rotation raw --unit-vbat V --unit-amperage A"`, `"bytes":10`, `"vbat_start_v":4.15`,
	} {
		if !strings.Contains(box, want) {
			t.Errorf("no %s in\n%s", want, box)
		}
	}
	if strings.Contains(box, "built ") || strings.Contains(box, "sha256:") {
		t.Error("a build stamp was written")
	}
}

func TestTheRadioFactSummarisesTheSensors(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	rad := string(lines(p)[0].payload)
	for _, want := range []string{`"rssi_1_min_dbm":-87.0`, `"rssi_1_mean_dbm":-55.8`, `"link_quality_min_pct":94.0`, `"snr_min_db":3.0`, `"tx_power_max_mw":50.0`,
		`"downlink_rssi_min_dbm":-96.0`, `"downlink_quality_min_pct":84.0`, `"rx_batt_start_v":4.2`, `"rx_batt_min_v":3.3`, `"rx_batt_end_v":3.7`, `"current_max_a":16.9`,
		`"capacity_mah":148.0`, `"tx_batt_v":8.0`, `"interval_s":0.1`, `"duration_s":0.3`, `"rows":4`, `"flight_modes":["AIR","AIR*"]`, `"context":"flight"`, `"model":"Air75II"`,
		`"sensors":["1RSS","2RSS","RQly","RSNR","ANT","RFMD","TPWR","TRSS","TQly","TSNR","Ptch","Roll","Yaw","RxBt","Curr","Capa","Bat%","FM"]`,
		`"source_time":{"basis":"configuration","value":"2026-12-12 05:37:33.450","zone":"Australia/Sydney"}`, `"ended_at":"2026-12-12T05:37:33.750+11:00"`} {
		if !strings.Contains(rad, want) {
			t.Errorf("no %s in\n%s", want, rad)
		}
	}
}

func TestThePlacementIsAtTheSessionsAnchorAndCarriesWhatV1Can(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	pl := string(lines(p)[2].payload)
	for _, want := range []string{
		`"id":"placement:fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/1|fpv-analysis|activity.flight.edgetx|txlog:50970f2cd972|throttle-fit"`,
		`"session_at":"2026-12-11T13:00:00Z"`, `"offset_ms":-20`, `"uncertainty_ms":10`, `"correlation":0.999`, `"residual_us":20.0`, `"status":"placed"`,
		`"target":{"id":"bblog:48f9da638566/1","source":"fpv-analysis","type":"activity.flight.betaflight"}`,
		`"reference":{"id":"txlog:50970f2cd972","source":"fpv-analysis","type":"activity.flight.edgetx"}`,
	} {
		if !strings.Contains(pl, want) {
			t.Errorf("no %s in\n%s", want, pl)
		}
	}
}

func TestAClipsPlacementsAreReportedAndNotWritten(t *testing.T) {
	t.Parallel()
	p := newRig(t).mustPropose()
	if len(p.Report.ClipPlacements) != 1 || !strings.Contains(p.Report.ClipPlacements[0].Status, "not written") || p.Report.ClipPlacements[0].ClipRate != 1.001001 {
		t.Fatalf("%+v", p.Report.ClipPlacements)
	}
	if n := len(find(t, p, TypePlacement)); n != 1 {
		t.Fatalf("%d placements written, want only the log's", n)
	}
	rec := string(lines(p)[3].payload)
	for _, want := range []string{`"id":"rec:0ca407426c1e"`, `"at":"2026-12-12T05:33:28.333+11:00"`, `"kind":"dvr"`, `"container":"mov"`, `"duration_s":280.48`,
		`"device_timestamp":"2018-06-05T05:07:04Z"`, `"fps":60.0`, `"sample_rate_hz":32000.0`, `"channels":1`, `"session_id":"session:` + sessionName + `"`,
		`"earliest":"2026-12-12T05:33:28.283+11:00"`, `"latest":"2026-12-12T05:33:28.383+11:00"`} {
		if !strings.Contains(rec, want) {
			t.Errorf("no %s in\n%s", want, rec)
		}
	}
	if strings.Contains(rec, `"device":`) {
		t.Error("the device is not measured and no fact on Anam holds it, and it was written")
	}
}

func TestAnUnplacedClipIsReportedWithItsReasonAndHasNoFact(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.report.Results[2] = align.Result{Job: align.VideoJob, File: clipPath, SHA256: clipSHA, Status: align.StatusOK,
		Clip: &align.ClipSummary{Outcome: "unplaced", Reason: "no-pack-connected", Detail: "flat picture"}}
	p := r.mustPropose()
	if len(find(t, p, TypeRecording)) != 0 || len(heldFor(p, "no-pack-connected")) != 1 {
		t.Fatalf("%+v", p.Report.Held)
	}
}

func TestPlacementsBelowTheBarsAreHeldAndFirstRowIsNeverSent(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		edit   func(*align.Placement)
		reason string
	}{
		"first row":        {func(p *align.Placement) { p.Method, p.UncertaintyMs, p.Correlation = align.MethodFirstRow, nil, nil }, ReasonMethodNotSent},
		"low confidence":   {func(p *align.Placement) { p.Confidence = align.Low }, ReasonLowConfidence},
		"weak correlation": {func(p *align.Placement) { p.Correlation = f64(0.9) }, ReasonBelowThreshold},
		"large residual":   {func(p *align.Placement) { p.ResidualUs = f64(61) }, ReasonBelowThreshold},
		"no residual":      {func(p *align.Placement) { p.ResidualUs = nil }, ReasonBelowThreshold},
		"pack power on unknown": {func(p *align.Placement) {
			p.Method, p.UncertaintyMs, p.ResidualUs, p.SticksResidualUs = align.MethodPackPowerOn, nil, nil, f64(10)
		}, ReasonBelowThreshold},
		"pack power on wide": {func(p *align.Placement) {
			p.Method, p.UncertaintyMs, p.ResidualUs, p.SticksResidualUs = align.MethodPackPowerOn, i64(51), nil, f64(10)
		}, ReasonBelowThreshold},
		"unknown method": {func(p *align.Placement) { p.Method = "guess" }, ReasonMethodNotSent},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			c.edit(&r.report.Results[1].Placements[0])
			p := r.mustPropose()
			if len(find(t, p, TypeBlackbox)) != 0 || len(find(t, p, TypePlacement)) != 0 {
				t.Fatal("the log was proposed")
			}
			var got []string
			for _, h := range p.Report.Held {
				if h.Kind == "blackbox log" {
					got = append(got, h.Reason)
				}
			}
			if !reflect.DeepEqual(got, []string{c.reason}) {
				t.Fatalf("held for %v, want %s: %+v", got, c.reason, p.Report.Held)
			}
			// The clip that rests on that log has no time to claim through it.
			if len(find(t, p, TypeRecording)) != 0 || len(heldFor(p, ReasonReferenceNotPlaced)) != 1 {
				t.Fatalf("the recording rests on a log that is held: %+v", p.Report.Held)
			}
		})
	}
}

// A pack-power-on placement is sent, with the sticks' residual left in the
// workbench, since v1 has no field for it.
func TestAPackPowerOnPlacementSendsNoSticksResidual(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	pl := &r.report.Results[1].Placements[0]
	pl.Method, pl.UncertaintyMs, pl.ResidualUs, pl.SticksResidualUs, pl.Correlation = align.MethodPackPowerOn, i64(28), nil, f64(35.3), f64(0.981)
	p := r.mustPropose()
	got := find(t, p, TypePlacement)
	if len(got) != 1 || got[0]["residual_us"] != nil || got[0]["correlation"].(float64) != 0.981 || got[0]["method"] != "pack-power-on" {
		t.Fatalf("%v", got)
	}
}

func TestAChangedOffsetSupersedesAndNamesTheFieldAndKind(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.report.Results[1].Placements[0].OffsetMs = -30
	r.report.Results[1].Placements[0].StartMs -= 10
	p := r.mustPropose()
	if c := counts(p, TypePlacement); c != (Counts{Supersede: 1}) {
		t.Fatalf("%+v", c)
	}
	var changes []Change
	for _, f := range p.Report.Facts {
		if f.Type == TypePlacement {
			changes = f.Changes
		}
	}
	if len(changes) != 1 || changes[0].Path != "/offset_ms" || changes[0].Kind != "value" || changes[0].From != "-20" || changes[0].To != "-30" {
		t.Fatalf("%+v", changes)
	}
	// The log's own time moved with it, and says so as a time and not a text.
	for _, f := range p.Report.Facts {
		if f.Type == TypeBlackbox {
			var at *Change
			for i := range f.Changes {
				if f.Changes[i].Path == "/at" {
					at = &f.Changes[i]
				}
			}
			if at == nil || at.Kind != "time" || at.DeltaMs == nil || *at.DeltaMs != -10 {
				t.Fatalf("%+v", f.Changes)
			}
		}
	}
}

// A number spelled another way is a change to Anam, and the report says that is
// all it is.
func TestADifferentSpellingOfTheSameNumberIsReportedAsSpelling(t *testing.T) {
	t.Parallel()
	changes, err := diffPayloads([]byte(`{"a":5,"b":[1,2],"c":"x","d":1.50,"e":{"f":true},"g":"2026-12-12T05:37:33.43+11:00","h":7}`),
		[]byte(`{"a":5.0,"b":[1,3],"c":"y","d":1.5,"e":{"f":false},"g":"2026-12-12T05:37:33.430+11:00","i":1}`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range changes {
		got[c.Path] = c.Kind
	}
	want := map[string]string{"/a": "spelling", "/b": "value", "/c": "text", "/d": "spelling", "/e/f": "value", "/g": "spelling", "/h": "removed", "/i": "added"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}

// What Anam holds that this run no longer places is answered with a reason code
// and not retracted, and a placement of another session is left alone.
func TestAPlacementAnamHoldsThatIsNoLongerPlacedIsSentUnplacedWithAReason(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.mustPropose()
	r.record.holds(first)
	// Another session's placement, at another anchor.
	other := `{"id":"placement:x","session_at":"2026-12-05T13:00:00Z","target":{"source":"fpv-analysis","type":"activity.flight.betaflight","id":"bblog:111111111111/1"},` +
		`"reference":{"source":"fpv-analysis","type":"activity.flight.edgetx","id":"txlog:222222222222"},"method":"throttle-fit","status":"placed","offset_ms":1}`
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypePlacement, Source: Source, Status: "admitted", Payload: json.RawMessage(other)})
	// A better aligner now places the log by the pack's power-on, not the throttle.
	pl := &r.report.Results[1].Placements[0]
	pl.Method, pl.UncertaintyMs, pl.ResidualUs, pl.SticksResidualUs, pl.Correlation = align.MethodPackPowerOn, i64(28), nil, f64(35.3), f64(0.981)
	second := r.mustPropose()
	var status []string
	for _, m := range find(t, second, TypePlacement) {
		status = append(status, fmt.Sprintf("%s:%s:%v", m["method"], m["status"], m["reason"]))
	}
	want := []string{"pack-power-on:placed:<nil>", "throttle-fit:unplaced:" + ReasonMethodNA}
	if !reflect.DeepEqual(status, want) {
		t.Fatal(status)
	}
	for _, m := range find(t, second, TypePlacement) {
		if m["status"] == "unplaced" && (m["offset_ms"] != nil || m["uncertainty_ms"] != nil) {
			t.Fatal("an unplaced placement carries an offset")
		}
		if m["id"] == "placement:x" {
			t.Fatal("another session's placement was touched")
		}
	}
	// And sending it again, with Anam now holding it, is a no-op.
	r.record.holds(second)
	third := r.mustPropose()
	for _, typ := range Types {
		if c := counts(third, typ); c.New != 0 || c.Supersede != 0 {
			t.Errorf("%s: %+v", typ, c)
		}
	}
	// The `// held:` lines say what Anam held when the file was made, so only the
	// lines of facts are compared.
	if withoutHeld(third.Bytes) != withoutHeld(second.Bytes) {
		t.Fatal("the bytes moved")
	}
}

func TestAPlacementWhoseLogHasNoPartnerNowIsRetiredAsNoPartner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.report.Results[1].Placements = nil
	r.report.Results[1].Unplaced = []align.Unplaced{{Log: 1, Reason: "no radio log pairs"}}
	p := r.mustPropose()
	var reasons []any
	for _, m := range find(t, p, TypePlacement) {
		reasons = append(reasons, m["reason"])
	}
	if !reflect.DeepEqual(reasons, []any{ReasonNoPartner}) {
		t.Fatal(reasons)
	}
}

func TestAnamNotAnsweringWritesNothingAndSaysSo(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.down = &anam.Error{Kind: anam.ErrNotAnswering, Op: "GET /v1/definitions/{type}", Detail: "connection refused"}
	p, err := r.propose()
	if !errors.Is(err, ErrNotAnswering) || len(p.Bytes) != 0 || p.Report.OK || p.Report.Error == "" {
		t.Fatalf("%v %d", err, len(p.Bytes))
	}
	out := t.TempDir()
	w, _ := writer.New(out, 0)
	if err := p.Commit(w); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Fatal("a file was written with Anam down:", entries)
	}
}

func TestAPayloadThatBreaksTheLiveDefinitionStopsTheProposal(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.defs[TypeBlackbox] = strings.Replace(r.record.defs[TypeBlackbox], `"duration_s": {`, `"duration_s": {
    "maximum": 1,`, 1)
	if r.record.defs[TypeBlackbox] == newRecord(t).defs[TypeBlackbox] {
		t.Fatal("the test did not change the definition")
	}
	p, err := r.propose()
	if !errors.Is(err, ErrInvalid) || len(p.Bytes) != 0 || !strings.Contains(err.Error(), "bblog:48f9da638566/1") || !strings.Contains(err.Error(), "/duration_s") {
		t.Fatalf("%v", err)
	}
}

func TestAPlacementIdThatIsNotWhatTheTemplateBuildsStopsTheProposal(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	def, err := compile(mustDef(t, r.record, TypePlacement))
	if err != nil {
		t.Fatal(err)
	}
	p := r.mustPropose()
	good := lines(p)[2]
	if err := def.check(good.id, good.payload); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(good.payload), "|throttle-fit", "|throttle", 1)
	if err := def.check(good.id, []byte(bad)); err == nil || !strings.Contains(err.Error(), "identity template") {
		t.Fatal(err)
	}
}

func mustDef(t *testing.T, r *fakeRecord, typ string) anam.Definition {
	t.Helper()
	d, err := r.Definition(context.Background(), typ)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Local midnight of the date in the session's id, in the zone of Anam's
// definitions, is the anchor; the offset comes from the tz database for that
// date unless the session file gives one.
func TestTheAnchorAndTheOffsetFollowTheSessionsDate(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := r.mustPropose()
	if !strings.Contains(string(p.Bytes), `"session_at":"2026-12-11T13:00:00Z"`) || !strings.Contains(string(p.Bytes), "+11:00") ||
		len(p.Report.Assumptions) != 1 || !strings.Contains(p.Report.Assumptions[0], "add a session.yaml") || strings.Contains(strings.ToLower(p.Report.Assumptions[0]), "pending") {
		t.Fatalf("%v", p.Report.Assumptions)
	}
	// A session file's offset is used, and nothing is assumed.
	r2 := newRig(t)
	r2.in.Meta = &session.Metadata{Version: 1, RadioUTCOffset: "+05:30"}
	p2 := r2.mustPropose()
	if !strings.Contains(string(p2.Bytes), "T05:37:33.430+05:30") || len(p2.Report.Assumptions) != 0 {
		t.Fatalf("%v", p2.Report.Assumptions)
	}
	// A winter date has the other offset, with no change to the code.
	if off := func() string {
		r3 := newRig(t)
		r3.in.Session = "2026-06-05-x"
		q, err := r3.propose()
		_ = err
		return q.Report.Assumptions[0]
	}(); !strings.Contains(off, "+10:00") {
		t.Fatal(off)
	}
}

func TestTheJudgementOfTheSessionFileBecomesTheNote(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Meta = &session.Metadata{Version: 1, Judgement: map[string]session.Judgement{
		"txlog:50970f2cd972": {Note: "Arm switch on, arming blocked; never armed."}, "rec:0ca407426c1e": {Note: "Pack 1."}}}
	p := r.mustPropose()
	if !strings.Contains(string(lines(p)[0].payload), `"note":"Arm switch on, arming blocked; never armed."`) || !strings.Contains(string(lines(p)[3].payload), `"note":"Pack 1."`) {
		t.Fatal("a note was not carried")
	}
}

func TestFlightsAndEventsThatNameASupersededFactAreListedToResend(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.record.entries = append(r.record.entries,
		anam.Entry{Type: "activity.flight", Source: "fpv-records", Status: "admitted", Payload: json.RawMessage(`{"id":"flight:2026-12-12-pack-1","arms":[{"log_id":"bblog:48f9da638566/1"}]}`)},
		anam.Entry{Type: "activity.flight", Source: "fpv-records", Status: "admitted", Payload: json.RawMessage(`{"id":"flight:other","arms":[{"log_id":"bblog:ffffffffffff/1"}]}`)})
	r.report.Results[1].Placements[0].StartMs += 7
	p := r.mustPropose()
	if len(p.Report.ToResend) != 1 || p.Report.ToResend[0].ID != "flight:2026-12-12-pack-1" || p.Report.ToResend[0].Names != "bblog:48f9da638566/1" {
		t.Fatalf("%+v", p.Report.ToResend)
	}
}

// A payload holds no float of any width, so no number is spelled by the JSON
// encoder instead of by wire (review 3.3 H1).
func TestNoPayloadTypeHasAFloat(t *testing.T) {
	t.Parallel()
	for _, v := range []any{Blackbox{}, Radio{}, Recording{}, Placement{}, VideoQuality{}} {
		if err := wire.NoFloats(reflect.TypeOf(v)); err != nil {
			t.Error(err)
		}
	}
}

func TestAnAlignThatStoppedStopsTheProposalAndAFileExtractHasNotReachedIsTheCallersStep(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.report.Error = "the data root is not answering"
	if p, err := r.propose(); err == nil || len(p.Bytes) != 0 {
		t.Fatal("a stopped align was proposed from")
	}
	// A real align over the session on disk, with a cache that holds nothing:
	// every file is skipped, which is a step the caller missed.
	r2 := newRig(t)
	cfg := config.Config{DataRoot: r2.root}
	r2.report = align.RunReader(context.Background(), cfg, sessionName, emptyCache{}, align.Options{Version: "test", WithoutVideo: true})
	if _, err := r2.propose(); !errors.Is(err, ErrNeedsExtract) {
		t.Fatalf("%v", err)
	}
}

// emptyCache is a cache that holds nothing extracted.
type emptyCache struct{}

func (emptyCache) Read(context.Context, session.Evidence) (traces.File, error) {
	return traces.File{}, extract.ErrNotExtracted
}

func (emptyCache) Digest(_ context.Context, ev session.Evidence) (string, error) {
	return ev.SHA256, nil
}

func TestACommittedProposalIsWrittenOnceAndLeftAloneAfterwards(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	out := t.TempDir()
	w, err := writer.New(out, 0)
	if err != nil {
		t.Fatal(err)
	}
	p := r.mustPropose()
	if err := p.Commit(w); err != nil || p.Report.Files[0].Outcome != "written" {
		t.Fatal(err, p.Report.Files)
	}
	got, err := os.ReadFile(filepath.Join(out, p.Rel))
	if err != nil || string(got) != string(p.Bytes) {
		t.Fatal(err)
	}
	again := r.mustPropose()
	if err := again.Commit(w); err != nil || again.Report.Files[0].Outcome != "unchanged" {
		t.Fatal(err, again.Report.Files)
	}
}

func TestAProposalWithNoFactsWritesNoFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.report.Results = nil
	p := r.mustPropose()
	out := t.TempDir()
	w, _ := writer.New(out, 0)
	if err := p.Commit(w); err != nil || len(p.Bytes) != 0 {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Fatal("an empty file was made:", entries)
	}
}

func TestADefinitionOfAnotherVersionIsNamedInTheHeaderAndTheReport(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.defs[TypeRadio] = strings.Replace(r.record.defs[TypeRadio], `"definition_version": 1`, `"definition_version": 2`, 1)
	p := r.mustPropose()
	if p.Report.Definitions[TypeRadio] != 2 || !strings.Contains(string(p.Bytes), "activity.flight.edgetx v2") {
		t.Fatalf("%v", p.Report.Definitions)
	}
}

// livePlacementOf tells the record it holds a placement of another session, built
// from the ids of files this session's folder does not have, on the same anchor.
func (r *rig) holdsOtherSessionsPlacement(sessionAt string) string {
	const id = "placement:fpv-analysis|activity.flight.betaflight|bblog:111111111111/1|fpv-analysis|activity.flight.edgetx|txlog:222222222222|throttle-fit"
	other := `{"id":"` + id + `","session_at":"` + sessionAt + `","target":{"source":"fpv-analysis","type":"activity.flight.betaflight","id":"bblog:111111111111/1"},` +
		`"reference":{"source":"fpv-analysis","type":"activity.flight.edgetx","id":"txlog:222222222222"},"method":"throttle-fit","status":"placed","offset_ms":1}`
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypePlacement, Source: Source, Status: "admitted", Payload: json.RawMessage(other)})
	return id
}

func unplacedReasons(t *testing.T, p *Proposal) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range find(t, p, TypePlacement) {
		if m["status"] == "unplaced" {
			out[m["id"].(string)], _ = m["reason"].(string)
		}
	}
	return out
}

func factsOf(p *Proposal, typ string) (out []FactReport) {
	for _, f := range p.Report.Facts {
		if f.Type == typ {
			out = append(out, f)
		}
	}
	return out
}

func heldFor(p *Proposal, reason string) (out []Held) {
	for _, h := range p.Report.Held {
		if h.Reason == reason {
			out = append(out, h)
		}
	}
	return out
}

// A file that failed gave no result, and nothing was measured to say its
// placements no longer stand. They are left as they are (not retired), the file
// is held with its reason, and the run is not ok. A retry that may help, or a
// radio log that failed, writes nothing: exit 3 for a retry, 1 otherwise. A
// blackbox log or a clip that failed with no retry to help is held and the rest is
// written, with exit 1 (the workbench's own call, for Matt to overrule).
func TestAFailedFileIsHeldAndItsPlacementsAreNotRetired(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		file    int
		retry   bool
		written bool
	}{
		"a blackbox file that did not decode":       {1, false, true},
		"a blackbox file, retryable":                {1, true, false},
		"a radio log that did not parse":            {0, false, false},
		"a clip whose motion is unreadable":         {2, true, false},
		"a clip that is damaged and no retry helps": {2, false, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			first := r.mustPropose()
			r.record.holds(first)
			res := r.report.Results[c.file]
			r.report.Results[c.file] = align.Result{Job: res.Job, File: res.File, SHA256: res.SHA256, Status: align.StatusFailed, Reason: "the decoder failed", RetryMayHelp: c.retry}
			p, err := r.propose()
			if !errors.Is(err, ErrIncomplete) || errors.Is(err, ErrRetryable) != c.retry || errors.Is(err, ErrNotAnswering) || errors.Is(err, ErrPartial) != c.written {
				t.Fatalf("retry %v: %v", c.retry, err)
			}
			if p.Report.OK || p.Report.Error == "" || (len(p.Bytes) != 0) != c.written {
				t.Fatalf("ok %v, error %q, %d bytes", p.Report.OK, p.Report.Error, len(p.Bytes))
			}
			// Nothing is sent as unplaced, whichever file failed.
			for _, f := range factsOf(p, TypePlacement) {
				if f.Outcome != OutcomeUnchanged {
					t.Errorf("a placement is %s: %+v", f.Outcome, f)
				}
			}
			held := heldFor(p, ReasonFileFailed)
			if len(held) != 1 || held[0].What != res.File || held[0].Detail != "the decoder failed" {
				t.Fatalf("%+v", p.Report.Held)
			}
			if len(heldFor(p, ReasonEvidenceMissing)) != 0 {
				t.Fatal("a failed file was called missing")
			}
			if !c.written && len(p.Report.Files) > 0 && !strings.Contains(p.Report.Files[0].Outcome, "not written") {
				t.Fatalf("%+v", p.Report.Files)
			}
			if c.written {
				for _, l := range lines(p) {
					if strings.Contains(string(l.payload), `"unplaced"`) {
						t.Fatal("a placement was retired")
					}
				}
			}
		})
	}
}

// The command writes the rest, and still returns the error, when a file failed
// and no retry would help; and writes nothing when a retry may help.
func TestRunWritesTheRestWhenAFileFailedAndNothingWhenARetryMayHelp(t *testing.T) {
	t.Parallel()
	for retry, wantFile := range map[bool]bool{false: true, true: false} {
		r := newRig(t)
		res := r.report.Results[1]
		r.report.Results[1] = align.Result{Job: res.Job, File: res.File, SHA256: res.SHA256, Status: align.StatusFailed, Reason: "x", RetryMayHelp: retry}
		p, err := r.propose()
		if err == nil {
			t.Fatal("no error")
		}
		out := t.TempDir()
		w, werr := writer.New(out, 0)
		if werr != nil {
			t.Fatal(werr)
		}
		// This is what Run does with the proposal that comes back.
		if errors.Is(err, ErrPartial) {
			if cerr := p.Commit(w); cerr != nil {
				t.Fatal(cerr)
			}
		}
		_, statErr := os.Stat(filepath.Join(out, p.Rel))
		if wrote := p.Rel != "" && statErr == nil; wrote != wantFile {
			t.Fatalf("retry %v: file written is %v, want %v", retry, wrote, wantFile)
		}
	}
}

// A failed blackbox file leaves its live placement as it is, says so in the
// report, and lists the fact whose synced time rests on it.
func TestAFailedBlackboxFilesPlacementIsListedAsLeftAndItsFactAsStale(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	res := r.report.Results[1]
	r.report.Results[1] = align.Result{Job: res.Job, File: res.File, SHA256: res.SHA256, Status: align.StatusFailed, Reason: "blackbox_decode failed"}
	p, _ := r.propose()
	left := heldFor(p, ReasonNotJudged)
	if len(left) != 1 || !strings.Contains(left[0].What, "bblog:48f9da638566/1") {
		t.Fatalf("%+v", p.Report.Held)
	}
	// The fact for the log, and the recording that rested on it.
	if len(p.Report.StaleSynced) != 2 || p.Report.StaleSynced[0].ID != "bblog:48f9da638566/1" || p.Report.StaleSynced[0].Basis != "synced" ||
		!strings.Contains(p.Report.StaleSynced[0].Why, ReasonFileFailed) || p.Report.StaleSynced[1].Why != ReasonReferenceNotPlaced {
		t.Fatalf("%+v", p.Report.StaleSynced)
	}
}

// A radio log that failed makes the pairing unknown, so a log with no partner
// is not retired on that word.
func TestAFailedRadioLogDoesNotRetireTheLogsItMayHavePaired(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.report.Results[0] = align.Result{Job: align.RadioJob, File: radioPath, SHA256: radioSHA, Status: align.StatusFailed, Reason: "cannot read"}
	r.report.Results[1].Placements = nil
	r.report.Results[1].Unplaced = []align.Unplaced{{Log: 1, Reason: "no radio log pairs"}}
	p, err := r.propose()
	if !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
	for _, f := range factsOf(p, TypePlacement) {
		t.Errorf("a placement is in the report: %+v", f)
	}
	if len(heldFor(p, ReasonNotJudged)) != 1 {
		t.Fatalf("%+v", p.Report.Held)
	}
}

// Two sessions on one date share the anchor. A placement of the other session is
// not this folder's to retire, whatever its anchor says.
func TestTwoSessionsOnOneDateDoNotRetireEachOthersPlacements(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	other := r.holdsOtherSessionsPlacement("2026-12-11T13:00:00Z")
	// This session now places nothing, so it retires its own and only its own.
	r.report.Results[1].Placements = nil
	r.report.Results[1].Unplaced = []align.Unplaced{{Log: 1, Reason: "no radio log pairs"}}
	p := r.mustPropose()
	got := unplacedReasons(t, p)
	if len(got) != 1 || got["placement:fpv-analysis|activity.flight.betaflight|bblog:48f9da638566/1|fpv-analysis|activity.flight.edgetx|txlog:50970f2cd972|throttle-fit"] != ReasonNoPartner {
		t.Fatalf("%v", got)
	}
	if _, touched := got[other]; touched {
		t.Fatal("the other session's placement was retired")
	}
	for _, h := range p.Report.Held {
		if strings.Contains(h.What, "111111111111") {
			t.Fatalf("the other session's placement was reported: %+v", h)
		}
	}
}

// A target that is gone from the folder while its radio log is still there is
// evidence-missing, and only then.
func TestATargetReallyGoneFromTheFolderIsRetiredAsEvidenceMissing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	if err := os.Remove(filepath.Join(r.root, filepath.FromSlash(boxPath))); err != nil {
		t.Fatal(err)
	}
	folder, err := session.ReadFolder(r.root, sessionName)
	if err != nil {
		t.Fatal(err)
	}
	r.in.Folder = folder
	r.report.Results = slices.DeleteFunc(r.report.Results, func(res align.Result) bool { return res.Job == align.BlackboxJob })
	r.report.Results[1].ClipPlacements = nil
	r.report.Results[1].Clip = &align.ClipSummary{Outcome: "unplaced", Reason: "no-pack-connected"}
	p := r.mustPropose()
	got := unplacedReasons(t, p)
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	for _, reason := range got {
		if reason != ReasonEvidenceMissing {
			t.Fatalf("%v", got)
		}
	}
	if !p.Report.OK {
		t.Fatalf("a file that is gone is not a failure: %s", p.Report.Error)
	}
	// The unplaced clip's recording is stale too, for its own reason.
	var why []string
	for _, st := range p.Report.StaleSynced {
		why = append(why, st.ID+": "+st.Why)
	}
	want := []string{"bblog:48f9da638566/1: its placement is retired as evidence-missing", "rec:0ca407426c1e: no-pack-connected"}
	if !reflect.DeepEqual(why, want) {
		t.Fatalf("%q", why)
	}
}

// A log held by a bar is not proposed again, and the fact Anam holds for it keeps
// its synced time: the report lists it (review 3.3 S6).
func TestAFactWhosePlacementIsHeldIsListedAsStale(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.report.Results[1].Placements[0].Correlation = f64(0.5)
	p := r.mustPropose()
	if got := unplacedReasons(t, p); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if len(p.Report.StaleSynced) != 2 || p.Report.StaleSynced[0].Type != TypeBlackbox || !strings.Contains(p.Report.StaleSynced[0].Why, ReasonBelowThreshold) {
		t.Fatalf("%+v", p.Report.StaleSynced)
	}
}

// secondLog adds a second log to the blackbox file, placed as the first is, so
// that a clip can rest on either.
func (r *rig) secondLog() {
	box := syntheticBox()
	l2 := box.Logs[0]
	l2.Index = 2
	box.Logs = append(box.Logs, l2)
	r.tr[boxPath] = box
	pl := r.report.Results[1].Placements[0]
	pl.Log = 2
	r.report.Results[1].Placements = append(r.report.Results[1].Placements, pl)
}

// onLog2 is the clip's placement on the second log, with its own uncertainty.
func (r *rig) clipOnLog2(chainMs int64) align.ClipPlacement {
	cp := r.report.Results[2].ClipPlacements[0]
	cp.ReferenceLog, cp.ChainUncertaintyMs = 2, i64(chainMs)
	return cp
}

func recordingOf(t *testing.T, p *Proposal) FactReport {
	t.Helper()
	f := factsOf(p, TypeRecording)
	if len(f) != 1 {
		t.Fatalf("%d recordings: %+v", len(f), p.Report.Held)
	}
	return f[0]
}

// The picture's fit comes out a few milliseconds apart on another machine. When
// Anam holds the recording and the new placement is the same statement known
// again, the held time stands and the line is a no-op, and the report says that it
// kept it (review 3.3 S2).
func TestAStartInsideTheHeldWindowKeepsTheHeldTime(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.mustPropose()
	r.record.holds(first)
	clip := &r.report.Results[2].ClipPlacements[0]
	clip.StartMs += 30 // the held window is 50 ms either side
	clip.ChainUncertaintyMs = i64(55)
	p := r.mustPropose()
	if c := counts(p, TypeRecording); c != (Counts{Unchanged: 1}) {
		t.Fatalf("%+v %+v", c, factsOf(p, TypeRecording))
	}
	kept := recordingOf(t, p).Kept
	if !strings.Contains(kept, "held time stands") || !strings.Contains(kept, "bblog:48f9da638566/1") {
		t.Fatalf("kept %q", kept)
	}
	if withoutHeld(p.Bytes) != withoutHeld(first.Bytes) {
		t.Fatal("the bytes moved")
	}
}

// A new window within 20 per cent of the held one, tighter or wider, is the same
// statement known again (third round, S3).
func TestANewWindowWithinTheMarginEitherWayKeepsTheHeldTime(t *testing.T) {
	t.Parallel()
	for _, unc := range []int64{41, 45, 55, 59} {
		r := newRig(t)
		r.record.holds(r.mustPropose())
		r.report.Results[2].ClipPlacements[0].StartMs += 10
		r.report.Results[2].ClipPlacements[0].ChainUncertaintyMs = i64(unc)
		if p := r.mustPropose(); counts(p, TypeRecording) != (Counts{Unchanged: 1}) {
			t.Errorf("an uncertainty of %d ms against 50: %+v", unc, counts(p, TypeRecording))
		}
	}
}

// Each of the four conditions is needed: the start inside the held window, the
// held time inside the new window, a new uncertainty no smaller than the held one,
// and exactly the same log (bblog:X/1 is not bblog:X/10).
func TestTheHeldTimeIsKeptOnlyWhenAllFourConditionsHold(t *testing.T) {
	t.Parallel()
	edits := map[string]func(*rig){
		"the start is outside the held window": func(r *rig) { r.report.Results[2].ClipPlacements[0].StartMs += 80 },
		"the new window is much tighter": func(r *rig) {
			r.report.Results[2].ClipPlacements[0].StartMs += 10
			r.report.Results[2].ClipPlacements[0].ChainUncertaintyMs = i64(30)
		},
		"the new window is much wider": func(r *rig) {
			r.report.Results[2].ClipPlacements[0].StartMs += 10
			r.report.Results[2].ClipPlacements[0].ChainUncertaintyMs = i64(65)
		},
		"the held time is outside the new window": func(r *rig) {
			// Held at 28.333, as a window that is not centred on it.
			for i, e := range r.record.entries {
				if e.Type == TypeRecording {
					r.record.entries[i].Payload = json.RawMessage(strings.Replace(string(e.Payload), `"at":"2026-12-12T05:33:28.333+11:00"`, `"at":"2026-12-12T05:33:28.290+11:00"`, 1))
					r.record.entries[i].ContentHash = "sha256:edited"
				}
			}
			r.report.Results[2].ClipPlacements[0].StartMs += 30
			r.report.Results[2].ClipPlacements[0].ChainUncertaintyMs = i64(50)
		},
		"the log is another whose number begins the same": func(r *rig) {
			for i, e := range r.record.entries {
				if e.Type == TypeRecording {
					r.record.entries[i].Payload = json.RawMessage(strings.Replace(string(e.Payload), "bblog:48f9da638566/1,", "bblog:48f9da638566/10,", 1))
					r.record.entries[i].ContentHash = "sha256:edited"
				}
			}
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.record.holds(r.mustPropose())
			edit(r)
			p := r.mustPropose()
			if c := counts(p, TypeRecording); c != (Counts{Supersede: 1}) || recordingOf(t, p).Kept != "" {
				t.Fatalf("%+v kept %q", c, recordingOf(t, p).Kept)
			}
		})
	}
}

// The log the held time rests on is preferred while its uncertainty is within 20
// per cent of the best placement's, and is given up for a placement that is much
// better (third round, S3).
func TestTheHeldReferenceIsPreferredOnlyWhileItIsNearTheBest(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		chainOnLog2 int64
		wantLog     string
	}{
		"log 2 is a little better (50 against 45)": {45, "bblog:48f9da638566/1,"},
		"log 2 is just inside the margin":          {42, "bblog:48f9da638566/1,"},
		"log 2 is much better (50 against 30)":     {30, "bblog:48f9da638566/2,"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.secondLog()
			r.record.holds(r.mustPropose()) // rests on log 1, the only placement
			r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(c.chainOnLog2))
			p := r.mustPropose()
			rec := find(t, p, TypeRecording)[0]
			if note := rec["timing"].(map[string]any)["note"].(string); !strings.Contains(note, c.wantLog) {
				t.Fatal(note)
			}
		})
	}
	// With the held reference no longer clearing the bars, the other one is taken.
	r := newRig(t)
	r.secondLog()
	r.record.holds(r.mustPropose())
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(45))
	r.report.Results[2].ClipPlacements[0].Correlation = 0.2
	rec := find(t, r.mustPropose(), TypeRecording)[0]
	if note := rec["timing"].(map[string]any)["note"].(string); !strings.Contains(note, "bblog:48f9da638566/2,") {
		t.Fatal(note)
	}
}

// A recording never claims a synced time through a log that is held: another
// placed log is taken if one clears the bars, and none is a hold.
func TestAClipRestsOnAPlacedLogAndOnlyOnOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.secondLog()
	// Log 1 is better for the clip, but its placement is held by a bar.
	r.report.Results[1].Placements[0].Correlation = f64(0.5)
	r.report.Results[2].ClipPlacements[0].ChainUncertaintyMs = i64(20)
	r.report.Results[2].ClipPlacements = append(r.report.Results[2].ClipPlacements, r.clipOnLog2(60))
	p := r.mustPropose()
	rec := find(t, p, TypeRecording)
	if len(rec) != 1 || !strings.Contains(rec[0]["timing"].(map[string]any)["note"].(string), "bblog:48f9da638566/2,") {
		t.Fatalf("%v", rec)
	}
	var held int
	for _, c := range p.Report.ClipPlacements {
		if strings.Contains(c.Status, ReasonReferenceNotPlaced) {
			held++
		}
	}
	if held != 1 {
		t.Fatalf("%+v", p.Report.ClipPlacements)
	}
	// With log 2 held too, there is none.
	r.report.Results[1].Placements[1].Correlation = f64(0.5)
	p = r.mustPropose()
	if len(find(t, p, TypeRecording)) != 0 || len(heldFor(p, ReasonReferenceNotPlaced)) != 1 {
		t.Fatalf("%+v", p.Report.Held)
	}
}

// An ffprobe that fails is a failed file whose retry may help, and not a silent hold.
func TestAnFFprobeThatFailsIsAFailedFileToRetry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Probe = fakeProbe{err: errors.New("ffprobe stopped")}
	p, err := r.propose()
	if !errors.Is(err, ErrIncomplete) || !errors.Is(err, ErrRetryable) || len(p.Bytes) != 0 {
		t.Fatalf("%v", err)
	}
	if h := heldFor(p, ReasonFileFailed); len(h) != 1 || h[0].Kind != "recording" || !strings.Contains(h[0].Detail, "ffprobe") {
		t.Fatalf("%+v", p.Report.Held)
	}
}

// A radio log whose traces hold other than one log says so, and no retry helps.
func TestARadioLogWithTwoLogsSaysSoAndIsNotRetryable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	two := syntheticRadio()
	two.Logs = append(two.Logs, two.Logs[0])
	r.tr[radioPath] = two
	p, err := r.propose()
	if !errors.Is(err, ErrIncomplete) || errors.Is(err, ErrRetryable) {
		t.Fatalf("%v", err)
	}
	h := heldFor(p, ReasonFileFailed)
	if len(h) != 1 || !strings.Contains(h[0].Detail, "hold 2 logs") || strings.Contains(h[0].Detail, "nil") {
		t.Fatalf("%+v", h)
	}
}

// The device's timestamp is the container's creation_time, spelled one way, and
// is left out when the container has none. The file's modification time is the
// copy's and never stands in for it (review 3.3 S3).
func TestTheDeviceTimestampIsTheContainersCreationTimeSpelledOneWay(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ created, want string }{
		"ffprobe's microseconds": {"2018-06-05T05:07:04.000000Z", "2018-06-05T05:07:04Z"},
		"a space and no zone":    {"2018-06-05 05:07:04", "2018-06-05T05:07:04Z"},
		"another zone":           {"2018-06-05T15:07:04+10:00", "2018-06-05T05:07:04Z"},
		"none":                   {"", ""},
		"not a time":             {"yesterday", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.in.Probe = fakeProbe{created: c.created}
			rec := find(t, r.mustPropose(), TypeRecording)[0]
			got, _ := rec["device_timestamp"].(string)
			if got != c.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

// What the workbench cannot measure is carried from the fact Anam holds and
// listed as carried, so that nothing is removed: the goggles and the device's
// timestamp when the container has none (review 3.3 S5). The cell count is not
// carried: a log with no header values leaves it out and lists it (third round, S4).
func TestWhatCannotBeMeasuredIsCarriedFromTheFactAnamHoldsAndListed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Probe = fakeProbe{} // no creation_time
	box := syntheticBox()
	delete(box.Logs[0].Info, "vbat_ref")
	r.tr[boxPath] = box
	// Anam holds the facts as the Python producer wrote them.
	r.record.entries = append(r.record.entries,
		anam.Entry{Type: TypeRecording, Source: Source, Status: "admitted", ContentHash: "sha256:x", Payload: json.RawMessage(
			`{"id":"rec:0ca407426c1e","device":"item:cobra-x-v4","device_timestamp":"2018-06-05T15:07:04","kind":"dvr"}`)},
		anam.Entry{Type: TypeBlackbox, Source: Source, Status: "admitted", ContentHash: "sha256:y", Payload: json.RawMessage(
			`{"id":"bblog:48f9da638566/1","battery":{"cells":2},"decoder":{"tool":"blackbox_decode","version":"blackbox-tools 49e18ca"}}`)})
	p := r.mustPropose()
	rec, bb := find(t, p, TypeRecording)[0], find(t, p, TypeBlackbox)[0]
	if rec["device"] != "item:cobra-x-v4" || rec["device_timestamp"] != "2018-06-05T15:07:04" {
		t.Fatalf("%v", rec)
	}
	if _, has := bb["battery"].(map[string]any)["cells"]; has || bb["decoder"].(map[string]any)["version"] != decoderLabel {
		t.Fatalf("%v", bb)
	}
	listed := false
	for _, a := range p.Report.Assumptions {
		listed = listed || strings.Contains(a, "battery.cells is left out of 1 blackbox facts (bblog:48f9da638566/1)")
	}
	if !listed {
		t.Fatalf("%v", p.Report.Assumptions)
	}
	got := map[string][]string{}
	for _, c := range p.Report.Carried {
		got[c.Type+" "+c.Field] = c.Facts
		if c.Why == "" {
			t.Errorf("%+v has no reason", c)
		}
	}
	want := map[string][]string{
		TypeRecording + " device":           {"rec:0ca407426c1e"},
		TypeRecording + " device_timestamp": {"rec:0ca407426c1e"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	// Nothing is removed from the facts Anam holds but the fields the producer
	// no longer has: no field of the carried three is among the changes.
	for _, f := range p.Report.Facts {
		for _, ch := range f.Changes {
			if ch.Kind == "removed" && (ch.Path == "/device" || ch.Path == "/device_timestamp" || ch.Path == "/decoder/version") {
				t.Errorf("%s: %+v", f.ID, ch)
			}
		}
	}
}

// A fact that Anam does not hold has nothing to carry, and no field is invented.
func TestNothingIsCarriedWhenAnamHoldsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Probe = fakeProbe{}
	p := r.mustPropose()
	if len(p.Report.Carried) != 0 {
		t.Fatalf("%+v", p.Report.Carried)
	}
	if rec := find(t, p, TypeRecording)[0]; rec["device"] != nil || rec["device_timestamp"] != nil {
		t.Fatalf("%v", rec)
	}
}

// A placement that has no correlation says so plainly, and not as "correlation
// none is under 0.00" (review 3.3 N7).
func TestAPlacementWithNoCorrelationSaysSoPlainly(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	pl := &r.report.Results[1].Placements[0]
	pl.Method, pl.UncertaintyMs, pl.ResidualUs, pl.SticksResidualUs, pl.Correlation = align.MethodPackPowerOn, i64(28), nil, nil, nil
	p := r.mustPropose()
	if h := heldFor(p, ReasonBelowThreshold); len(h) != 1 {
		t.Fatalf("%+v", p.Report.Held)
	}
	d := heldFor(p, ReasonBelowThreshold)[0].Detail
	if !strings.Contains(d, "no correlation was measured") || strings.Contains(d, "none") || strings.Contains(d, "0.00") {
		t.Fatal(d)
	}
	pl.Correlation, pl.ResidualUs = f64(0.99), nil
	pl.Method, pl.SticksResidualUs = align.MethodThrottle, nil
	if reason, detail := judgeLog(*pl); reason != ReasonBelowThreshold || detail != "no residual was measured" {
		t.Fatal(reason, detail)
	}
}

// The cell count is Betaflight's rule: the least n from one to eight with the
// starting voltage no more than n times the greatest cell voltage (third round,
// S4). The header's values are in hundredths of a volt.
func TestTheCellCountFollowsBetaflightsRule(t *testing.T) {
	t.Parallel()
	info := func(ref, limits string) traces.Log {
		return traces.Log{Info: map[string]string{"vbat_ref": ref, "vbat_cell_voltage": limits}}
	}
	for name, c := range map[string]struct {
		ref, limits string
		want        int64
	}{
		"a 1S pack as 12-12 flew":        {"421", "330,360,440", 1},
		"a flat 1S pack":                 {"381", "330,360,440", 1},
		"exactly the cell limit":         {"440", "330,360,440", 1},
		"one hundredth over the limit":   {"441", "330,360,440", 2},
		"a full 4S pack at 4.40":         {"1680", "330,360,440", 4},
		"a full 4S pack at 4.30":         {"1680", "330,360,430", 4},
		"a 6S pack":                      {"2520", "330,360,440", 6},
		"eight cells at the most":        {"3520", "330,360,440", 8},
		"a very low voltage is one cell": {"250", "330,360,440", 1},
	} {
		if got, ok := cellCount(info(c.ref, c.limits)); !ok || got != c.want {
			t.Errorf("%s: %d, %v, want %d", name, got, ok, c.want)
		}
	}
	// More than eight cells could hold, and a header that does not say.
	for _, l := range []traces.Log{info("3521", "330,360,440"), {Info: map[string]string{}}, {Info: map[string]string{"vbat_ref": "421"}},
		info("x", "330,360,440"), info("421", "330,360,0"), info("421", "330,360"), info("0", "330,360,440")} {
		if got, ok := cellCount(l); ok {
			t.Errorf("%v gave %d", l.Info, got)
		}
	}
}

// A log whose header does not give the cell count leaves the field out and lists
// it, whatever Anam holds: a count is not carried.
func TestACellCountThatTheHeaderDoesNotGiveIsLeftOutAndListed(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*traces.Log){
		"no voltages in the cache": func(l *traces.Log) { delete(l.Info, "vbat_ref") },
		"more than eight cells":    func(l *traces.Log) { l.Info["vbat_ref"] = "4000" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			box := syntheticBox()
			edit(&box.Logs[0])
			r.tr[boxPath] = box
			r.record.entries = append(r.record.entries, anam.Entry{Type: TypeBlackbox, Source: Source, Status: "admitted", ContentHash: "sha256:y",
				Payload: json.RawMessage(`{"id":"bblog:48f9da638566/1","battery":{"cells":1}}`)})
			p := r.mustPropose()
			if bat := find(t, p, TypeBlackbox)[0]["battery"].(map[string]any); bat["cells"] != nil {
				t.Fatalf("%v", bat)
			}
			listed := false
			for _, a := range p.Report.Assumptions {
				listed = listed || strings.Contains(a, "battery.cells is left out of 1 blackbox facts")
			}
			if !listed {
				t.Fatalf("%v", p.Report.Assumptions)
			}
			for _, c := range p.Report.Carried {
				if c.Field == "battery/cells" {
					t.Fatal("a cell count was carried")
				}
			}
		})
	}
}

// A decoder that git says is not from a checkout, with no label named, leaves
// decoder.version out and says so, when Anam holds none for what the run proposes.
func TestADecoderWithNoLabelLeavesTheVersionOutAndSaysSo(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Traces = unlabelled{r.tr}
	p := r.mustPropose()
	dec := find(t, p, TypeBlackbox)[0]["decoder"].(map[string]any)
	if _, has := dec["version"]; has || dec["tool"] != "blackbox_decode" {
		t.Fatalf("%v", dec)
	}
	if len(p.Report.Assumptions) != 2 || !strings.Contains(p.Report.Assumptions[1], "decoder.version") || !strings.Contains(p.Report.Assumptions[1], "blackbox_decode_label") {
		t.Fatalf("%v", p.Report.Assumptions)
	}
}

// With no label, a run that would take decoder.version from a fact Anam holds it
// for stops, writes nothing, and asks for blackbox_decode_label (exit 2): the field
// is not removed for want of a name (third round, S1).
func TestNoLabelAndAHeldVersionStopsAndAsksForTheLabel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Traces = unlabelled{r.tr}
	r.record.entries = append(r.record.entries, anam.Entry{Type: TypeBlackbox, Source: Source, Status: "admitted", ContentHash: "sha256:y", Payload: json.RawMessage(
		`{"id":"bblog:48f9da638566/1","decoder":{"tool":"blackbox_decode","version":"blackbox-tools 49e18ca"}}`)})
	p, err := r.propose()
	if !errors.Is(err, ErrUsage) || len(p.Bytes) != 0 || p.Report.OK || !strings.Contains(err.Error(), "blackbox_decode_label") || !strings.Contains(err.Error(), "bblog:48f9da638566/1") {
		t.Fatalf("%v", err)
	}
}

// A git that could not be asked is the machine's: nothing is written, the stop is
// a dependency that is not answering (exit 3), and the version is not left out
// of every fact in silence (third round, S1).
func TestAGitThatCouldNotBeAskedStopsTheRunAndWritesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.in.Traces = gitDown{r.tr}
	p, err := r.propose()
	if !errors.Is(err, ErrNotAnswering) || !errors.Is(err, blackbox.ErrGitUnavailable) || len(p.Bytes) != 0 || p.Report.OK || p.Report.Error == "" {
		t.Fatalf("%v", err)
	}
	for _, a := range p.Report.Assumptions {
		if strings.Contains(a, "decoder.version") {
			t.Fatal("the version was left out in silence")
		}
	}
}

// The label is the same whatever build made the decoder, so the lines are the
// same bytes (the build stamp is only in the cache key; see the extract tests for
// two builds with one label).
func TestTheSameLabelGivesTheSameBlackboxLines(t *testing.T) {
	t.Parallel()
	a, b := newRig(t).mustPropose(), newRig(t).mustPropose()
	if string(a.Bytes) != string(b.Bytes) || strings.Contains(string(a.Bytes), "built ") {
		t.Fatal("the lines differ")
	}
}

// Two sessions on one date can hold the same radio log, which says nothing of
// whose placement a blackbox log's is. The second session, with only the shared
// radio log, retires nothing of the first (second round, item 2).
func TestTwoSessionsThatShareARadioLogDoNotRetireEachOthersPlacements(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.record.holds(r.mustPropose())
	r.in.Session = "2026-12-12-other-field"
	r.report.Session = r.in.Session
	r.report.Results = r.report.Results[:1] // the radio log, and no blackbox log or clip
	p := r.mustPropose()
	for _, f := range factsOf(p, TypePlacement) {
		t.Errorf("a placement was sent: %+v", f)
	}
	if h := heldFor(p, ReasonNotJudged); len(h) != 0 {
		t.Errorf("%+v", h)
	}
	if len(p.Report.StaleSynced) != 0 {
		t.Errorf("%+v", p.Report.StaleSynced)
	}
}

func withoutHeld(data []byte) string {
	lines := strings.Split(string(data), "\n")
	return strings.Join(slices.DeleteFunc(lines, func(s string) bool {
		return strings.HasPrefix(s, "// held:")
	}), "\n")
}

func TestEveryAnalysisLineNamesItsHeldHashAndReadWatermark(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, submitted := range []bool{false, true} {
		p := r.mustPropose()
		if !strings.Contains(string(p.Bytes), "// watermark: 453\n") || strings.Count(string(p.Bytes), "// held: ") != len(p.Report.Facts) {
			t.Fatalf("submitted %t, incomplete header\n%s", submitted, p.Bytes)
		}
		for _, f := range p.Report.Facts {
			h := f.Held
			if !submitted {
				h = "-"
			}
			if h == "" || !strings.Contains(string(p.Bytes), fmt.Sprintf("// held: %s %s %s\n", f.Type, f.ID, h)) {
				t.Errorf("missing held header for %+v", f)
			}
		}
		r.record.holds(p)
	}
}
