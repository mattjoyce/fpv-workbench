package align

import (
	"cmp"
	"strings"
	"testing"
)

func placedLog(file string, log int, method, confidence string) Placement {
	return Placement{File: file, Log: log, Method: method, Confidence: confidence}
}

func TestAVerdictSaysHowAFileWasPlacedOrWhyNot(t *testing.T) {
	t.Parallel()
	const f, g = "flights/s/evidence/blackbox/btfl_001.bbl", "flights/s/evidence/blackbox/btfl_all.bbl"
	for _, c := range []struct {
		name    string
		file    string // the file whose verdict is read, f when empty
		results []Result
		want    Verdict
		contain []string
	}{
		{"one log placed by a fit", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{placedLog(f, 1, MethodThrottle, High)}}},
			Verdict{Placed: true, Reason: "throttle-fit, high confidence"}, nil},
		{"several logs placed by two methods", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{
				placedLog(f, 1, MethodThrottle, High), placedLog(f, 2, MethodPackPowerOn, Medium), placedLog(f, 3, MethodThrottle, High)}}},
			Verdict{Placed: true, Reason: "3 logs placed (2 throttle-fit, 1 pack-power-on), weakest confidence medium"}, nil},
		{"a dump whose logs repeat placed logs", g,
			[]Result{
				{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{placedLog(f, 1, MethodThrottle, High), placedLog(f, 2, MethodThrottle, High)}},
				{Job: BlackboxJob, File: g, Status: StatusOK, Duplicates: []Duplicate{{Log: 1, Of: f, OfLog: 1}, {Log: 2, Of: f, OfLog: 2}}}},
			Verdict{Placed: true, Reason: "all 2 logs repeat logs placed in " + f + ": 2 logs placed (2 throttle-fit), weakest confidence high"}, nil},
		// The dump's own log is high, and the log it repeats is medium: the
		// file's weakest placement is the inherited one.
		{"a dump with a log of its own and a repeat of a weaker one", g,
			[]Result{
				{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{placedLog(f, 1, MethodPackPowerOn, Medium)}},
				{Job: BlackboxJob, File: g, Status: StatusOK, Placements: []Placement{placedLog(g, 2, MethodThrottle, High)}, Duplicates: []Duplicate{{Log: 1, Of: f, OfLog: 1}}}},
			Verdict{Placed: true, Reason: "2 logs placed (1 throttle-fit, 1 pack-power-on), weakest confidence medium; of these, 1 repeat logs placed in " + f}, nil},
		{"a log whose fit found nothing and took the first row", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{placedLog(f, 1, MethodFirstRow, Low)}}},
			Verdict{}, []string{"log 1 fitted nothing", "first row"}},
		{"a dump that repeats a log that is not placed", g,
			[]Result{
				{Job: BlackboxJob, File: f, Status: StatusOK, Placements: []Placement{placedLog(f, 1, MethodFirstRow, Low)}},
				{Job: BlackboxJob, File: g, Status: StatusOK, Duplicates: []Duplicate{{Log: 1, Of: f, OfLog: 1}}}},
			Verdict{}, []string{"log 1 repeats log 1 of " + f, "not placed"}},
		{"two logs placed and one that no radio log pairs with", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusFailed, Reason: "1 of 3 logs could not be placed",
				Placements: []Placement{placedLog(f, 1, MethodThrottle, High), placedLog(f, 2, MethodThrottle, High)},
				Unplaced:   []Unplaced{{Log: 3, Reason: "no armed radio log pairs with it"}}}},
			Verdict{Reason: "2 of 3 logs are placed; log 3: no armed radio log pairs with it"}, nil},
		{"two logs that no radio log pairs with", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusFailed, Unplaced: []Unplaced{{Log: 2, Reason: "no radio"}, {Log: 1, Reason: "no radio either"}}}},
			Verdict{Reason: "log 1: no radio either (and 1 more)"}, nil},
		{"extract has not run on it", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusSkipped, Reason: "no cached traces; run `workbench extract` on the session first", RetryMayHelp: true, code: exitMissedStep}},
			Verdict{Reason: "no cached traces; run `workbench extract` on the session first", RetryMayHelp: true}, nil},
		{"the decoder does not answer", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusSkipped, Reason: "blackbox_decode is not available", RetryMayHelp: true, code: exitDependency}},
			Verdict{Down: true, Reason: "blackbox_decode is not available", RetryMayHelp: true}, nil},
		{"extract failed on it", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusFailed, Reason: "extract failed on " + f + ": truncated"}},
			Verdict{Reason: "extract failed on " + f + ": truncated"}, nil},
		{"a file with no logs", "",
			[]Result{{Job: BlackboxJob, File: f, Status: StatusOK}},
			Verdict{Reason: "the file holds no logs"}, nil},
	} {
		got := Report{Results: c.results}.Verdicts()[cmp.Or(c.file, f)]
		switch {
		case len(c.contain) > 0:
			if got.Placed || got.Down {
				t.Errorf("%s: %+v", c.name, got)
			}
			for _, s := range c.contain {
				if !strings.Contains(got.Reason, s) {
					t.Errorf("%s: no %q in %q", c.name, s, got.Reason)
				}
			}
		case got != c.want:
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestVerdictsAreOfBlackboxFilesOnly(t *testing.T) {
	t.Parallel()
	r := Report{Results: []Result{{Job: RadioJob, File: "RadioLogs/r.csv", Status: StatusOK}, {Job: BlackboxJob, File: "blackbox/a.bbl", Status: StatusOK}}}
	if v := r.Verdicts(); len(v) != 1 || v["blackbox/a.bbl"].Reason == "" {
		t.Fatalf("%+v", v)
	}
}
