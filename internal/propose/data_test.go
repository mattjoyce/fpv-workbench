package propose

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
	"github.com/mattjoyce/fpv-workbench/internal/writer"
)

const parity = "2026-12-12-peace-park"

// machineConfig loads the machine config and skips unless the session is in its
// data root and the tools answer. These tests read the data root, the cache and
// Anam's own, and write only to a folder of their own: no test writes under the
// data root, and none posts anything.
func machineConfig(t *testing.T) config.Config {
	t.Helper()
	path := os.Getenv("FPV_WORKBENCH_CONFIG")
	if path == "" {
		path = "../../config.yaml"
	}
	cfg, err := config.Load(path, nil)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no machine config")
	}
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	go func() { _, err := os.Stat(filepath.Join(cfg.DataRoot, "flights", parity)); ready <- err }()
	select {
	case err := <-ready:
		if err != nil {
			t.Skipf("session unavailable: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Skip("data root not answering")
	}
	for _, tool := range []string{cfg.FFprobe, cfg.FFmpeg} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s: %v", tool, err)
		}
	}
	return cfg
}

// legacy reads the facts anam_measure.py wrote for 12-12, as the oracle.
func legacy(t *testing.T) []anam.Entry {
	t.Helper()
	f, err := os.Open("testdata/analysis-2026-12-12.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []anam.Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "//") {
			continue
		}
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(s), &env); err != nil {
			t.Fatal(err)
		}
		h, err := wire.Hash(env.Payload)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, anam.Entry{Type: env.Type, Source: Source, Status: "admitted", ContentHash: h, Payload: env.Payload})
	}
	if len(out) != 47 {
		t.Fatalf("%d legacy facts, want 47", len(out))
	}
	return out
}

// aligned is the align report of 12-12, made once for all the tests of the
// binary: it reads the cache and fits every clip, which takes most of a minute,
// and it is the same each time. The traces reader stays open for the run.
var aligned struct {
	once   sync.Once
	cfg    config.Config
	folder session.Folder
	tr     *extract.Traces
	report align.Report
	err    error
}

func alignedSession(t *testing.T, cfg config.Config) (session.Folder, *extract.Traces, align.Report) {
	t.Helper()
	aligned.once.Do(func() {
		aligned.cfg = cfg
		aligned.folder, _, aligned.err = extract.ReadFolder(cfg.DataRoot, parity, 30*time.Second)
		if aligned.err != nil {
			return
		}
		if aligned.tr, aligned.err = extract.OpenTraces(cfg); aligned.err != nil {
			return
		}
		aligned.report = align.RunReader(context.Background(), cfg, parity, aligned.tr, align.Options{Version: "test"})
	})
	if aligned.err != nil {
		t.Fatal(aligned.err)
	}
	for _, res := range aligned.report.Results {
		if res.Status == align.StatusSkipped {
			t.Skipf("%s is not extracted in this machine's cache: run `workbench extract %s` first", res.File, parity)
		}
	}
	return aligned.folder, aligned.tr, aligned.report
}

// proposeLive proposes the real session, against a record that holds the
// legacy facts, and returns what it would send. The probe reads each clip's
// container again on every call.
func proposeLive(t *testing.T, cfg config.Config, meta *session.Metadata) *Proposal {
	t.Helper()
	folder, tr, report := alignedSession(t, cfg)
	rec := newRecord(t)
	rec.entries = legacy(t)
	p, err := Propose(t.Context(), Input{Session: parity, Version: "test", Folder: folder, Align: report, Traces: tr, Record: rec, Meta: meta,
		Probe: FileProber{DataRoot: cfg.DataRoot, FFprobe: cfg.FFprobe, Timeout: 5 * time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// diff is one field of one type that differs from what anam_measure.py wrote.
type diff struct{ typ, path, kind string }

// differences counts the differing fields of a proposal against the legacy
// facts, by type, path and kind, and lists how far each fact's time moved.
func differences(p *Proposal) (got map[diff]int, blackboxMoved, recordingMoved []int64) {
	got = map[diff]int{}
	for _, f := range p.Report.Facts {
		for _, ch := range f.Changes {
			got[diff{f.Type, ch.Path, ch.Kind}]++
			if ch.Path == "/at" && ch.DeltaMs != nil {
				if f.Type == TypeBlackbox {
					blackboxMoved = append(blackboxMoved, *ch.DeltaMs)
				} else {
					recordingMoved = append(recordingMoved, *ch.DeltaMs)
				}
			}
		}
	}
	sort.Slice(blackboxMoved, func(i, j int) bool { return blackboxMoved[i] < blackboxMoved[j] })
	sort.Slice(recordingMoved, func(i, j int) bool { return recordingMoved[i] < recordingMoved[j] })
	return got, blackboxMoved, recordingMoved
}

// measuredDifferences are the fields that differ whatever the session file says:
// they come from the workbench measuring and not from judgement. No field is
// removed: what the workbench cannot measure is carried from the fact Anam holds.
func measuredDifferences() map[diff]int {
	return map[diff]int{
		// The blackbox facts: the time is spelled to the millisecond and six start
		// a little later; the window and the note are new. The decoder's label is
		// the source revision the Python producer named too, and the cell count is
		// counted from the log's header: both are the ones Anam holds.
		{TypeBlackbox, "/timing/earliest", "added"}: 20, {TypeBlackbox, "/timing/latest", "added"}: 20, {TypeBlackbox, "/timing/note", "text"}: 20,
		// The recordings: placed by the picture and not by the OSD timer read by eye.
		{TypeRecording, "/timing/earliest", "added"}: 5, {TypeRecording, "/timing/latest", "added"}: 5, {TypeRecording, "/timing/note", "text"}: 5,
	}
}

// checkDifferences fails on any field that differs and is not listed, and on any
// listed one that does not differ. Every time is spelled to the millisecond, so
// every blackbox and recording time differs as text, and whether it is another
// instant is the kind.
func checkDifferences(t *testing.T, got, want map[diff]int) {
	t.Helper()
	atFacts := map[string]int{}
	for k, n := range got {
		if k.path == "/at" {
			atFacts[k.typ] += n
			if k.kind != "time" && k.kind != "spelling" {
				t.Errorf("%+v", k)
			}
			continue
		}
		if want[k] != n {
			t.Errorf("%+v on %d facts, expected %d", k, n, want[k])
		}
	}
	if atFacts[TypeBlackbox] != 20 || atFacts[TypeRecording] != 5 || atFacts[TypeRadio] != 0 {
		t.Errorf("the time differs on %v", atFacts)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%+v on %d facts, expected %d", k, got[k], n)
		}
	}
}

// checkMoves says how far the starts moved. The blackbox starts agree with the
// matcher's to its own 10 ms cut and no more, and the clips start 0.1 to 0.3 s
// earlier than the by-eye OSD reading.
func checkMoves(t *testing.T, boxes, clips []int64) {
	t.Helper()
	t.Logf("blackbox start moved by %v ms (the legacy matcher cut to 10 ms); recordings moved by %v ms", boxes, clips)
	for _, d := range boxes {
		if d < -20 || d > 20 {
			t.Errorf("a blackbox start moved by %d ms", d)
		}
	}
	if len(boxes) != 6 {
		t.Errorf("%d blackbox starts moved, the review counted 6 pack-power-on logs", len(boxes))
	}
	if len(clips) != 5 {
		t.Errorf("%d recordings moved", len(clips))
	}
	for _, d := range clips {
		if d > -100 || d < -300 {
			t.Errorf("a recording moved by %d ms, where 3.2 found 128 to 273 ms earlier", d)
		}
	}
}

// The facts of 12-12, proposed by the workbench from the session file that is in
// the data root, compared with what anam_measure.py wrote, field by field. Every
// difference must be one of the listed kinds, and the listing is the test: a field
// that differs and is not here fails.
//
// With the session file's judgement the 22 radio logs are 22 no-ops, and no note
// is removed from any fact.
func TestParityWithTheLegacyFactsOf1212ListsEveryDifferentField(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	p := proposeLive(t, cfg, nil)
	if len(p.Report.Assumptions) != 0 {
		t.Errorf("the session file gives the offset, and the report assumed: %v", p.Report.Assumptions)
	}
	c := p.Report.Summary
	if c[TypeRadio] != (Counts{Unchanged: 22}) || c[TypeBlackbox] != (Counts{Supersede: 20}) ||
		c[TypeRecording] != (Counts{Supersede: 5}) || c[TypePlacement] != (Counts{New: 20}) {
		t.Fatalf("%+v", c)
	}
	got, boxes, clips := differences(p)
	checkDifferences(t, got, measuredDifferences())
	checkMoves(t, boxes, clips)
	for k := range got {
		if k.kind == "removed" {
			t.Errorf("a field was removed: %+v", k)
		}
	}
	// The goggles and the device's timestamp are not measured, and are carried.
	carried := map[string]int{}
	for _, c := range p.Report.Carried {
		carried[c.Type+" "+c.Field] = len(c.Facts)
	}
	if want := map[string]int{TypeRecording + " device": 5, TypeRecording + " device_timestamp": 5}; !reflect.DeepEqual(carried, want) {
		t.Errorf("carried %v, want %v", carried, want)
	}
}

// With an explicit empty session file, as a session that has none, the radio
// logs are unchanged but for the two notes, and every recording loses its note
// too. This case names its Meta, so it does not depend on whether the data root
// holds a session.yaml.
func TestParityWithNoSessionFileLosesOnlyTheNotes(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	p := proposeLive(t, cfg, &session.Metadata{})
	if len(p.Report.Assumptions) != 1 || !strings.Contains(p.Report.Assumptions[0], "no session.yaml") {
		t.Errorf("the report did not say that it assumed the offset: %v", p.Report.Assumptions)
	}
	c := p.Report.Summary
	if c[TypeRadio] != (Counts{Supersede: 2, Unchanged: 20}) || c[TypeBlackbox] != (Counts{Supersede: 20}) ||
		c[TypeRecording] != (Counts{Supersede: 5}) || c[TypePlacement] != (Counts{New: 20}) {
		t.Fatalf("%+v", c)
	}
	got, boxes, clips := differences(p)
	want := measuredDifferences()
	want[diff{TypeRadio, "/note", "removed"}] = 2
	want[diff{TypeRecording, "/note", "removed"}] = 5
	checkDifferences(t, got, want)
	checkMoves(t, boxes, clips)
}

// With the judgement the session file would hold, the 22 radio logs are 22 no-ops,
// which is the proof that the number spelling and the rounding are Python's, and
// the recordings differ only in what is measured.
func TestWithTheJudgementTheRadioLogsAreAllNoOps(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	meta := &session.Metadata{Version: 1, RadioUTCOffset: "+11:00", Judgement: map[string]session.Judgement{}}
	for _, e := range legacy(t) {
		var p struct {
			ID, Note string
		}
		_ = json.Unmarshal(e.Payload, &p)
		if p.Note != "" {
			meta.Judgement[p.ID] = session.Judgement{Note: p.Note}
		}
	}
	if len(meta.Judgement) != 7 {
		t.Fatalf("%d notes on the legacy facts, the review counted 7", len(meta.Judgement))
	}
	p := proposeLive(t, cfg, meta)
	if c := p.Report.Summary[TypeRadio]; c != (Counts{Unchanged: 22}) {
		for _, f := range p.Report.Facts {
			if f.Type == TypeRadio && f.Outcome != OutcomeUnchanged {
				t.Logf("%s %+v", f.ID, f.Changes)
			}
		}
		t.Fatalf("radio logs: %+v", c)
	}
	for _, f := range p.Report.Facts {
		if f.Type != TypeRecording {
			continue
		}
		for _, ch := range f.Changes {
			if ch.Path == "/note" {
				t.Errorf("a recording's note differs: %+v", ch)
			}
		}
	}
}

// The ceilings of the bars sit well above what 12-12 shows, and nothing of 12-12
// is held back but the clip with no flight.
func TestTheBarsAreReadAgainOn1212(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	p := proposeLive(t, cfg, nil)
	if len(p.Report.Held) != 1 || p.Report.Held[0].Reason != "no-pack-connected" {
		t.Fatalf("%+v", p.Report.Held)
	}
	_, _, report := alignedSession(t, cfg)
	worst := map[string]struct{ corr, resid, unc float64 }{}
	for _, res := range report.Results {
		for _, pl := range res.Placements {
			w := worst[pl.Method]
			resid := pl.ResidualUs
			if pl.Method != align.MethodThrottle {
				resid = pl.SticksResidualUs
			}
			if resid != nil {
				w.resid = math.Max(w.resid, *resid)
			}
			if pl.UncertaintyMs != nil {
				w.unc = math.Max(w.unc, float64(*pl.UncertaintyMs))
			}
			worst[pl.Method] = w
		}
		for _, cp := range res.ClipPlacements {
			w := worst[cp.Method]
			w.resid = math.Max(w.resid, cp.ResidualPx)
			if cp.ChainUncertaintyMs != nil {
				w.unc = math.Max(w.unc, float64(*cp.ChainUncertaintyMs))
			}
			worst[cp.Method] = w
		}
	}
	for method, w := range worst {
		bar := Bars[method]
		t.Logf("%-16s worst residual %7.3f of %6.1f, worst uncertainty %5.0f of %3d ms", method, w.resid, bar.MaxResidual, w.unc, bar.MaxUncertaintyMs)
		if bar.MaxResidual > 0 && bar.MaxResidual < 1.2*w.resid {
			t.Errorf("%s: the residual ceiling %.1f is under 1.2 times the worst 12-12 value %.3f", method, bar.MaxResidual, w.resid)
		}
		if bar.MaxUncertaintyMs > 0 && float64(bar.MaxUncertaintyMs) < 1.2*w.unc {
			t.Errorf("%s: the uncertainty ceiling %d is under 1.2 times the worst 12-12 value %.0f", method, bar.MaxUncertaintyMs, w.unc)
		}
	}
}

// Two runs give byte-identical files, here from a second run of the whole
// pipeline, which reads the cache, the data root and ffprobe again.
func TestTwoRunsOf1212GiveTheSameBytes(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	a, b := proposeLive(t, cfg, nil), proposeLive(t, cfg, nil)
	if len(a.Bytes) == 0 || string(a.Bytes) != string(b.Bytes) {
		t.Fatal("the two runs differ")
	}
	// 22 radio, 20 blackbox, 20 placements and 5 recordings make 67 lines under the
	// live version 1, with the 11 clip placements reported and none proposed. Under
	// version 2 the 11 are proposed and the file has 78. No other version is known.
	proposed := 0
	for _, c := range a.Report.ClipPlacements {
		if strings.HasPrefix(c.Status, "proposed") {
			proposed++
		}
	}
	wantLines, wantProposed := 67, 0
	switch v := a.Report.Definitions[TypePlacement]; v {
	case 1:
	case ClipPlacementVersion:
		wantLines, wantProposed = 78, 11
	default:
		t.Fatalf("the live analysis.placement is version %d, which these counts do not cover", v)
	}
	const wantQuality = 5 // VID00002 through VID00006 have recording facts.
	if n := len(find(t, a, TypeVideoQuality)); n != wantQuality {
		t.Fatalf("%d video quality summaries, want %d", n, wantQuality)
	}
	wantLines += wantQuality
	if n := len(lines(a)); n != wantLines || proposed != wantProposed || len(a.Report.ClipPlacements) != 11 {
		t.Fatalf("%d lines (want %d), %d clip placements proposed (want %d) of %d", n, wantLines, proposed, wantProposed, len(a.Report.ClipPlacements))
	}
	// Every blackbox log of 12-12 is placed by its own radio log's throttle or
	// by its pack, and none by its first row.
	for _, m := range find(t, a, TypePlacement) {
		if m["method"] == align.MethodFirstRow {
			t.Fatal("a first-row placement was proposed")
		}
	}
}

// liveRecordForTest is the live Anam the machine config names, as the command
// opens it. It skips without a token or a daemon.
func liveRecordForTest(t *testing.T, cfg config.Config) Record {
	t.Helper()
	if info, err := os.Stat(cfg.TokenFile); err != nil || !info.Mode().IsRegular() {
		t.Skip("no token file on this machine")
	}
	c, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.Health(t.Context()); err != nil {
		t.Skip("anam is not reachable: ", err)
	}
	rec, err := openRecord(t.Context(), c)
	if err != nil {
		t.Skip("anam is not answering as the fpv record: ", err)
	}
	return rec
}

// Anam's content hash of every live fact of the four types is the SHA-256 of the
// canonical form this package builds (review 3.3 Q1, B2). Of the 47 facts
// anam_measure.py wrote for 12-12, the 22 radio logs are still on Anam as the
// file holds them, and the 20 blackbox logs and 5 recordings were superseded by
// the workbench's submission at W 498 (card 3.4), so none is missing.
func TestLiveHashRuleAndTheLegacyFactsAreOnAnamAsSubmitted(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	rec := liveRecordForTest(t, cfg)
	got, err := rec.Facets(t.Context(), Types...)
	if err != nil {
		t.Fatal(err)
	}
	live := map[string]string{}
	for _, e := range got.Entries {
		h, err := wire.Hash(e.Payload)
		if err != nil || h != e.ContentHash {
			t.Fatalf("a live %s fact hashes to %s, Anam holds %s: %v", e.Type, h, e.ContentHash, err)
		}
		if e.Source != Source {
			t.Errorf("a live %s fact has source %s, not %s", e.Type, e.Source, Source)
		}
		var p struct{ ID string }
		_ = json.Unmarshal(e.Payload, &p)
		live[e.Type+"\x00"+p.ID] = e.ContentHash
	}
	t.Logf("%d live facts at W %d hash as Anam says", len(got.Entries), got.W)
	missing := 0
	differ := map[string]int{}
	for _, e := range legacy(t) {
		var p struct{ ID string }
		_ = json.Unmarshal(e.Payload, &p)
		switch h, ok := live[e.Type+"\x00"+p.ID]; {
		case !ok:
			missing++
		case h != e.ContentHash:
			differ[e.Type]++
		}
	}
	want := map[string]int{TypeBlackbox: 20, TypeRecording: 5}
	if missing > 0 || !maps.Equal(differ, want) {
		t.Errorf("of the 47 legacy facts %d are not live and %v are live with other bytes, want none missing and %v superseded by the submission at W 498", missing, differ, want)
	}
}

// A whole run against the live Anam, writing to a folder of its own. It is
// deterministic, it posts nothing, and what it calls unchanged is what Anam holds.
func TestLiveProposalWritesToAScratchFolderAndIsAFixedPoint(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	rec := liveRecordForTest(t, cfg)
	def, err := rec.Definition(t.Context(), TypeVideoQuality)
	if err != nil {
		t.Fatal(err)
	}
	if def.Version != 1 {
		t.Fatalf("live video-quality is version %d, want v1", def.Version)
	}
	out := t.TempDir()
	first, err := Run(t.Context(), cfg, parity, Options{Version: "test", Out: out})
	if err != nil {
		t.Fatalf("%v\n%+v", err, first.Report)
	}
	if first.Report.Files[0].Outcome != "written" || first.Report.Anam == nil {
		t.Fatalf("%+v", first.Report.Files)
	}
	// Writing the same proposal again leaves the file alone. A whole second run,
	// reading everything again, gives the same bytes: TestTwoRunsOf1212 and the
	// command's own rerun, which the card records.
	w, err := writer.New(out, 0)
	if err != nil {
		t.Fatal(err)
	}
	again := *first
	again.Report.Files = append([]FileReport(nil), first.Report.Files...)
	if err := again.Commit(w); err != nil || again.Report.Files[0].Outcome != "unchanged" {
		t.Fatalf("%v %+v", err, again.Report.Files)
	}
	if _, err := os.Stat(filepath.Join(out, "2026-12-12")); err != nil {
		t.Fatal(err)
	}
	var total Counts
	for _, typ := range []string{TypeRadio, TypeBlackbox, TypeRecording, TypePlacement} { // the original analysis types
		c := first.Report.Summary[typ]
		total.New += c.New
		total.Supersede += c.Supersede
		total.Unchanged += c.Unchanged
		t.Logf("%-28s new %2d supersede %2d unchanged %2d", typ, c.New, c.Supersede, c.Unchanged)
	}
	q := first.Report.Summary[TypeVideoQuality]
	if q.Supersede != 0 || q.New+q.Unchanged != 5 || len(find(t, first, TypeVideoQuality)) != 5 {
		t.Fatalf("quality summaries must be new or unchanged, got %+v", q)
	}
	if n := total.New + total.Supersede + total.Unchanged; n != 78 {
		t.Fatalf("%d facts, want 78", n)
	}
	// Since the submission at W 509 (card 3.4) Anam holds this proposal, so a
	// change here is a change in what the workbench measures.
	if total.New+total.Supersede != 0 {
		t.Errorf("%d new and %d superseding against Anam, want all 78 unchanged since W 509", total.New, total.Supersede)
	}
}
