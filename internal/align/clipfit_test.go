package align

import (
	"math"
	"slices"
	"testing"
)

var allAxes = [3]float64{120, 120, 150}

func TestTheOffsetOfAClipIsRecoveredAtEachClockRate(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 60, 1, allAxes)
	for _, rate := range []float64{RateNTSC, RateTrue} {
		const want = -25.2 // the clip starts 25.2 s before the log
		v := clipOf(g, want, rate, 120, 2, nil)
		f, err := fitClip(v, g, rate)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(f.offset-want) > 0.002 {
			t.Errorf("rate %.6f: offset %.4f, want %.4f", rate, f.offset, want)
		}
		if f.corr < 0.95 || f.corr-f.runnerUp < 0.3 {
			t.Errorf("rate %.6f: correlation %.3f, runner-up %.3f", rate, f.corr, f.runnerUp)
		}
		if f.overlapS < 59 || f.sigma <= 0 || f.sigma > 0.01 || f.residualPx > 0.3 {
			t.Errorf("rate %.6f: overlap %.1f s, sigma %.4f, residual %.2f px", rate, f.overlapS, f.sigma, f.residualPx)
		}
	}
}

func TestTheWrongClockRateFitsWorseOverALongLog(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 100, 3, allAxes)
	v := clipOf(g, -30, RateNTSC, 160, 4, nil)
	right, err1 := fitClip(v, g, RateNTSC)
	wrong, err2 := fitClip(v, g, RateTrue)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if right.corr < wrong.corr+0.01 {
		t.Errorf("the right rate fits at %.3f and the wrong one at %.3f", right.corr, wrong.corr)
	}
}

func TestAFitSurvivesStretchesOfNonsense(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 60, 5, allAxes)
	const want = -20.0
	// A crash and a burst of interference: 15 per cent of the log.
	v := clipOf(g, want, RateTrue, 100, 6, [][2]float64{{35, 40.4}, {60, 63.6}, {70, 75}})
	f, err := fitClip(v, g, RateTrue)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(f.offset-want) > 0.003 || f.corr < 0.85 {
		t.Errorf("offset %.4f, correlation %.3f", f.offset, f.corr)
	}
}

func TestAnAxisThatNeverMovedDoesNotStopTheFit(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 40, 7, [3]float64{0, 120, 150})
	const want = -12.5
	f, err := fitClip(clipOf(g, want, RateTrue, 70, 8, nil), g, RateTrue)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(f.offset-want) > 0.003 {
		t.Errorf("offset %.4f, want %.4f", f.offset, want)
	}
}

func TestAnotherFlightsGyroDoesNotFitAClip(t *testing.T) {
	t.Parallel()
	mine := synthGyro(t, 60, 11, allAxes)
	other := synthGyro(t, 60, 12, allAxes)
	v := clipOf(mine, -20, RateNTSC, 120, 13, nil)
	if tr := tryFit(v, logBox("mine.bbl", mine, 0, nil), RateNTSC); !tr.placed {
		t.Fatalf("the clip's own flight does not place it: %s", tr.why)
	}
	tr := tryFit(v, logBox("other.bbl", other, 0, nil), RateNTSC)
	if tr.placed {
		t.Errorf("another flight's gyro placed the clip: %.3f over %.3f", tr.fit.corr, tr.fit.runnerUp)
	}
	if !tr.ran || tr.why == "" {
		t.Errorf("a fit that does not place says nothing: %+v", tr)
	}
}

func TestALogOnlyPartlyUnderTheClipIsNotFitted(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 60, 15, allAxes)
	// The clip starts 30 s into the log and is 40 s long, so it covers at most
	// 40 of the log's 60 s, under the 80 per cent a fit needs.
	v := clipOf(g, 30, RateTrue, 40, 16, nil)
	if _, err := fitClip(v, g, RateTrue); err == nil {
		t.Error("a clip over two thirds of the log was fitted")
	}
}

func TestAShortLogIsNotTriedAndSaysWhy(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 12, 17, allAxes)
	v := clipOf(g, -5, RateTrue, 30, 18, nil)
	tr := tryFit(v, logBox("short.bbl", g, 0, nil), RateTrue)
	if tr.ran || tr.placed || tr.why == "" {
		t.Errorf("%+v", tr)
	}
}

func TestTheGyroIntegratesToTheAngleTurned(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 4, 19, [3]float64{0, 0, 0})
	// A log with its yaw held at 90 degrees a second turns 90 degrees a second.
	for i := range g.t {
		g.ang[2][i] = 90 * g.t[i]
	}
	if got := g.angle(2, 1.5) - g.angle(2, 0.5); math.Abs(got-90) > 1e-9 {
		t.Errorf("one second turned %v", got)
	}
	if g.angle(2, -3) != 0 || g.angle(2, 99) != g.ang[2][len(g.t)-1] {
		t.Error("times outside the log do not hold the nearest end")
	}
	c := cursor{g: g}
	for _, tm := range []float64{0.1, 0.9, 0.2, 3.5, 1.1} { // going back and forth is as good as a search
		if got, want := c.angle(2, tm), g.angle(2, tm); math.Abs(got-want) > 1e-12 {
			t.Errorf("cursor at %v: %v, want %v", tm, got, want)
		}
	}
}

func TestResamplingOntoRealTimeKeepsTheMotion(t *testing.T) {
	t.Parallel()
	g := synthGyro(t, 20, 21, allAxes)
	v := clipOf(g, 0, RateTrue, 15, 22, nil)
	same := onRealTime(v, RateTrue)
	for i := range v.DX {
		if math.Abs(same[0][i]-v.DX[i]) > 1e-9 {
			t.Fatalf("rate 1 changed sample %d: %v for %v", i, same[0][i], v.DX[i])
		}
	}
	slow := onRealTime(v, RateNTSC)
	var a, b float64
	for _, x := range v.DX {
		a += x
	}
	for _, x := range slow[0] {
		b += x
	}
	if len(slow[0]) != int(float64(v.Len())*RateNTSC) || math.Abs(a-b) > 0.05*math.Abs(a)+0.1 {
		t.Errorf("%d cells and a total of %v, for %d samples and %v", len(slow[0]), b, v.Len(), a)
	}
}

func TestTheKthSmallestIsTheSortedValueAtK(t *testing.T) {
	t.Parallel()
	x := []float64{5, 3, 9, 3, 1, 7, 7, 7, 0, 2, 8, 6, 4, 3}
	sorted := append([]float64(nil), x...)
	slices.Sort(sorted)
	for k := range x {
		if got := kthSmallest(slices.Clone(x), k); got != sorted[k] {
			t.Errorf("k=%d: %v, want %v", k, got, sorted[k])
		}
	}
	if kthSmallest([]float64{4}, 0) != 4 {
		t.Error("one value")
	}
}
