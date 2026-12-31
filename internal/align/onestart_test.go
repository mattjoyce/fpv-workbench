package align

import (
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// at is a placement that starts the clip at startMs, from overlapS of a log.
func at(startMs int64, overlapS float64) ClipPlacement {
	return ClipPlacement{StartMs: startMs, OverlapS: overlapS, ChainUncertaintyMs: int64p(30)}
}

// startsOf runs oneStart over fits that all place the clip as ps says.
func startsOf(ps ...ClipPlacement) (kept []ClipPlacement, recs []ClipFit, torn bool) {
	fits := make([]tried, len(ps))
	recs = make([]ClipFit, len(ps))
	for i := range ps {
		fits[i].placed, recs[i].Placed = true, true
	}
	kept, torn = oneStart(fits, recs, func(i int, _ clipFit) ClipPlacement { return ps[i] })
	return kept, recs, torn
}

func TestAClipKeepsTheStartWithMostBehindIt(t *testing.T) {
	t.Parallel()
	// The two starts VID00062 of 2027-01-01 was given, and the seconds behind each.
	kept, recs, torn := startsOf(at(1798783748092, 34.4), at(1798784319968, 89.9))
	if torn || len(kept) != 1 || kept[0].OverlapS != 89.9 {
		t.Fatalf("kept %+v, torn %v", kept, torn)
	}
	if recs[0].Placed || recs[0].Refused != ReasonOtherStart || recs[0].Reason == "" || !recs[1].Placed || recs[1].Refused != "" {
		t.Errorf("%+v", recs)
	}
	// Two short logs that agree outweigh one that does not.
	if kept, _, torn := startsOf(at(0, 40), at(200, 45), at(90_000, 42)); torn || len(kept) != 2 {
		t.Errorf("kept %+v, torn %v", kept, torn)
	}
}

func TestAClipWithNoClearStartIsNotPlaced(t *testing.T) {
	t.Parallel()
	kept, recs, torn := startsOf(at(0, 40), at(90_000, 60))
	if !torn || kept != nil || recs[0].Refused == "" || recs[1].Refused == "" || recs[0].Placed || recs[1].Placed {
		t.Errorf("kept %+v, torn %v, %+v", kept, torn, recs)
	}
}

// moved scales what the picture did, as a craft that hardly moves would.
func moved(v video.Series, by float64) video.Series {
	for i := range v.DX {
		v.DX[i], v.DY[i], v.Roll[i] = v.DX[i]*by, v.DY[i]*by, v.Roll[i]*by
	}
	return v
}

func TestAStillPictureDoesNotPlaceAClipByItself(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 40, 61, allAxes)
	logs := []clipBox{logBox("a.bbl", g, logStart, int64p(10))}
	still := clipOf(g, -10, RateTrue, 70, 62, nil)
	// The fit is as good as ever, since a correlation does not see the scale.
	made, sum := (input{offset: e2eZone}).placeClip(clipInput{file: "v.mov", series: moved(still, 0.02)}, logs)
	if made != nil || sum.Reason != ReasonNoFit || sum.Fits[0].Correlation < 0.95 || !strings.Contains(sum.Fits[0].Reason, "hardly moves") {
		t.Errorf("%+v", sum)
	}
}

func TestANearFitJoinsAPlacementAtTheSameStart(t *testing.T) {
	t.Parallel()
	g1, g2 := synthGyro(t, 40, 41, allAxes), synthGyro(t, 40, 42, allAxes)
	const gap = 70.0
	v := clipOf(g1, -20, RateTrue, 150, 43, nil)
	v2 := moved(clipOf(g2, -20-gap, RateTrue, 150, 44, nil), 0.02) // the second arm hardly moves
	for k := range v.DX {
		if float64(k)/60 >= 20+gap {
			v.DX[k], v.DY[k], v.Roll[k] = v2.DX[k], v2.DY[k], v2.Roll[k]
		}
	}
	place := func(secondMs int64) ([]ClipPlacement, ClipSummary) {
		logs := []clipBox{logBox("a.bbl", g1, logStart, int64p(10)), logBox("b.bbl", g2, secondMs, int64p(10))}
		return (input{offset: e2eZone}).placeClip(clipInput{file: "v.mov", series: v}, logs)
	}
	made, sum := place(logStart + int64(gap*1000))
	if len(made) != 2 || !sum.Fits[1].Placed || made[1].Confidence != Medium || !strings.Contains(strings.Join(made[1].Notes, " "), "by itself") {
		t.Errorf("%d placements, %+v", len(made), sum.Fits)
	}
	// The same log, said by the radio to be two seconds later, does not agree.
	if made, sum := place(logStart + int64(gap*1000) + 2000); len(made) != 1 || sum.Fits[1].Placed {
		t.Errorf("%d placements, %+v", len(made), sum.Fits)
	}
}
