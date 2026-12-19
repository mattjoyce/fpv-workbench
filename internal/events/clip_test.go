package events

import (
	"math"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
)

const (
	logA     = "flights/s/evidence/blackbox/btfl_001.bbl"
	logB     = "flights/s/evidence/blackbox/btfl_002.bbl"
	clipFile = "flights/s/evidence/video/VID00001.mov"
)

func i64(v int64) *int64 { return &v }

// aClip is a clip of 100 s of its own clock placed on logA, which starts 10 s
// after the clip does (offset -10 s), at the NTSC rate. Its start on the radio
// clock is 1 000 000 ms.
func aClip() align.Result {
	return align.Result{
		Job: align.VideoJob, File: clipFile, SHA256: "ab" + "cdef0123456789", Status: align.StatusOK,
		Clip: &align.ClipSummary{Outcome: "placed", StartMs: 1_000_000, Rate: align.RateNTSC},
		ClipPlacements: []align.ClipPlacement{{
			File: clipFile, ReferenceFile: logA, ReferenceLog: 1, OffsetMs: -10_000, UncertaintyMs: 30, ClipRate: align.RateNTSC,
			ChainUncertaintyMs: i64(45),
		}},
	}
}

func TestAnEventInALogTheClipWasFittedToTakesTheFitsOwnOffset(t *testing.T) {
	t.Parallel()
	c := NewClips([]align.Result{aClip()}, map[string]float64{clipFile: 100})
	ref := c.Locate(At{File: logA, Log: 1, OffsetS: 20.02})
	if ref == nil || ref.File != clipFile || ref.Basis != BasisLog {
		t.Fatalf("%+v", ref)
	}
	// (20.02 + 10) log seconds over 1.001 log seconds per clip second.
	if want := ms(30.02 / 1.001); math.Abs(ref.TimeS-want) > 1e-9 {
		t.Errorf("clip time %v, want %v", ref.TimeS, want)
	}
	if ref.UncertaintyMs == nil || *ref.UncertaintyMs != 30 {
		t.Errorf("uncertainty %v", ref.UncertaintyMs)
	}
}

func TestAnEventInAnotherLogIsReachedThroughTheRadioClock(t *testing.T) {
	t.Parallel()
	c := NewClips([]align.Result{aClip()}, map[string]float64{clipFile: 100})
	// 1 000 000 ms is the clip's start; 31 s later is 30.969 s of its clock.
	ref := c.Locate(At{File: logB, Log: 1, OffsetS: 2, InstantMs: 1_031_000, HasInstant: true, LogUncertaintyMs: i64(10)})
	if ref == nil || ref.Basis != BasisRadioClock {
		t.Fatalf("%+v", ref)
	}
	if want := ms(31 / 1.001); math.Abs(ref.TimeS-want) > 1e-9 {
		t.Errorf("clip time %v, want %v", ref.TimeS, want)
	}
	// The clip's chain is 45 ms, and the event's own log adds its 10.
	if ref.UncertaintyMs == nil || *ref.UncertaintyMs != 55 {
		t.Errorf("uncertainty %v, want the chain's 45 and the log's 10", ref.UncertaintyMs)
	}
	// A log whose placement has no bound leaves the clip time without one.
	if ref := c.Locate(At{File: logB, Log: 1, OffsetS: 2, InstantMs: 1_031_000, HasInstant: true}); ref == nil || ref.UncertaintyMs != nil {
		t.Errorf("%+v", ref)
	}
	// A radio event has no log, so only the chain.
	if ref := c.Locate(At{InstantMs: 1_031_000, HasInstant: true}); ref == nil || ref.UncertaintyMs == nil || *ref.UncertaintyMs != 45 {
		t.Errorf("%+v", ref)
	}
}

func TestAnEventOutsideTheClipHasNone(t *testing.T) {
	t.Parallel()
	c := NewClips([]align.Result{aClip()}, map[string]float64{clipFile: 100})
	for name, at := range map[string]At{
		"before the clip":        {InstantMs: 999_000, HasInstant: true},
		"after the clip":         {InstantMs: 1_101_000, HasInstant: true},
		"its log, past the clip": {File: logA, Log: 1, OffsetS: 91.2},
		"its log, before":        {File: logA, Log: 1, OffsetS: -11},
		"no instant, no fit":     {File: logB, Log: 1, OffsetS: 5},
	} {
		if ref := c.Locate(at); ref != nil {
			t.Errorf("%s: %+v", name, ref)
		}
	}
}

func TestAClipThatWasNotPlacedOrHasNoLengthIsNotOffered(t *testing.T) {
	t.Parallel()
	unplaced := aClip()
	unplaced.Clip = &align.ClipSummary{Outcome: "unplaced"}
	noLength := aClip()
	noLength.File = "flights/s/evidence/video/VID00002.mov"
	c := NewClips([]align.Result{unplaced, noLength}, map[string]float64{clipFile: 100})
	if ref := c.Locate(At{InstantMs: 1_031_000, HasInstant: true}); ref != nil {
		t.Errorf("%+v", ref)
	}
	var zero Clips
	if ref := zero.Locate(At{File: logA, Log: 1, OffsetS: 20}); ref != nil {
		t.Errorf("%+v", ref)
	}
}

func TestTheFitOnTheEventsOwnLogWinsOverAnEarlierClipReachedByTheRadioClock(t *testing.T) {
	t.Parallel()
	early := aClip()
	early.File, early.SHA256 = "flights/s/evidence/video/VID00000.mov", "0000"
	early.Clip.StartMs = 990_000 // contains the event's instant by the radio clock
	early.ClipPlacements = nil
	c := NewClips([]align.Result{aClip(), early}, map[string]float64{clipFile: 100, early.File: 100})
	ref := c.Locate(At{File: logA, Log: 1, OffsetS: 20, InstantMs: 1_030_000, HasInstant: true})
	if ref == nil || ref.File != clipFile || ref.Basis != BasisLog {
		t.Fatalf("%+v", ref)
	}
}

// A clip fitted to the event's own log that puts the event outside itself says the
// event is not in the clip. The radio clock does not overrule that fit, since
// BasisRadioClock is for a clip that was not fitted to the log.
func TestAClipFittedToTheLogButNotCoveringTheEventIsNotReachedByTheRadioClock(t *testing.T) {
	t.Parallel()
	both := aClip()
	both.ClipPlacements = append(both.ClipPlacements, align.ClipPlacement{
		File: clipFile, ReferenceFile: logB, ReferenceLog: 1, OffsetMs: 5, UncertaintyMs: 30, ClipRate: align.RateNTSC,
		ChainUncertaintyMs: i64(60),
	})
	other := aClip()
	other.File, other.SHA256 = "flights/s/evidence/video/VID00002.mov", "ef"+"cdef0123456789"
	other.Clip.StartMs = 1_000_010
	other.ClipPlacements = other.ClipPlacements[:1]
	other.ClipPlacements[0].File = other.File
	dur := map[string]float64{clipFile: 100, other.File: 100}

	// The fit to logB puts the event 5 ms before the clip, while the clip's start
	// (from logA, the better chain) puts it 15 ms in.
	at := At{File: logB, Log: 1, OffsetS: 0, InstantMs: 1_000_015, HasInstant: true}
	if ref := NewClips([]align.Result{both}, dur).Locate(at); ref != nil {
		t.Fatalf("the clip fitted to the log was reached by %s: %+v", ref.Basis, ref)
	}
	// Another clip that was not fitted to logB is still reached through the radio clock.
	ref := NewClips([]align.Result{both, other}, dur).Locate(at)
	if ref == nil || ref.File != other.File || ref.Basis != BasisRadioClock {
		t.Fatalf("%+v", ref)
	}
}
