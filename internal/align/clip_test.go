package align

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

const e2eZone = "+11:00"

// logStart is where the test logs' first frames sit on the radio clock.
const logStart = int64(1_797_053_900_000)

func TestAClipIsPlacedOnTheLogItFitsAndChainedToTheRadioClock(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 120, 31, allAxes)
	short := synthGyro(t, 10, 32, allAxes)
	in := input{offset: e2eZone}
	v := clipOf(g, -25.2, RateNTSC, 200, 33, nil)
	logs := []clipBox{logBox("a.bbl", g, logStart, int64p(10)), logBox("short.bbl", short, logStart+80_000, int64p(10))}
	made, sum := in.placeClip(clipInput{file: "video/VID1.mov", sha: strings.Repeat("d", 64), series: v}, logs)
	if sum.Outcome != "placed" || len(made) != 1 {
		t.Fatalf("%+v", sum)
	}
	p := made[0]
	if p.Schema != "workbench.placement/3" || p.Kind != "clip" || p.Method != MethodGyroMotion || p.File != "video/VID1.mov" || p.ReferenceFile != "a.bbl" || p.ReferenceLog != 1 || p.RadioFile != "radio.csv" {
		t.Errorf("%+v", p)
	}
	if math.Abs(float64(p.OffsetMs)+25200) > 3 {
		t.Errorf("offset %d ms, want about -25200", p.OffsetMs)
	}
	// The chain: the log's start on the radio clock and the offset make the clip's.
	if p.StartMs != logStart+p.OffsetMs || p.ReferenceStartMs != logStart || p.ReferenceOffsetMs != -20 || p.ReferenceMethod != MethodThrottle {
		t.Errorf("start %d, reference start %d, offset %d, method %s", p.StartMs, p.ReferenceStartMs, p.ReferenceOffsetMs, p.ReferenceMethod)
	}
	if !strings.HasSuffix(p.Start, e2eZone) || !strings.HasPrefix(p.Start, "2026-12-") {
		t.Errorf("start %q", p.Start)
	}
	// One frame, 17 ms, at least; and the allowance for the clock rate over the 25 s
	// to the log, 2 ms more; and the reference's 10 ms.
	if p.UncertaintyMs < 17 || p.UncertaintyMs > 30 || p.ChainUncertaintyMs == nil || *p.ChainUncertaintyMs != p.UncertaintyMs+10 || p.ReferenceUncertaintyMs == nil {
		t.Errorf("uncertainty %d, chain %v", p.UncertaintyMs, p.ChainUncertaintyMs)
	}
	if p.ClipRate != RateNTSC || p.ClipRateBasis != BasisFit || p.Confidence != High || p.Correlation < 0.95 || p.RunnerUpCorrelation == nil || p.OverlapS < 119 || len(p.Notes) == 0 {
		t.Errorf("%+v", p)
	}
	if sum.Start != p.Start || sum.StartMs != p.StartMs || sum.FromFile != "a.bbl" || sum.Rate != RateNTSC || sum.SpreadMs != nil || sum.OSD.Status != "not-implemented" {
		t.Errorf("%+v", sum)
	}
	// Every log has a fit record, the short one said not to have been tried.
	if len(sum.Fits) != 2 || !sum.Fits[0].Placed || sum.Fits[1].Tried || sum.Fits[1].Reason == "" {
		t.Errorf("%+v", sum.Fits)
	}
}

func TestTheClockThatFitsTheLogsIsTheClipsClock(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 100, 35, allAxes)
	in := input{offset: e2eZone}
	for _, rate := range []float64{RateNTSC, RateTrue} {
		v := clipOf(g, -30, rate, 160, 36, nil)
		made, sum := in.placeClip(clipInput{file: "v.mov", sha: strings.Repeat("d", 64), series: v}, []clipBox{logBox("a.bbl", g, logStart, nil)})
		if sum.Outcome != "placed" || sum.Rate != rate || made[0].ClipRate != rate || sum.RateBasis != BasisFit {
			t.Errorf("rate %v: %+v", rate, sum)
		}
	}
}

func TestSeveralLogsGiveSeveralPlacementsThatAgreeAndTheBestChainIsQuoted(t *testing.T) {
	t.Parallel()
	// Two flights in one clip, each 40 s, the second starting 70 s after the first
	// on the radio clock. The clip starts 20 s before the first.
	g1 := synthGyro(t, 40, 41, allAxes)
	g2 := synthGyro(t, 40, 42, allAxes)
	const gap = 70.0
	// A clip's picture is the craft's turning along the clip. Build it from both.
	v1 := clipOf(g1, -20, RateTrue, 150, 43, nil)
	v2 := clipOf(g2, -20-gap, RateTrue, 150, 44, nil)
	for k := range v1.DX { // one flight at a time, where each is flying, as the camera was
		clock := float64(k) / 60
		if clock >= 20+gap {
			v1.DX[k], v1.DY[k], v1.Roll[k] = v2.DX[k], v2.DY[k], v2.Roll[k]
		}
	}
	in := input{offset: e2eZone}
	logs := []clipBox{logBox("a.bbl", g1, logStart, int64p(10)), logBox("b.bbl", g2, logStart+int64(gap*1000)+3, int64p(40))}
	made, sum := in.placeClip(clipInput{file: "v.mov", sha: strings.Repeat("d", 64), series: v1}, logs)
	if len(made) != 2 || sum.Outcome != "placed" || sum.SpreadMs == nil {
		t.Fatalf("%d placements: %+v", len(made), sum)
	}
	// They put the clip's start within a few ms of each other, which is the check
	// on the fit that no other evidence is needed for.
	if *sum.SpreadMs > 12 {
		t.Errorf("the two logs put the clip's start %d ms apart", *sum.SpreadMs)
	}
	// The first has the smaller chain: the same fit, and a reference of 10 ms and not 40.
	if sum.FromFile != "a.bbl" {
		t.Errorf("quoted from %s", sum.FromFile)
	}
}

func TestAnUnknownReferenceUncertaintyIsUnknownAlongTheChain(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 40, 45, allAxes)
	in := input{offset: e2eZone}
	made, sum := in.placeClip(clipInput{file: "v.mov", sha: strings.Repeat("d", 64), series: clipOf(g, -10, RateTrue, 70, 46, nil)}, []clipBox{logBox("a.bbl", g, logStart, nil)})
	if sum.Outcome != "placed" || made[0].ChainUncertaintyMs != nil || made[0].ReferenceUncertaintyMs != nil || made[0].UncertaintyMs == 0 {
		t.Errorf("%+v %+v", made, sum)
	}
}

func TestAClipOfAPictureOfNothingIsNoPackConnected(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 40, 47, allAxes)
	v := clipOf(g, -10, RateTrue, 70, 48, nil)
	for i := range v.Contrast {
		v.Contrast[i] = 1.3
	}
	made, sum := (input{}).placeClip(clipInput{file: "v.mov", series: v}, []clipBox{logBox("a.bbl", g, logStart, nil)})
	if made != nil || sum.Outcome != "unplaced" || sum.Reason != ReasonNoPack || !strings.Contains(sum.Detail, "no power") || len(sum.Fits) != 0 {
		t.Errorf("%+v", sum)
	}
}

func TestAClipWithOnlyOtherFlightsLogsIsNotPlaced(t *testing.T) {
	t.Parallel()
	mine := synthGyro(t, 60, 51, allAxes)
	logs := []clipBox{logBox("x.bbl", synthGyro(t, 60, 52, allAxes), logStart, nil), logBox("y.bbl", synthGyro(t, 50, 53, allAxes), logStart+90_000, nil)}
	made, sum := (input{}).placeClip(clipInput{file: "v.mov", series: clipOf(mine, -20, RateNTSC, 120, 54, nil)}, logs)
	if made != nil || sum.Outcome != "unplaced" || sum.Reason != ReasonNoFit || !strings.Contains(sum.Detail, fmt.Sprintf("%.2f", minFitCorr)) {
		t.Fatalf("%+v", sum)
	}
	for _, f := range sum.Fits {
		if !f.Tried || f.Placed || f.Reason == "" || f.Correlation >= minFitCorr && f.Margin >= minFitMargin {
			t.Errorf("%+v", f)
		}
	}
}

func TestAClipWithNoLongLogIsNotPlacedAndSaysSo(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 12, 55, allAxes)
	for _, logs := range [][]clipBox{nil, {logBox("short.bbl", g, logStart, nil)}} {
		made, sum := (input{}).placeClip(clipInput{file: "v.mov", series: clipOf(g, -5, RateTrue, 30, 56, nil)}, logs)
		if made != nil || sum.Reason != ReasonNoLog {
			t.Errorf("%+v", sum)
		}
	}
}

func TestAReasonCodeIsASlugAnUnplacedPlacementCanCarry(t *testing.T) {
	t.Parallel()
	for _, r := range []string{ReasonNoPack, ReasonNoLog, ReasonNoFit} {
		if strings.Trim(r, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || strings.HasPrefix(r, "-") {
			t.Errorf("%q is not a slug", r)
		}
	}
}

func TestLogsFarApartInAClipSettleItsClock(t *testing.T) {
	t.Parallel()
	g1 := synthGyro(t, 40, 61, allAxes)
	g2 := synthGyro(t, 40, 62, allAxes)
	const c, t1, t2 = int64(1_797_053_000_000), 20.0, 140.0 // the clip's start, and the clip's seconds at which the logs start
	for _, rate := range []float64{RateNTSC, RateTrue} {
		a := clipOf(g1, -rate*t1, rate, 200, 63, nil)
		b := clipOf(g2, -rate*t2, rate, 200, 64, nil)
		for k := range a.DX { // the camera was on one flight and then the other
			if float64(k)/60 >= t2-1 {
				a.DX[k], a.DY[k], a.Roll[k] = b.DX[k], b.DY[k], b.Roll[k]
			}
		}
		logs := []clipBox{logBox("a.bbl", g1, c+int64(rate*t1*1000), nil), logBox("b.bbl", g2, c+int64(rate*t2*1000), nil)}
		made, sum := (input{}).placeClip(clipInput{file: "v.mov", series: a}, logs)
		if len(made) != 2 || sum.Rate != rate || sum.RateBasis == BasisAssumed && rate != RateTrue {
			t.Fatalf("clock %v: %d placements, rate %v by %s", rate, len(made), sum.Rate, sum.RateBasis)
		}
		for _, p := range made {
			near(t, "the clip's start", p.StartMs, c, 12)
		}
	}
}
