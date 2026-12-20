package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// cache stands in for the cache: the traces of each evidence file, or the error
// reading it gives.
type cache struct {
	files map[string]traces.File
	errs  map[string]error
	reads map[string]int
	// after is called once a file has been read, so a test can act between files.
	after func(path string)
}

func (c *cache) Read(_ context.Context, ev session.Evidence) (traces.File, error) {
	c.reads[ev.Path]++
	if err := c.errs[ev.Path]; err != nil {
		return traces.File{}, err
	}
	f, ok := c.files[ev.Path]
	if !ok {
		return traces.File{}, extract.ErrNotExtracted
	}
	if c.after != nil {
		c.after(ev.Path)
	}
	return f, nil
}

func (c *cache) Digest(_ context.Context, ev session.Evidence) (string, error) { return ev.SHA256, nil }

const (
	boxFile   = "flights/s/evidence/blackbox/btfl_001.bbl"
	allFile   = "flights/s/evidence/blackbox/btfl_all.bbl"
	brokeFile = "flights/s/evidence/blackbox/btfl_002.bbl"
	radioOne  = "flights/s/evidence/RadioLogs/blocked.csv"
	radioTwo  = "flights/s/evidence/RadioLogs/flown.csv"
	vidFile   = "flights/s/evidence/video/VID00001.mov"
	startMs   = int64(1_800_000_000_000)
)

func sha(file string) string { return fmt.Sprintf("%064x", len(file)*7919) }

// aSession is align's report for one blackbox file of three logs (placed, placed
// and not), a file of repeats, a file that failed, two radio logs and one clip,
// and the cache it was read from.
func aSession(t *testing.T) (align.Report, *cache, map[string]session.Evidence) {
	t.Helper()
	crash := synthLog(30, 1, -1, spike{at: 27, g: 12, rows: 2})
	turtle := synthLog(10, -1, 1, spike{at: 3, g: 5, rows: 2})
	turtle.Index = 2
	knock := synthLog(30, 1, 1, spike{at: 10, g: 6, rows: 3})
	knock.Index = 3
	series := video.Series{Info: video.Info{Width: 1920, Height: 1080, FPSNum: 60, FPSDen: 1}, Width: 160, Height: 90, Frames: 6000, Time: []int64{0}}
	series.DX, series.DY, series.Roll, series.Quality, series.Contrast = []float64{0}, []float64{0}, []float64{0}, []float64{0}, []float64{0}
	c := &cache{reads: map[string]int{}, errs: map[string]error{brokeFile: errors.New("unreadable cache entry")}, files: map[string]traces.File{
		boxFile:  {Kind: traces.KindBlackbox, Logs: []traces.Log{crash, turtle, knock}},
		vidFile:  series.File(),
		radioOne: {Kind: traces.KindRadio, Logs: []traces.Log{radioLog(startMs-2000, "AIR!", "AIR!", "AIR!")}},
		radioTwo: {Kind: traces.KindRadio, Logs: []traces.Log{radioLog(startMs, "AIR*", "ANGL", "ANGL", "ACRO", "ACRO")}},
	}}
	ev := map[string]session.Evidence{}
	for _, f := range []string{boxFile, allFile, brokeFile, radioOne, radioTwo, vidFile} {
		ev[f] = session.Evidence{Path: f, SHA256: sha(f)}
	}
	place := func(log int, start int64) align.Placement {
		return align.Placement{File: boxFile, SHA256: sha(boxFile), Log: log, StartMs: start, Method: align.MethodThrottle, Confidence: align.High, UncertaintyMs: i64(10)}
	}
	rep := align.Report{Schema: align.ReportSchema, RadioUTCOffset: "+11:00", Results: []align.Result{
		// Align marks a file failed when any of its logs is unplaced, with this reason.
		{Job: align.BlackboxJob, File: boxFile, SHA256: sha(boxFile), Status: align.StatusFailed, Reason: "1 of 3 logs could not be placed",
			Placements: []align.Placement{place(1, startMs), place(2, startMs+60_000)}, Unplaced: []align.Unplaced{{Log: 3, Reason: "no fit"}}},
		{Job: align.BlackboxJob, File: allFile, SHA256: sha(allFile), Status: align.StatusOK,
			Duplicates: []align.Duplicate{{Log: 1, Of: boxFile, OfLog: 1}, {Log: 2, Of: boxFile, OfLog: 2}}},
		{Job: align.BlackboxJob, File: brokeFile, SHA256: sha(brokeFile), Status: align.StatusFailed, Reason: "decoder failed", RetryMayHelp: true},
		{Job: align.RadioJob, File: radioOne, SHA256: sha(radioOne), Status: align.StatusOK},
		{Job: align.RadioJob, File: radioTwo, SHA256: sha(radioTwo), Status: align.StatusOK},
		{Job: align.VideoJob, File: vidFile, SHA256: sha(vidFile), Status: align.StatusOK,
			// The clip's first frame is 5 s before log 1's first frame, and it is 100 s long (6000 frames at 60).
			Clip: &align.ClipSummary{Outcome: "placed", StartMs: startMs - 5000, Rate: align.RateTrue},
			ClipPlacements: []align.ClipPlacement{{File: vidFile, ReferenceFile: boxFile, ReferenceLog: 1, OffsetMs: -5000, UncertaintyMs: 25,
				ClipRate: align.RateTrue, ChainUncertaintyMs: i64(35)}}},
	}}
	return rep, c, ev
}

func assembled(t *testing.T) (Report, *cache) {
	t.Helper()
	version, schema, _ := definitionCopy(t)
	checked, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	rep, c, ev := aSession(t)
	opt := Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", opt.Params)
	assemble(t.Context(), &r, rep, c, ev, checked, opt)
	return r, c
}

func find(t *testing.T, r Report, class Class) []Event {
	t.Helper()
	var out []Event
	for _, e := range r.Events {
		if e.Class == class {
			out = append(out, e)
		}
	}
	return out
}

func TestAnEventHasItsPlaceItsClipAndItsMethod(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	crash := find(t, r, Crash)
	if len(crash) != 1 {
		t.Fatalf("%+v", r.Events)
	}
	e := crash[0]
	if e.Kind != "crash" || e.Severity != "major" || !e.Proposable || e.Title != "crash, ended upside down" {
		t.Errorf("%+v", e)
	}
	// The log starts at startMs, and the jolt is 27.0 s in.
	if !e.Placed || e.AtMs != startMs+27_000 || e.At != "2027-01-15T08:00:27.000+11:00" || e.OffsetS != 27 {
		t.Errorf("at %q %d offset %v", e.At, e.AtMs, e.OffsetS)
	}
	if e.PlacedBy != align.MethodThrottle || e.Confidence != align.High || e.UncertaintyMs == nil || *e.UncertaintyMs != 10 {
		t.Errorf("placed by %q %q %v", e.PlacedBy, e.Confidence, e.UncertaintyMs)
	}
	// Fitted to this log: 27 s in the log is 32 s in the clip, which starts 5 s earlier.
	if e.Clip == nil || e.Clip.File != vidFile || e.Clip.Basis != BasisLog || e.Clip.TimeS != 32 || e.Clip.SHA256 != sha(vidFile) {
		t.Errorf("clip %+v", e.Clip)
	}
	if e.Method != Method || e.Thresholds == nil || *e.Thresholds != DefaultParams() {
		t.Errorf("method %q thresholds %+v", e.Method, e.Thresholds)
	}
	if e.Source != (Source{Type: "blackbox", File: boxFile, SHA256: sha(boxFile), Log: 1}) {
		t.Errorf("source %+v", e.Source)
	}
}

func TestEveryEventRecordsTheThresholdsItWasFoundWith(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	checked, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	rep, c, ev := aSession(t)
	p := DefaultParams()
	p.JoltG, p.GroupS, p.PullWidthMs, p.ArmEndS = 5, 3, 120, 6
	opt := Options{Params: p, Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", p)
	assemble(t.Context(), &r, rep, c, ev, checked, opt)
	n := 0
	for _, e := range r.Events {
		if e.Source.Type != "blackbox" {
			if e.Thresholds != nil || e.Method != MethodRadio {
				t.Errorf("a radio event has %+v %q", e.Thresholds, e.Method)
			}
			continue
		}
		n++
		if e.Thresholds == nil || *e.Thresholds != p {
			t.Errorf("%s has thresholds %+v", e.Class, e.Thresholds)
		}
	}
	if n == 0 || r.Thresholds != p {
		t.Errorf("%d blackbox events, report thresholds %+v", n, r.Thresholds)
	}
}

func TestATurtleInAnotherLogIsInTheClipByTheRadioClock(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	turtle := find(t, r, Turtle)
	if len(turtle) != 1 {
		t.Fatalf("%+v", r.Events)
	}
	e := turtle[0]
	// Log 2 starts 60 s after log 1, so 65 s into the clip.
	// The clip's chain is 35 ms and the turtle's own log is placed to 10 ms.
	if e.Clip == nil || e.Clip.Basis != BasisRadioClock || e.Clip.TimeS != 65 || e.Clip.UncertaintyMs == nil || *e.Clip.UncertaintyMs != 45 {
		t.Errorf("clip %+v", e.Clip)
	}
	if e.Kind != "turtle" || e.Severity != "info" || e.Title != "turtle, flipped upright" {
		t.Errorf("%+v", e)
	}
	if flips := find(t, r, TurtleFlip); len(flips) != 1 || flips[0].Proposable || flips[0].Kind != "" {
		t.Errorf("%+v", flips)
	}
}

func TestALogWithNoPlacementHasEventsWithAnOffsetAndNoInstant(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	knock := find(t, r, Knock)
	if len(knock) != 1 {
		t.Fatalf("%+v", r.Events)
	}
	e := knock[0]
	if e.Placed || e.At != "" || e.AtMs != 0 || e.Clip != nil || e.OffsetS != 10 || e.Source.Log != 3 {
		t.Errorf("%+v", e)
	}
	// The unplaced log's arm and disarm have an offset and no instant too, and the
	// disarm is last, at the log's end.
	if r.Summary.Unplaced != 3 || r.Events[len(r.Events)-1].Class != Disarmed {
		t.Errorf("unplaced %d, last %s", r.Summary.Unplaced, r.Events[len(r.Events)-1].Class)
	}
	var arm *ArmReport
	for i, a := range r.Arms {
		if a.Log == 3 {
			arm = &r.Arms[i]
		}
	}
	if arm == nil || arm.Placed || arm.Events != 3 {
		t.Errorf("%+v", arm)
	}
}

func TestABlockedRadioLogAndAModeChangeComeFromTheRadioClock(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	blocked := find(t, r, Blocked)
	if len(blocked) != 1 {
		t.Fatalf("%+v", r.Events)
	}
	b := blocked[0]
	if b.Kind != "rearm-attempt" || b.Severity != "info" || !b.Proposable || b.Source.Type != "radio" || b.Source.File != radioOne || b.AtMs != startMs-2000 {
		t.Errorf("%+v", b)
	}
	// 2 s before log 1, which is 3 s after the clip began.
	if b.Clip == nil || b.Clip.Basis != BasisRadioClock || b.Clip.TimeS != 3 || b.Clip.UncertaintyMs == nil || *b.Clip.UncertaintyMs != 35 {
		t.Errorf("clip %+v", b.Clip)
	}
	changes := find(t, r, ModeChange)
	if len(changes) != 1 || changes[0].Values.From != "ANGL" || changes[0].Values.To != "ACRO" || changes[0].AtMs != startMs+3000 {
		t.Fatalf("%+v", changes)
	}
	for _, c := range changes {
		if c.Proposable || c.Kind != "" || c.Severity != "" {
			t.Errorf("a mode change has a kind: %+v", c)
		}
	}
}

func TestAClassWithNoKindIsASuggestionWithItsCountAndNeverProposable(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	want := map[Class]int{ModeChange: 1, TurtleFlip: 1}
	if len(r.Suggestions) != len(want) {
		t.Fatalf("%+v", r.Suggestions)
	}
	for _, s := range r.Suggestions {
		if s.Found != want[s.Class] || s.Why == "" {
			t.Errorf("%+v", s)
		}
	}
	proposable := 0
	for _, e := range r.Events {
		if e.Proposable {
			proposable++
			if e.Kind == "" || e.Severity == "" {
				t.Errorf("%+v is proposable and has no kind", e)
			}
		} else if e.Kind != "" || e.Severity != "" {
			t.Errorf("%+v has a kind and is not proposable", e)
		}
	}
	if r.Summary.Proposable != proposable || r.Summary.Events != len(r.Events) {
		t.Errorf("%+v", r.Summary)
	}
}

func TestEventsAreInTimeOrderAndTheUnplacedComeLast(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	last := int64(0)
	seenUnplaced := false
	for _, e := range r.Events {
		if !e.Placed {
			seenUnplaced = true
			continue
		}
		if seenUnplaced {
			t.Errorf("%s is placed after one that is not", e.Class)
		}
		if e.AtMs < last {
			t.Errorf("%s at %d is before %d", e.Class, e.AtMs, last)
		}
		last = e.AtMs
	}
}

func TestAFileThatFailedIsLeftOutSaidSoAndMakesTheExitOne(t *testing.T) {
	t.Parallel()
	r, c := assembled(t)
	// A failure a retry may fix is the machine's, so exit 3.
	if r.OK || r.ExitCode() != exitDependency || len(r.Skipped) != 1 || r.Skipped[0].File != brokeFile || !r.Skipped[0].RetryMayHelp {
		t.Errorf("ok %v exit %d skipped %+v", r.OK, r.ExitCode(), r.Skipped)
	}
	if r.Duplicates != 2 {
		t.Errorf("duplicates %d", r.Duplicates)
	}
	if c.reads[allFile] != 0 {
		t.Error("a file of repeats was read")
	}
	if c.reads[boxFile] != 1 || c.reads[vidFile] != 1 {
		t.Errorf("reads %v: each file is read once", c.reads)
	}
}

func TestACacheThatDoesNotAnswerIsTheDependencysExit(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	checked, _ := Check(version, schema)
	rep, c, ev := aSession(t)
	c.errs[boxFile] = fmt.Errorf("%w: disk refused", extract.ErrCache)
	opt := Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", opt.Params)
	assemble(t.Context(), &r, rep, c, ev, checked, opt)
	if r.ExitCode() != exitDependency {
		t.Errorf("exit %d, skipped %+v", r.ExitCode(), r.Skipped)
	}
}

func TestACancelledRunStopsBetweenFiles(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	checked, _ := Check(version, schema)
	rep, c, ev := aSession(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel once the first blackbox file has been read and its events made.
	c.after = func(path string) {
		if path == boxFile {
			cancel()
		}
	}
	opt := Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", opt.Params)
	assemble(ctx, &r, rep, c, ev, checked, opt)
	if c.reads[boxFile] != 1 {
		t.Fatalf("the first file was not read: %v", c.reads)
	}
	// What was found before the cancel is dropped, as a half read session is not a
	// report, and the lists are empty and not null.
	if r.ExitCode() != exitDependency || r.OK || len(r.Events) != 0 || len(r.Arms) != 0 || r.Events == nil || r.Arms == nil || r.Skipped == nil {
		t.Errorf("exit %d ok %v events %d arms %d", r.ExitCode(), r.OK, len(r.Events), len(r.Arms))
	}
}
