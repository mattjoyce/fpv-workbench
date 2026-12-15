package propose

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// The records tests run on a session of their own: one blackbox file of two
// logs (a flight that took a knock and ended in a crash, and a turtle), a radio
// log that never armed, one clip placed on the first log, and one pack holding
// both logs. The detector reads the traces below, as it would read the cache.
const (
	blockedPath = "flights/" + sessionName + "/evidence/RadioLogs/Air75II-2026-12-12-055000.csv"
	blockedSHA  = "3a8d2b0baa31e5c1c4aa77f0f1d9c6a3d2b0baa31e5c1c4aa77f0f1d9c6a3d2b"
)

// recStart is the first frame of log 1 on the radio clock.
var recStart = radioStartMs + 1000

// recSpike is a jolt in a synthetic log: g on the x axis for rows rows from the
// row nearest at, at 100 rows a second.
type recSpike struct {
	at   float64
	g    float64
	rows int
}

// recLog makes a blackbox log of durS seconds, lying at startZ in the first
// second and endZ in the last.
func recLog(index int, durS, startZ, endZ float64, spikes ...recSpike) traces.Log {
	n := int(durS*100) + 1
	tm, x, y, z, thr, vbat, mode := make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n)
	for i := range n {
		t := float64(i) / 100
		tm[i] = 5_000_000 + int64(i)*10_000
		zz := 1.0
		switch {
		case t < 1:
			zz = startZ
		case t > durS-1:
			zz = endZ
		}
		z[i], thr[i], vbat[i], mode[i] = int64(math.Round(zz*2048)), 1300, 3700, 1
	}
	for _, s := range spikes {
		c := int(math.Round(s.at * 100))
		for k := range s.rows {
			if i := c + k; i < n {
				x[i] = int64(math.Round(s.g * 2048))
			}
		}
	}
	return traces.Log{Index: index, Rows: n, DurationUs: int64(durS * 1e6), Info: map[string]string{"clean_end": "true"}, Columns: []traces.Column{
		{Name: "time_us", Type: traces.I64, Data: tm}, {Name: "acc_x", Type: traces.I32, Data: x}, {Name: "acc_y", Type: traces.I32, Data: y},
		{Name: "acc_z", Type: traces.I32, Data: z}, {Name: "rc_throttle", Type: traces.I32, Data: thr},
		{Name: "vbat", Type: traces.I32, Decimals: 3, Data: vbat},
		{Name: "flight_mode", Type: traces.I32, Strings: []string{"disarmed", "acro", "angle", "horizon"}, Data: mode},
	}}
}

// recRadio is a radio log of modes a second apart from startMs.
func recRadio(startMs int64, modes ...string) traces.Log {
	var strs []string
	idx := map[string]int64{}
	tm, data := make([]int64, len(modes)), make([]int64, len(modes))
	for i, m := range modes {
		if _, ok := idx[m]; !ok {
			idx[m] = int64(len(strs))
			strs = append(strs, m)
		}
		data[i], tm[i] = idx[m], startMs+int64(i)*1000
	}
	return traces.Log{Index: 1, Rows: len(modes), Columns: []traces.Column{{Name: "time_ms", Type: traces.I64, Data: tm}, {Name: "fm", Type: traces.I32, Strings: strs, Data: data}}}
}

// recRig is the session, the way a proposal reads it.
type recRig struct {
	t      *testing.T
	in     Input
	record *fakeRecord
	rep    Report
	// shift moves both logs' placements, in ms, for a test of a better alignment.
	log1, log2 align.Placement
}

func newRecRig(t *testing.T) *recRig {
	t.Helper()
	root := t.TempDir()
	for _, p := range []string{radioPath, blockedPath, boxPath, clipPath} {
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
	series := video.Series{Info: video.Info{Width: 1920, Height: 1080, FPSNum: 60, FPSDen: 1}, Width: 160, Height: 90, Frames: 6000, Time: []int64{0}}
	series.DX, series.DY, series.Roll, series.Quality, series.Contrast = []float64{0}, []float64{0}, []float64{0}, []float64{0}, []float64{0}
	tr := fakeTraces{
		boxPath: {Kind: traces.KindBlackbox, Logs: []traces.Log{
			recLog(1, 60, 1, -1, recSpike{at: 20, g: 6, rows: 3}, recSpike{at: 57, g: 12, rows: 2}),
			recLog(2, 10, -1, 1, recSpike{at: 3, g: 5, rows: 2}),
		}},
		clipPath:    series.File(),
		radioPath:   {Kind: traces.KindRadio, Logs: []traces.Log{recRadio(radioStartMs, "AIR*", "ANGL", "ANGL")}},
		blockedPath: {Kind: traces.KindRadio, Logs: []traces.Log{recRadio(recStart+30_000, "AIR!", "AIR!", "AIR!")}},
	}
	r := &recRig{t: t, record: newRecord(t)}
	for _, typ := range RecordTypes {
		raw, err := os.ReadFile(filepath.Join("testdata", "definitions", typ+".json"))
		if err != nil {
			t.Fatal(err)
		}
		r.record.defs[typ] = string(raw)
	}
	place := func(log int, start int64) align.Placement {
		return align.Placement{Schema: align.PlacementSchema, Kind: "blackbox", File: boxPath, SHA256: boxSHA, Log: log, RadioFile: radioPath, StartMs: start,
			OffsetMs: start - radioStartMs, UncertaintyMs: i64(10), Method: align.MethodThrottle, Correlation: f64(0.99866), ResidualUs: f64(20.04), Confidence: align.High}
	}
	r.log1, r.log2 = place(1, recStart), place(2, recStart+65_000)
	r.in = Input{Session: sessionName, Version: "test", Folder: folder, Traces: tr, Record: r.record}
	r.rep = Report{Zone: "Australia/Sydney", Definitions: map[string]int{}, Summary: map[string]Counts{}, Facts: []FactReport{
		{Type: TypeBlackbox, ID: "bblog:" + boxSHA[:12] + "/1"}, {Type: TypeBlackbox, ID: "bblog:" + boxSHA[:12] + "/2"},
		{Type: TypeRadio, ID: "txlog:" + radioSHA[:12]}, {Type: TypeRadio, ID: "txlog:" + blockedSHA[:12]},
		{Type: TypeRecording, ID: "rec:" + clipSHA[:12]},
	}}
	return r
}

// align is what align says of the session.
func (r *recRig) align() align.Report {
	clip := align.ClipPlacement{File: clipPath, SHA256: clipSHA, ReferenceFile: boxPath, ReferenceSHA256: boxSHA, ReferenceLog: 1, OffsetMs: -5000,
		UncertaintyMs: 25, ClipRate: align.RateTrue, ChainUncertaintyMs: i64(35)}
	pack := align.Pack{Number: 1, Proposed: true, PowerOnMs: radioStartMs, PowerOnFrom: align.MethodThrottle, Arms: []align.ArmRef{{File: boxPath, Log: 1}, {File: boxPath, Log: 2}}}
	return align.Report{Schema: align.ReportSchema, Session: sessionName, OK: true, RadioUTCOffset: "+11:00",
		Packs: align.Packs{Status: "unnamed", Measured: 1, List: []align.Pack{pack}},
		Results: []align.Result{
			{Job: align.RadioJob, File: radioPath, SHA256: radioSHA, Status: align.StatusOK},
			{Job: align.RadioJob, File: blockedPath, SHA256: blockedSHA, Status: align.StatusOK},
			{Job: align.BlackboxJob, File: boxPath, SHA256: boxSHA, Status: align.StatusOK, Placements: []align.Placement{r.log1, r.log2}},
			{Job: align.VideoJob, File: clipPath, SHA256: clipSHA, Status: align.StatusOK, ClipPlacements: []align.ClipPlacement{clip},
				Clip: &align.ClipSummary{Outcome: "placed", StartMs: recStart - 5000, Rate: align.RateTrue}},
		}}
}

// records builds the records proposal.
func (r *recRig) records() (*recBuild, *Report, error) {
	r.t.Helper()
	r.in.Align = r.align()
	rep := r.rep
	rep.Definitions, rep.Summary, rep.Facts = map[string]int{}, map[string]Counts{}, slices.Clone(r.rep.Facts)
	b, err := buildRecords(context.Background(), r.in, &rep)
	return b, &rep, err
}

func (r *recRig) must() (*recBuild, *Report) {
	r.t.Helper()
	b, rep, err := r.records()
	if err != nil {
		r.t.Fatal(err)
	}
	return b, rep
}

// payloads reads the lines of a built file by id.
func payloads(t *testing.T, b *recBuild) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, l := range b.lines {
		var m map[string]any
		if err := json.Unmarshal(l.payload, &m); err != nil {
			t.Fatal(err)
		}
		out[l.id] = m
	}
	return out
}

// holdsRecords tells the record it holds the lines of a built file, as a
// submission would leave it.
func (r *recRig) holdsRecords(b *recBuild) {
	for _, l := range b.lines {
		r.record.entries = slices.DeleteFunc(r.record.entries, func(e anam.Entry) bool {
			var id struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(e.Payload, &id)
			return e.Type == l.typ && id.ID == l.id
		})
		r.record.entries = append(r.record.entries, anam.Entry{Type: l.typ, Source: SourceRecords, Status: "admitted", ContentHash: l.hash, Payload: l.payload})
	}
}

// holdsRaw tells the record it holds one payload, with the hash it has for it.
func (r *recRig) holdsRaw(typ string, payload string) {
	r.t.Helper()
	raw, err := wire.Canonical([]byte(payload))
	if err != nil {
		r.t.Fatal(err)
	}
	h, err := wire.Hash(raw)
	if err != nil {
		r.t.Fatal(err)
	}
	r.record.entries = append(r.record.entries, anam.Entry{Type: typ, Source: SourceRecords, Status: "admitted", ContentHash: h, Payload: raw})
}

func factOf(rep *Report, id string) FactReport {
	for _, f := range rep.Facts {
		if f.ID == id {
			return f
		}
	}
	return FactReport{}
}

func eventsByKind(t *testing.T, b *recBuild, kind string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range b.lines {
		if l.typ != TypeEvent {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(l.payload, &m); err != nil {
			t.Fatal(err)
		}
		if m["kind"] == kind {
			out = append(out, m)
		}
	}
	return out
}
