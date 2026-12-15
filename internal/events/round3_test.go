package events

import (
	"context"
	"log/slog"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

func joltCount(t *testing.T, a Arm) int {
	t.Helper()
	n := 0
	for _, i := range a.Incidents {
		n += len(i.Jolts)
	}
	return n
}

// Two peaks exactly a second apart are one jolt, and the stronger is kept. A hundredth
// of a second more and they are two. Flipping the comparison fails this.
func TestPeaksAreOneJoltAtExactlyTheSeparationAndTwoJustPast(t *testing.T) {
	t.Parallel()
	a, err := Detect(synthLog(40, 1, 1, spike{at: 10, g: 6, rows: 1, flat: true}, spike{at: 11, g: 5, rows: 1, flat: true}), DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if n := joltCount(t, a); n != 1 || a.Incidents[0].Jolts[0].G != 6 {
		t.Errorf("%d jolts at exactly 1 s", n)
	}
	b, err := Detect(synthLog(40, 1, 1, spike{at: 10, g: 6, rows: 1, flat: true}, spike{at: 11.01, g: 5, rows: 1, flat: true}), DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if n := joltCount(t, b); n != 2 {
		t.Errorf("%d jolts just past 1 s", n)
	}
}

// A cancel during the read of the last file, which no later file is there to
// notice, still clears the report and is a stop.
func TestACancelDuringTheLastFileIsAStop(t *testing.T) {
	t.Parallel()
	rep, c, ev := aSession(t)
	rep = without(rep, brokeFile)
	// Keep only the blackbox file, so no later result is there to see the cancel, and
	// cancel when the blackbox file has been read, which is the last of the loop.
	rep = without(rep, radioOne, radioTwo, allFile, vidFile)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.after = func(path string) {
		if path == boxFile {
			cancel()
		}
	}
	version, schema, _ := definitionCopy(t)
	checked, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	r := newReport("test", "s", DefaultParams())
	assemble(ctx, &r, rep, c, ev, checked, Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)})
	if r.ExitCode() != exitDependency || r.OK || len(r.Events) != 0 || len(r.Arms) != 0 {
		t.Errorf("exit %d ok %v events %d arms %d", r.ExitCode(), r.OK, len(r.Events), len(r.Arms))
	}
}

// A failure extract stored for a file keeps its retry flag, so one a retry may fix
// exits 3 and one it would not exits 1.
func TestAFailureExtractStoredKeepsItsRetryFlag(t *testing.T) {
	t.Parallel()
	for _, retry := range []bool{true, false} {
		rep, c, ev := aSession(t)
		rep = without(rep, brokeFile)
		c.errs[boxFile] = &extract.FailedError{File: boxFile, Reason: "the decoder timed out", RetryMayHelp: retry}
		r := assembleWith(t, rep, c, ev)
		want := exitData
		if retry {
			want = exitDependency
		}
		if r.ExitCode() != want || len(r.Skipped) != 1 || r.Skipped[0].RetryMayHelp != retry {
			t.Errorf("retry %v: exit %d skipped %+v", retry, r.ExitCode(), r.Skipped)
		}
	}
}
