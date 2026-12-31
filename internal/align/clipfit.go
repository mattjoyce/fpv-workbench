package align

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/mattjoyce/fpv-workbench/internal/dsp"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// The camera moves with the craft, so what the camera saw turn is what the gyro
// measured turn. A clip is fitted to a blackbox log by sliding one on the other
// until the turning in the pictures is best explained by the turning in the
// gyro. That is two steps: a coarse search over every shift that puts the two
// side by side, by FFT, to the nearest frame; and a fine search around its best,
// a millisecond at a time, in which the gyro is integrated over exactly the
// stretch of time each pair of frames covers.

const (
	// coarseSeparationS is how far from the best coarse shift a peak must be to
	// count as another peak. It is the width of one wiggle of the camera.
	coarseSeparationS = 1.0
	// coarsePeaks is how many of the best coarse shifts are fitted finely. The best
	// by the coarse score is not always the best fit, and the next best fit is what
	// a fit has to stand clear of.
	coarsePeaks = 4
	// gridSpanFrames is how far either side of a coarse shift the grid search goes,
	// in frames, and gridStepS its step. The coarse shift is good to half a frame.
	gridSpanFrames = 1.0
	gridStepS      = 0.004
	// refineSpanS is how far either side of the best grid point the fine search
	// goes, and fineStepS its step.
	refineSpanS = 0.008
	fineStepS   = 0.001
	// minOverlapFrac is how much of a log the clip must cover for a fit to be tried.
	// A fit over a small part of a log is a fit over a few seconds of motion, and
	// some stretch of any clip will resemble a few seconds of any log.
	minOverlapFrac = 0.8
)

// Two models of the clip's clock are tried. The clock is true, one second of the
// clip being one second of the log; or it is that of an NTSC recorder, which
// stamps its frames as if they came at 60 a second when the camera sends them at
// 60000/1001. Then the clip's clock runs a thousandth slow against the log's: a
// moment 200 seconds into the clip is 200 ms later in the log than the clip's
// clock says.
const (
	RateTrue = 1.0
	RateNTSC = 1.001
)

// gyroAxes are the blackbox columns the camera's turning is compared with, in
// the order roll, pitch and yaw.
var gyroAxes = [3]string{"gyro_roll", "gyro_pitch", "gyro_yaw"}

// gyro is a blackbox log's turning, integrated, so the angle turned between any
// two moments in the log is a difference of two lookups.
type gyro struct {
	t   []float64    // seconds since the log's first frame
	ang [3][]float64 // angle turned since then, in the gyro's unit times seconds
}

func newGyro(l traces.Log) (gyro, error) {
	tc, ok := l.Column("time_us")
	if !ok || len(tc.Data) < 2 {
		return gyro{}, errors.New("the log has no time column to integrate the gyro over")
	}
	g := gyro{t: make([]float64, len(tc.Data))}
	for i, v := range tc.Data {
		g.t[i] = float64(v-tc.Data[0]) / 1e6
	}
	for a, name := range gyroAxes {
		c, ok := l.Column(name)
		if !ok || len(c.Data) != len(tc.Data) {
			return gyro{}, fmt.Errorf("the log has no %s column", name)
		}
		scale := math.Pow10(c.Decimals)
		g.ang[a] = make([]float64, len(c.Data))
		for i := 1; i < len(c.Data); i++ {
			if c.Data[i] == traces.Missing || c.Data[i-1] == traces.Missing {
				g.ang[a][i] = g.ang[a][i-1]
				continue
			}
			// The trapezoid: the rate is read at a moment, not held over a step.
			mean := (float64(c.Data[i]) + float64(c.Data[i-1])) / 2 / scale
			g.ang[a][i] = g.ang[a][i-1] + float64(mean*(g.t[i]-g.t[i-1]))
		}
	}
	return g, nil
}

func (g gyro) duration() float64 { return g.t[len(g.t)-1] }

// angle is the angle turned about an axis by time t, by linear interpolation. A
// time outside the log holds the nearest end.
func (g gyro) angle(axis int, t float64) float64 {
	n := len(g.t)
	switch {
	case t <= 0:
		return 0
	case t >= g.t[n-1]:
		return g.ang[axis][n-1]
	}
	i, _ := slices.BinarySearch(g.t, t) // g.t[i-1] < t <= g.t[i]
	i = max(i, 1)
	f := (t - g.t[i-1]) / (g.t[i] - g.t[i-1])
	return g.ang[axis][i-1] + float64(f*(g.ang[axis][i]-g.ang[axis][i-1]))
}

// cursor reads angles for a run of rising times without a search each time.
type cursor struct {
	g gyro
	i int
}

func (c *cursor) angle(axis int, t float64) float64 {
	g := c.g
	n := len(g.t)
	switch {
	case t <= 0:
		return 0
	case t >= g.t[n-1]:
		return g.ang[axis][n-1]
	}
	for c.i > 1 && g.t[c.i-1] >= t {
		c.i--
	}
	for c.i < n-1 && g.t[c.i] < t {
		c.i++
	}
	i := max(c.i, 1)
	f := (t - g.t[i-1]) / (g.t[i] - g.t[i-1])
	return g.ang[axis][i-1] + float64(f*(g.ang[axis][i]-g.ang[axis][i-1]))
}

// clipFit is where a clip sits on a log, and how well.
type clipFit struct {
	// offset is the clip's start less the log's first frame, in seconds: the clip
	// shows the log's moment t at the clip's moment t - offset.
	offset float64
	// corr is the multiple correlation of the picture's motion with the gyro, from
	// 0 to 1, at that offset.
	corr float64
	// residualPx is the root mean square of what the gyro does not explain of the
	// picture's slide, in pixels of the analysis width for one frame.
	residualPx float64
	// motionPx is the standard deviation of the picture's slide over the samples the
	// fit kept, in the same pixels.
	motionPx float64
	// sigma is the one standard deviation of offset, in seconds, from how sharply
	// the fit peaks and how many independent samples it rests on.
	sigma float64
	// coarse is the coarse score of the place the fit was found at, and runnerUp the
	// correlation of the best fit in another place: one more than coarseSeparationS
	// from it, found by the coarse search among the best few.
	coarse, runnerUp float64
	// hasRunnerUp says a fit in another place was found. Without one the margin is
	// not known, which is not a margin of the whole correlation.
	hasRunnerUp bool
	// neff is how many independent samples the fit rests on.
	neff float64
	// blocks is the largest distance, in seconds, between the whole fit's offset and
	// the offset a quarter of the overlap gives alone. It is set for a fit that places
	// a clip.
	blocks float64
	// frames is how many samples of the clip were over the log.
	frames int
	// overlapS is how much of the log the clip covers, in seconds.
	overlapS float64
}

// errNoOverlap says the clip and the log cannot overlap enough to be compared.
var errNoOverlap = errors.New("the clip and the log are too short, or too different in length, to cover enough of each other")

// fitClip finds where a clip sits on a log.
func fitClip(v video.Series, g gyro, rate float64) (clipFit, error) {
	n := v.Len()
	fps := v.FPS()
	if n < 8 {
		return clipFit{}, errors.New("the clip is too short to fit")
	}
	need := minOverlapFrac * g.duration()
	peaks := coarseSearch(v, g, rate, need)
	if len(peaks) == 0 {
		return clipFit{}, errNoOverlap
	}
	// Each coarse peak is tried on a grid a few milliseconds apart across the
	// frame it was found in.
	type place struct {
		offset, r2 float64
		score      float64
	}
	span := gridSpanFrames / fps
	var places []place
	for _, p := range peaks {
		centre := p.shift / fps
		best := place{r2: math.Inf(-1), score: p.score}
		for o := centre - span; o <= centre+span+1e-9; o += gridStepS {
			if f := evalRate(v, g, o, rate, false); f.n > 0 && f.r2 > best.r2 {
				best.offset, best.r2 = o, f.r2
			}
		}
		if !math.IsInf(best.r2, -1) {
			places = append(places, best)
		}
	}
	if len(places) == 0 {
		return clipFit{}, errNoOverlap
	}
	slices.SortFunc(places, func(a, b place) int { return cmp.Compare(b.r2, a.r2) })
	fit, ok := refine(v, g, rate, places[0].offset)
	if !ok {
		return clipFit{}, errNoOverlap
	}
	fit.coarse = places[0].score
	// The runner-up is the best fit in a different place: more than the
	// separation from the best.
	for _, p := range places[1:] {
		if math.Abs(p.offset-fit.offset) > coarseSeparationS {
			fit.runnerUp, fit.hasRunnerUp = math.Sqrt(math.Max(0, p.r2)), true
			break
		}
	}
	return fit, nil
}

// coarsePeak is a shift, in frames, that the coarse search found worth a closer look.
type coarsePeak struct {
	shift float64
	score float64
}

// channels of the picture's motion, in the units each is measured in. They are
// compared one by one with the three axes of the gyro.
func channels(v video.Series) [3][]float64 { return [3][]float64{v.DX, v.DY, v.Roll} }

// cells is the angle turned about each axis in each of m frame-long cells of the
// log, starting at its first frame, with the mean taken out.
func (g gyro) cells(m int, fps float64) [3][]float64 {
	var gi [3][]float64
	for a := range gi {
		gi[a] = make([]float64, m)
		for j := range gi[a] {
			gi[a][j] = g.angle(a, float64(j+1)/fps) - g.angle(a, float64(j)/fps)
		}
		demean(gi[a])
	}
	return gi
}

// coarseSearch scores every whole-frame shift that gives an overlap of at least
// need seconds. The score of a shift is the sum of the squares of the
// correlations between each of the three picture motions and each of the three
// gyro axes over the overlap. A sum over all nine pairs needs no assumption
// about how the camera is mounted, and it ignores the sign of a correlation, so
// a camera mounted turned or tilted is found as well as one that is not.
func coarseSearch(v video.Series, g gyro, rate, needS float64) []coarsePeak {
	fps := v.FPS()
	m := int(g.duration() * fps) // whole frames of the log
	if m < 8 {
		return nil
	}
	gi := g.cells(m, fps)
	vd := onRealTime(v, rate)
	for c := range vd {
		demean(vd[c])
	}
	n := len(vd[0])
	size := dsp.NextPow2(n + m)
	plan := dsp.PlanFor(size)
	spec := func(x []float64) []complex128 {
		buf := make([]complex128, size)
		for i, f := range x {
			buf[i] = complex(f, 0)
		}
		plan.Transform(buf, false)
		return buf
	}
	var fv, fg [3][]complex128
	for i := 0; i < 3; i++ {
		fv[i], fg[i] = spec(vd[i]), spec(gi[i])
	}
	// Prefix sums of squares, for the energy of the overlap at each shift.
	prefix := func(x []float64) []float64 {
		p := make([]float64, len(x)+1)
		for i, f := range x {
			p[i+1] = p[i] + float64(f*f)
		}
		return p
	}
	var pv, pg [3][]float64
	for i := 0; i < 3; i++ {
		pv[i], pg[i] = prefix(vd[i]), prefix(gi[i])
	}
	minLen := int(needS * fps)
	lo, hi := -(n - 1), m-1 // shift L: video sample k sits over log cell k+L
	scores := make([]float64, hi-lo+1)
	buf := make([]complex128, size)
	for c := 0; c < 3; c++ {
		for a := 0; a < 3; a++ {
			for i := range buf {
				buf[i] = dsp.Mul(cmplxConj(fv[c][i]), fg[a][i])
			}
			plan.Transform(buf, true)
			for L := lo; L <= hi; L++ {
				k0, k1 := max(0, -L), min(n, m-L) // overlap is k in [k0, k1)
				if k1-k0 < minLen {
					continue
				}
				ev := pv[c][k1] - pv[c][k0]
				eg := pg[a][k1+L] - pg[a][k0+L]
				r := real(buf[(L+size)%size])
				scores[L-lo] += float64(r*r) / (float64(ev*eg) + 1e-12)
			}
		}
	}
	return bestPeaks(scores, lo, int(coarseSeparationS*fps))
}

// bestPeaks takes the best few scores, each at least sep from those before it,
// as shifts: score i is the shift lo+i. It clears scores as it goes.
func bestPeaks(scores []float64, lo, sep int) []coarsePeak {
	var peaks []coarsePeak
	for len(peaks) < coarsePeaks {
		bi := -1
		for i, sc := range scores {
			if sc > 0 && (bi < 0 || sc > scores[bi]) {
				bi = i
			}
		}
		if bi < 0 {
			break
		}
		peaks = append(peaks, coarsePeak{shift: float64(bi + lo), score: scores[bi]})
		for i := max(0, bi-sep); i <= min(len(scores)-1, bi+sep); i++ {
			scores[i] = 0
		}
	}
	return peaks
}

// onRealTime resamples the picture's motion onto cells of one frame period of
// the log's own clock, starting at the clip's first frame. At a rate other than 1
// the clip's frames are not a frame period of real time apart, so a cell takes
// the motion of the stretch of clip that fills it, by interpolating the running
// total of the motion.
func onRealTime(v video.Series, rate float64) [3][]float64 {
	vi := channels(v)
	n := v.Len()
	cells := int(float64(n) * rate)
	var out [3][]float64
	for c := range out {
		cum := make([]float64, n+1)
		for i, x := range vi[c] {
			cum[i+1] = cum[i] + x
		}
		at := func(u float64) float64 { // the running total at fractional sample u
			i := int(u)
			if i >= n {
				return cum[n]
			}
			return cum[i] + float64((u-float64(i))*(cum[i+1]-cum[i]))
		}
		out[c] = make([]float64, cells)
		for j := range out[c] {
			out[c][j] = at(float64(j+1)/rate) - at(float64(j)/rate)
		}
	}
	return out
}

func cmplxConj(c complex128) complex128 { return complex(real(c), -imag(c)) }

func demean(x []float64) {
	var s float64
	for _, f := range x {
		s += f
	}
	s /= float64(len(x))
	for i := range x {
		x[i] -= s
	}
}

// refine fits the clip to the log within a few milliseconds of an offset, a
// millisecond at a time, and refines the best by a parabola through its
// neighbours.
func refine(v video.Series, g gyro, rate, centre float64) (clipFit, bool) {
	span := refineSpanS
	steps := int(math.Round(2 * span / fineStepS))
	scores := make([]float64, steps+1)
	var fits []fineFit
	for i := range scores {
		f := evalRate(v, g, centre-span+float64(float64(i)*fineStepS), rate, false)
		fits = append(fits, f)
		scores[i] = f.r2
	}
	bi := 0
	for i, s := range scores {
		if s > scores[bi] {
			bi = i
		}
	}
	if fits[bi].n == 0 {
		return clipFit{}, false
	}
	off := centre - span + float64(float64(bi)*fineStepS)
	if bi > 0 && bi < len(scores)-1 {
		off += float64(fineStepS * subpixelOffset(scores[bi-1], scores[bi], scores[bi+1]))
	}
	best := evalRate(v, g, off, rate, true)
	if best.n == 0 {
		return clipFit{}, false
	}
	out := clipFit{neff: best.neff, offset: off, corr: math.Sqrt(math.Max(0, best.r2)), residualPx: best.residualPx, motionPx: best.motionPx, frames: best.over, overlapS: float64(best.over) * rate / v.FPS()}
	// Sharpness of the peak. The score is the share of the picture's motion left
	// unexplained, 1 - R2, near its smallest; across the search it is a parabola
	// c2*(o-off)^2 + (1-R2best). A one standard deviation shift is one that makes
	// the log of the unexplained share rise by 1/neff.
	c2 := curvature(scores, fineStepS, bi)
	if c2 > 0 && best.r2 < 1 {
		kappa := c2 / (1 - best.r2)
		out.sigma = 1 / math.Sqrt(kappa*math.Max(best.neff, 1))
	} else {
		out.sigma = span // no peak to speak of: as uncertain as the search is wide
	}
	return out, true
}

// subpixelOffset is the offset, in steps, of the top of a parabola through three
// scores, within half a step either way.
func subpixelOffset(l, c, r float64) float64 {
	d := l - 2*c + r
	if d >= 0 {
		return 0
	}
	return math.Max(-0.5, math.Min(0.5, 0.5*(l-r)/d))
}

// curvature is how fast a score falls away from its top at index bi, as the
// second-order coefficient of a parabola over a window of a few steps either
// side, in score per second squared. It is positive for a peak.
func curvature(scores []float64, step float64, bi int) float64 {
	const half = 8
	lo, hi := max(0, bi-half), min(len(scores)-1, bi+half)
	if hi-lo < 4 {
		return 0
	}
	// Least squares of s = a + b x + c x^2 over x = index offsets in seconds.
	var sx, sx2, sx3, sx4, sy, sxy, sx2y, cnt float64
	for i := lo; i <= hi; i++ {
		x := float64(i-bi) * step
		y := scores[i]
		sx += x
		sx2 += float64(x * x)
		sx3 += float64(float64(x*x) * x)
		sx4 += float64(float64(x*x) * float64(x*x))
		sy += y
		sxy += float64(x * y)
		sx2y += float64(float64(x*x) * y)
		cnt++
	}
	// Solve the 3x3 normal equations by Cramer's rule.
	det := cnt*(sx2*sx4-sx3*sx3) - sx*(sx*sx4-sx3*sx2) + sx2*(sx*sx3-sx2*sx2)
	if det == 0 {
		return 0
	}
	c2 := (cnt*(sx2*sx2y-sxy*sx3) - sx*(sx*sx2y-sxy*sx2) + sy*(sx*sx3-sx2*sx2)) / det
	return -c2
}

// fineFit is the fit of the picture's motion to the gyro at one offset.
type fineFit struct {
	r2         float64
	residualPx float64
	motionPx   float64
	neff       float64
	n          int // samples the share was read over
	over       int // samples of the clip that were over the log
}

// regressors per sample: the three gyro axes, a sign that alternates from frame to
// frame (the two fields of an interlaced picture sit half a line apart, so the
// picture appears to slide up and down by a fixed amount between frames), and a
// constant.
const nreg = 5

// trimFrac is the share of the samples dropped, the worst fitting, before the
// share of the picture's motion the gyro explains is read. A crash, a hit on the
// ground or a burst of interference makes the picture move in ways the gyro never
// felt, and a few seconds of that would otherwise outweigh minutes that agree. A
// fixed share is dropped at every offset, so a wrong offset cannot do better by
// finding more to throw away.
const trimFrac = 0.2

// evalRate fits each of the picture's three motions to the gyro's angle turned
// over the same stretch of time, at one offset, by least squares with every
// axis, so how the camera is mounted is part of the fit and not assumed. It
// returns the share of the picture's motion the gyro explains, averaged over the
// three motions after each is scaled to unit variance, so that none of them
// counts for more because of its units. The worst-fitting share, trimFrac, of
// the samples is left out of the second fit, which is the one reported. With
// keep set it also works out what is left over, for the residual and the number
// of independent samples.
func evalRate(v video.Series, g gyro, offset, rate float64, keep bool) fineFit {
	return evalSpan(v, g, offset, rate, 0, v.Len(), keep)
}

// evalSpan is evalRate over the samples k0 to k1 of the clip alone.
func evalSpan(v video.Series, g gyro, offset, rate float64, k0, k1 int, keep bool) fineFit {
	xs, ks := regressors(v, g, offset, rate, k0, k1)
	m := len(xs)
	if m < 8 {
		return fineFit{}
	}
	vi := channels(v)
	var ys [3][]float64
	for c := range ys {
		ys[c] = make([]float64, m)
		for i, k := range ks {
			ys[c][i] = vi[c][k]
		}
	}
	all := make([]int, m)
	for i := range all {
		all[i] = i
	}
	first, ok := lsFit(xs, ys, all)
	if !ok {
		return fineFit{}
	}
	kept := bestFitting(first, len(xs))
	second, ok := lsFit(xs, ys, kept)
	if !ok {
		return fineFit{}
	}
	var rss, tss float64
	for c := range ys {
		if second.variance[c] == 0 {
			continue
		}
		rss += second.rss[c] / second.variance[c]
		tss += float64(len(kept))
	}
	if tss == 0 {
		return fineFit{}
	}
	out := fineFit{r2: 1 - rss/tss, n: len(kept), over: m}
	if keep {
		var ssx float64
		for c := 0; c < 2; c++ {
			ssx += second.rss[c]
		}
		out.residualPx = math.Sqrt(ssx / float64(2*len(kept)))
		out.motionPx = math.Sqrt((second.variance[0] + second.variance[1]) / 2)
		var left [3][]float64
		for c := range left {
			for _, i := range kept {
				if second.resid[c] != nil {
					left[c] = append(left[c], second.resid[c][i])
				}
			}
		}
		out.neff = effectiveN(left)
	}
	return out
}

// bestFitting keeps the best fitting (1-trimFrac) of m samples, by the sum over
// the three motions of the squared residual in units of that motion's own
// spread, as indexes in order.
func bestFitting(first lsResult, m int) []int {
	cost := make([]float64, m)
	for c := range first.resid {
		if first.variance[c] == 0 {
			continue
		}
		for i := range cost {
			e := first.resid[c][i]
			cost[i] += float64(e*e) / first.variance[c]
		}
	}
	// The cut is the cost below which the best of the samples lie.
	nKeep := max(8, int(float64(m)*(1-trimFrac)))
	cut := kthSmallest(slices.Clone(cost), nKeep-1)
	kept := make([]int, 0, nKeep)
	for i, c := range cost {
		if c < cut && len(kept) < nKeep {
			kept = append(kept, i)
		}
	}
	// Samples exactly at the cut fill what is left, in order, so a tie never makes
	// the set bigger than asked.
	for i, c := range cost {
		if c == cut && len(kept) < nKeep {
			kept = append(kept, i)
		}
	}
	slices.Sort(kept)
	return kept
}

// kthSmallest is the k-th smallest of x, counting from zero, by quickselect. It
// reorders x.
func kthSmallest(x []float64, k int) float64 {
	lo, hi := 0, len(x)-1
	for lo < hi {
		pivot := x[(lo+hi)/2]
		i, j := lo, hi
		for i <= j {
			for x[i] < pivot {
				i++
			}
			for x[j] > pivot {
				j--
			}
			if i <= j {
				x[i], x[j] = x[j], x[i]
				i++
				j--
			}
		}
		switch {
		case k <= j:
			hi = j
		case k >= i:
			lo = i
		default:
			return x[k]
		}
	}
	return x[k]
}

// regressors are what each sample k0 to k1 of the clip over the log is fitted to,
// at an offset and clock rate: the angle the gyro turned over the stretch of time
// the frame pair covers, about each axis, the alternating sign and a constant. ks
// are the samples that were over the log.
func regressors(v video.Series, g gyro, offset, rate float64, k0, k1 int) (xs [][nreg]float64, ks []int) {
	fps := v.FPS()
	cur := cursor{g: g}
	for k := k0; k < k1; k++ {
		ta := float64(rate*float64(v.Time[k])/1e6) + offset
		tb := ta + rate/fps
		if ta < 0 || tb > g.duration() {
			continue
		}
		var x [nreg]float64
		for a := 0; a < 3; a++ {
			x[a] = cur.angle(a, tb) - cur.angle(a, ta)
		}
		x[3] = float64(1 - 2*(k&1))
		x[4] = 1
		xs = append(xs, x)
		ks = append(ks, k)
	}
	return xs, ks
}

// lsResult is a least squares fit of the three motions to the regressors over a
// set of samples.
type lsResult struct {
	// variance is each motion's variance over the samples, and rss the sum of its
	// squared residuals. resid are the residuals of the samples, in order.
	variance, rss [3]float64
	resid         [3][]float64
}

// lsFit fits each of ys to xs over the samples at idx. The residuals are those
// of the samples at idx for the fit, and of every sample when idx is all of them.
func lsFit(xs [][nreg]float64, ys [3][]float64, idx []int) (lsResult, bool) {
	var xtx [nreg][nreg]float64
	for _, i := range idx {
		x := xs[i]
		for r := 0; r < nreg; r++ {
			for c := r; c < nreg; c++ {
				xtx[r][c] += float64(x[r] * x[c])
			}
		}
	}
	for r := 0; r < nreg; r++ {
		for c := 0; c < r; c++ {
			xtx[r][c] = xtx[c][r]
		}
	}
	// A whisker of ridge keeps the system solvable when a gyro axis never moved in
	// the log, which fits that axis nothing and the rest as before.
	var trace float64
	for r := 0; r < nreg; r++ {
		trace += xtx[r][r]
	}
	for r := 0; r < nreg; r++ {
		xtx[r][r] += 1e-9*trace/nreg + 1e-12
	}
	var res lsResult
	for c := range ys {
		sample := make([]float64, len(idx))
		for j, i := range idx {
			sample[j] = ys[c][i]
		}
		_, res.variance[c] = meanVar(sample)
		if res.variance[c] == 0 {
			continue
		}
		var xty [nreg]float64
		for _, i := range idx {
			for r := 0; r < nreg; r++ {
				xty[r] += float64(xs[i][r] * ys[c][i])
			}
		}
		beta, ok := solve(xtx, xty)
		if !ok {
			return lsResult{}, false
		}
		res.resid[c] = make([]float64, len(ys[c]))
		for i := range ys[c] {
			var pred float64
			for r := 0; r < nreg; r++ {
				pred += float64(beta[r] * xs[i][r])
			}
			res.resid[c][i] = ys[c][i] - pred
		}
		for _, i := range idx {
			res.rss[c] += float64(res.resid[c][i] * res.resid[c][i])
		}
	}
	return res, true
}

func meanVar(x []float64) (mean, variance float64) {
	for _, f := range x {
		mean += f
	}
	mean /= float64(len(x))
	for _, f := range x {
		variance += float64((f - mean) * (f - mean))
	}
	return mean, variance / float64(len(x))
}

// effectiveN is how many independent samples a run of residuals is worth. A
// residual that wanders slowly says less than white noise of the same length: the
// count is the length over one plus twice the sum of the autocorrelation, read as
// far as it stays positive. It is taken over the three motions together.
func effectiveN(resid [3][]float64) float64 {
	var total, count float64
	for _, e := range resid {
		if len(e) < 16 {
			continue
		}
		var var0 float64
		for _, f := range e {
			var0 += float64(f * f)
		}
		if var0 == 0 {
			continue
		}
		sum := 0.0
		for lag := 1; lag < len(e)/4; lag++ {
			var s float64
			for i := lag; i < len(e); i++ {
				s += float64(e[i] * e[i-lag])
			}
			rho := s / var0
			if rho <= 0 {
				break
			}
			sum += rho
		}
		total += float64(len(e)) / (1 + 2*sum)
		count++
	}
	if count == 0 {
		return 1
	}
	return total / count
}

// solve solves a small symmetric system by Gaussian elimination with pivoting.
func solve(a [nreg][nreg]float64, b [nreg]float64) ([nreg]float64, bool) {
	var x [nreg]float64
	for col := 0; col < nreg; col++ {
		piv := col
		for r := col + 1; r < nreg; r++ {
			if math.Abs(a[r][col]) > math.Abs(a[piv][col]) {
				piv = r
			}
		}
		if math.Abs(a[piv][col]) < 1e-12 {
			return x, false
		}
		a[col], a[piv] = a[piv], a[col]
		b[col], b[piv] = b[piv], b[col]
		for r := col + 1; r < nreg; r++ {
			f := a[r][col] / a[col][col]
			for c := col; c < nreg; c++ {
				a[r][c] -= float64(f * a[col][c])
			}
			b[r] -= float64(f * b[col])
		}
	}
	for r := nreg - 1; r >= 0; r-- {
		s := b[r]
		for c := r + 1; c < nreg; c++ {
			s -= float64(a[r][c] * x[c])
		}
		x[r] = s / a[r][r]
	}
	return x, true
}

// blockCount is the number of stretches a fit is split into to see how well they
// agree with each other, and blockSpanS how far either side of the whole fit's
// offset each is searched.
const (
	blockCount     = 4
	blockSpanS     = 0.06
	blockStepS     = 0.003
	minBlockFrames = 150
)

// blockDeviation is the largest distance of the offset a stretch of the clip
// gives from the whole fit's offset, in seconds. The log's overlap with the clip
// is cut into blockCount stretches of equal length, and each is fitted on its own
// near the whole's offset. The stretches share nothing but the offset they fit,
// so how far they disagree says how far a placement is from being a single
// number, in a way that no assumption about the noise does. A stretch too short to
// say anything is left out, and none left is no deviation.
func blockDeviation(v video.Series, g gyro, rate, offset float64) float64 {
	fps := v.FPS()
	// The samples of the clip over the log: those whose time in the log is inside it.
	k0 := int(math.Ceil(-offset / rate * fps))
	k1 := int(math.Floor((g.duration() - offset) / rate * fps))
	k0, k1 = max(k0, 0), min(k1, v.Len())
	if k1-k0 < blockCount*minBlockFrames {
		return 0
	}
	var worst float64
	for b := 0; b < blockCount; b++ {
		lo, hi := k0+b*(k1-k0)/blockCount, k0+(b+1)*(k1-k0)/blockCount
		bestR, bestO := math.Inf(-1), offset
		for o := offset - blockSpanS; o <= offset+blockSpanS+1e-9; o += blockStepS {
			if f := evalSpan(v, g, o, rate, lo, hi, false); f.n > 0 && f.r2 > bestR {
				bestR, bestO = f.r2, o
			}
		}
		worst = math.Max(worst, math.Abs(bestO-offset))
	}
	return worst
}
