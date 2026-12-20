package events

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func assembleWith(t *testing.T, rep align.Report, c *cache, ev map[string]session.Evidence) Report {
	t.Helper()
	version, schema, _ := definitionCopy(t)
	checked, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", opt.Params)
	assemble(t.Context(), &r, rep, c, ev, checked, opt)
	return r
}

// without drops the results of some files from a report.
func without(rep align.Report, files ...string) align.Report {
	var kept []align.Result
	for _, res := range rep.Results {
		drop := false
		for _, f := range files {
			drop = drop || res.File == f
		}
		if !drop {
			kept = append(kept, res)
		}
	}
	rep.Results = kept
	return rep
}

// Align marks a file failed when one of its logs could not be placed, with the
// logs it did place still in the result. The events of every log of the file are
// reported all the same, and the file is not a skip.
func TestAFileOfTwoPlacedLogsAndAnUnplacedOneGivesTheEventsOfAllThree(t *testing.T) {
	t.Parallel()
	rep, c, ev := aSession(t)
	rep = without(rep, brokeFile)
	if rep.Results[0].Status != align.StatusFailed || len(rep.Results[0].Placements) != 2 || len(rep.Results[0].Unplaced) != 1 {
		t.Fatalf("the fixture is not align's output for a file with an unplaced log: %+v", rep.Results[0])
	}
	r := assembleWith(t, rep, c, ev)
	if r.ExitCode() != 0 || !r.OK || len(r.Skipped) != 0 {
		t.Fatalf("exit %d ok %v skipped %+v", r.ExitCode(), r.OK, r.Skipped)
	}
	logs := map[int]bool{}
	for _, e := range r.Events {
		if e.Source.Type == "blackbox" {
			logs[e.Source.Log] = true
		}
	}
	if len(logs) != 3 || len(r.Arms) != 3 {
		t.Errorf("events in logs %v, %d arms", logs, len(r.Arms))
	}
	for _, e := range r.Events {
		if e.Source.Log == 3 && (e.Placed || e.At != "") {
			t.Errorf("the unplaced log's event has an instant: %+v", e.At)
		}
		if e.Source.Log == 1 && !e.Placed {
			t.Errorf("a placed log's event has none")
		}
	}
}

func TestAFailedFileWithNoLogsToReadIsStillASkip(t *testing.T) {
	t.Parallel()
	rep, c, ev := aSession(t)
	rep = without(rep, boxFile)
	rep.Results = append(rep.Results, align.Result{Job: align.BlackboxJob, File: boxFile, SHA256: sha(boxFile), Status: align.StatusFailed, Reason: "decoder failed", RetryMayHelp: false})
	r := assembleWith(t, rep, c, ev)
	var got *Skipped
	for i, s := range r.Skipped {
		if s.File == boxFile {
			got = &r.Skipped[i]
		}
	}
	if got == nil || got.Reason != "decoder failed" || r.ExitCode() != exitDependency {
		// brokeFile is still in the report and may be retried, which is exit 3.
		t.Errorf("exit %d skipped %+v", r.ExitCode(), r.Skipped)
	}
	rep = without(rep, brokeFile)
	if r := assembleWith(t, rep, c, ev); r.ExitCode() != exitData {
		t.Errorf("a failure no retry would fix exited %d", r.ExitCode())
	}
}

func TestAnExtractNotRunIsTheCallersStepAndSaysSo(t *testing.T) {
	t.Parallel()
	rep, c, ev := aSession(t)
	rep = without(rep, brokeFile)
	c.errs[boxFile] = extract.ErrNotExtracted
	r := assembleWith(t, rep, c, ev)
	if r.ExitCode() != exitUsage || len(r.Skipped) != 1 || !strings.Contains(r.Skipped[0].Reason, "run `workbench extract`") {
		t.Errorf("exit %d skipped %+v", r.ExitCode(), r.Skipped)
	}
}

func TestAClipWhoseMotionCannotBeReadIsARetryableFailureAndExits3(t *testing.T) {
	t.Parallel()
	rep, c, ev := aSession(t)
	rep = without(rep, brokeFile)
	c.files[vidFile] = traces.File{Kind: traces.KindVideo}
	r := assembleWith(t, rep, c, ev)
	if r.ExitCode() != exitDependency || len(r.Skipped) != 1 || r.Skipped[0].File != vidFile || !r.Skipped[0].RetryMayHelp {
		t.Errorf("exit %d skipped %+v", r.ExitCode(), r.Skipped)
	}
}

func TestAWidthOfZeroIsInTheReportAndNotLeftOut(t *testing.T) {
	t.Parallel()
	// One row over the threshold is 0 ms wide.
	arm, err := Detect(synthLog(30, 1, 1, spike{at: 10, g: 6, rows: 1}), DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	b := builder{checked: mustChecked(t), params: DefaultParams()}
	evs := b.armEvents(Source{Type: "blackbox", File: boxFile, Log: 1}, arm, place{})
	var jolt Event
	for _, e := range evs {
		if e.Class == Knock {
			jolt = e
		}
	}
	raw, err := json.Marshal(jolt.Values)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"width_ms":0`) {
		t.Errorf("%s", raw)
	}
}

func mustChecked(t *testing.T) Checked {
	t.Helper()
	version, schema, _ := definitionCopy(t)
	c, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The thresholds are inclusive or exclusive as the script had them, and each is
// tested on both sides of the exact value.
func TestTheThresholdsAreTheScriptsAtTheirExactValues(t *testing.T) {
	t.Parallel()
	type tc struct {
		name   string
		log    func() traces.Log
		expect []Class
	}
	flat := func(at, g float64, rows int) spike { return spike{at: at, g: g, rows: rows, flat: true} }
	cases := []tc{
		{"4 g exactly is a jolt", func() traces.Log { return synthLog(40, 1, 1, flat(10, 4, 1)) }, []Class{Knock}},
		{"just under 4 g is not", func() traces.Log { return synthLog(40, 1, 1, flat(10, 3.999, 1)) }, nil},
		{"peaks exactly 1 s apart are one jolt", func() traces.Log { return synthLog(40, 1, 1, flat(10, 6, 1), flat(11, 5, 1)) }, []Class{Knock}},
		{"peaks just over 1 s apart are two jolts of one incident", func() traces.Log { return synthLog(40, 1, 1, flat(10, 6, 1), flat(11.01, 5, 1)) }, []Class{Knock}},
		{"jolts 1.99 s apart are one incident", func() traces.Log { return synthLog(40, 1, 1, flat(10, 6, 1), flat(11.99, 6, 1)) }, []Class{Knock}},
		{"jolts exactly 2 s apart are two", func() traces.Log { return synthLog(40, 1, 1, flat(10, 6, 1), flat(12, 6, 1)) }, []Class{Knock, Knock}},
		{"the arm ending exactly 4 s after the last jolt is not how it ended", func() traces.Log { return synthLog(30, 1, -1, flat(26, 6, 1)) }, []Class{Knock}},
		{"the arm ending just under 4 s after is", func() traces.Log { return synthLog(30, 1, -1, flat(26.01, 6, 1)) }, []Class{Crash}},
		{"a jolt at 1.99 s is a bump on takeoff", func() traces.Log { return synthLog(30, 1, 1, flat(1.99, 6, 1)) }, []Class{Takeoff}},
		{"a jolt at 2 s is a knock", func() traces.Log { return synthLog(30, 1, 1, flat(2, 6, 1)) }, []Class{Knock}},
		{"150 ms wide is not a pull", func() traces.Log { return synthLog(40, 1, 1, flat(10, 4.7, 16)) }, []Class{Knock}},
		{"160 ms wide is", func() traces.Log { return synthLog(40, 1, 1, flat(10, 4.7, 17)) }, []Class{Pull}},
	}
	for _, c := range cases {
		a, err := Detect(c.log(), DefaultParams())
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := classes(a)
		if fmt.Sprint(got) != fmt.Sprint(c.expect) {
			t.Errorf("%s: %v, want %v", c.name, got, c.expect)
		}
	}
}

// The titles are what Anam holds for the 12-12 events, and rung 4.2 sends them.
// A reworded title is a change to a fact, so it is a change to this test.
func TestTheTitlesAreTheOnesAnamHolds(t *testing.T) {
	t.Parallel()
	b := builder{checked: mustChecked(t), params: DefaultParams()}
	titles := func(l traces.Log) []string {
		arm, err := Detect(l, DefaultParams())
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range b.armEvents(Source{Type: "blackbox", File: boxFile, Log: 1}, arm, place{}) {
			if e.Class == Armed || e.Class == Disarmed {
				continue // the arm's own bookends, tested in arm_test.go
			}
			out = append(out, e.Title)
		}
		return out
	}
	for name, c := range map[string]struct {
		log  traces.Log
		want string
	}{
		"crash inverted":          {synthLog(30, 1, -1, spike{at: 27, g: 12, rows: 2}), "crash, ended upside down"},
		"crash tipped":            {synthLog(30, 1, 0.2, spike{at: 27, g: 12, rows: 2}), "crash, ended on its side"},
		"landing":                 {synthLog(30, 1, 1, spike{at: 27, g: 5, rows: 2}), "touchdown and disarm"},
		"knock":                   {synthLog(30, 1, 1, spike{at: 10, g: 6, rows: 2}), "knock, flew on"},
		"takeoff":                 {synthLog(30, 1, 1, spike{at: 1.5, g: 6, rows: 2}), "bump on takeoff, flew on"},
		"pull":                    {synthLog(30, 1, 1, spike{at: 10, g: 4.7, rows: 21}), "hard pull, sustained g"},
		"turtle":                  {synthLog(10, -1, 1), "turtle, flipped upright"},
		"turtle left on its back": {synthLog(10, -1, -1), "turtle, ended upside down"},
	} {
		got := titles(c.log)
		if len(got) == 0 || got[0] != c.want {
			t.Errorf("%s: %v, want %q", name, got, c.want)
		}
	}
	r, _ := assembled(t)
	for _, e := range r.Events {
		if e.Class == Blocked && e.Title != "arming blocked" {
			t.Errorf("%q", e.Title)
		}
	}
}
