package align

import (
	"math"
	"sort"
)

// The search the legacy matcher used, kept so that the placements agree with
// the 12-12 ones: the blackbox first frame is taken to be the radio's first row
// and the fit looks within three seconds of that, in steps of 10 ms.
const (
	searchSpan = 3.0  // seconds either side
	searchStep = 0.01 // seconds
	// minOverlap is the fewest radio rows that may take part in one comparison.
	minOverlap = 10
	// stickMoves is the smallest standard deviation, in microseconds of pulse
	// width, at which a stick counts as moved over a log. The legacy matcher
	// took a throttle under 20 as held still, and the stick noise of a held
	// stick is a few microseconds.
	stickMoves = 20.0
)

// Every product that is added to something below is written float64(a*b). Go
// lets arm64 fuse a*b+c into one instruction that rounds once, and amd64 does
// not, so without the conversion the Mac and the amd64 CI round differently,
// and a score that ties or nearly ties can pick another shift. An explicit
// conversion forces the product to be rounded first, on every machine, which is
// also how numpy computed the legacy placements.

// interp is numpy's interp for one column: linear between samples and held at
// the ends. The queries must be sorted, which radio times are.
func interp(q []float64, t, v []float64) []float64 {
	out := make([]float64, len(q))
	j := 0
	for i, x := range q {
		switch {
		case x <= t[0]:
			out[i] = v[0]
			continue
		case x >= t[len(t)-1]:
			out[i] = v[len(v)-1]
			continue
		}
		for t[j+1] < x {
			j++
		}
		// Now t[j] < x <= t[j+1].
		f := (x - t[j]) / (t[j+1] - t[j])
		out[i] = v[j] + float64(f*(v[j+1]-v[j]))
	}
	return out
}

func mean(a []float64) float64 {
	var s float64
	for _, x := range a {
		s += x
	}
	return s / float64(len(a))
}

// std is the population standard deviation, as numpy's is.
func std(a []float64) float64 {
	if len(a) == 0 {
		return 0
	}
	m := mean(a)
	var s float64
	for _, x := range a {
		s += float64((x - m) * (x - m))
	}
	return math.Sqrt(s / float64(len(a)))
}

// corr is Pearson's correlation, NaN when either series is constant.
func corr(a, b []float64) float64 {
	if std(a) == 0 || std(b) == 0 {
		return math.NaN()
	}
	ma, mb := mean(a), mean(b)
	var sab, saa, sbb float64
	for i := range a {
		da, db := a[i]-ma, b[i]-mb
		sab += float64(da * db)
		saa += float64(da * da)
		sbb += float64(db * db)
	}
	return sab / math.Sqrt(saa*sbb)
}

// window returns the half-open range of the sorted times that fall in [lo, hi].
func window(t []float64, lo, hi float64) (int, int) {
	i := sort.SearchFloat64s(t, lo)
	j := sort.Search(len(t), func(k int) bool { return t[k] > hi })
	return i, max(i, j)
}

// The four sticks, in the order the report lists them.
const (
	roll = iota
	pitch
	yaw
	throttle
	axes
)

var axisNames = [axes]string{"roll", "pitch", "yaw", "throttle"}

// pair is one armed radio log and one blackbox log, with the sticks of both on
// the radio's scale: pulse widths in microseconds. The radio times are seconds
// since its first row and the blackbox times are seconds since the FC powered on.
type pair struct {
	rt  []float64
	rad [axes][]float64
	bt  []float64
	// bt0 is the blackbox's row zero, its first frame, which may come before
	// bt[0] when the first rows have a stick with no reading.
	bt0 float64
	bb  [axes][]float64 // rcCommand as the radio's channel would read it
	// moving says which sticks moved on both sides, so can tell the two clocks apart.
	moving [axes]bool
	// center is the shift around which search looks: zero for a radio log that
	// arms near its first row, or the armed window's start when a long blocked
	// prefix precedes the arm.
	center float64
}

// fit is one placement of the blackbox clock on the radio's.
type fit struct {
	// shift is the blackbox's first frame, in seconds after the radio's first row.
	shift float64
	// score is what the search maximised.
	score float64
	// overlap is the number of radio rows inside the blackbox log at this shift.
	overlap int
	// runnerUp is the score of the best other peak, more than 100 ms away, and
	// minus infinity when there is none.
	runnerUp float64
}

// span is the radio rows inside the blackbox log when its first frame is at
// shift: the half-open index range.
func (p *pair) span(shift float64) (int, int) {
	return window(p.rt, shift, shift+p.bt[len(p.bt)-1]-p.bt0)
}

// sample interpolates a blackbox column at the radio rows lo to hi.
func (p *pair) sample(axis, lo, hi int, shift float64) []float64 {
	q := make([]float64, hi-lo)
	for i := range q {
		q[i] = p.rt[lo+i] + p.bt0 - shift
	}
	return interp(q, p.bt, p.bb[axis])
}

// search tries every shift within three seconds of "first frame is first row"
// and keeps the best. A shift is scored on the given axes. The throttle is
// scored as the legacy matcher did, by correlation, or by mean absolute
// difference when one side is constant. The other sticks are scored by the mean
// correlation of those that move on both sides, since a stick that does not move
// says nothing. Of shifts that score the same it keeps the one nearest zero, so
// a tie never depends on the order of the search, and the fit stays at "first
// frame is first row" when the data cannot tell the shifts apart. The fit also
// carries the best other peak, more than peakSeparation from it, so the caller
// can tell a fit that stands out from one of several alike. It returns false
// when no shift has enough overlap to score.
func (p *pair) search(on []int) (fit, bool) {
	best := fit{score: math.Inf(-1), runnerUp: math.Inf(-1)}
	found := false
	steps := int(math.Round(2*searchSpan/searchStep)) + 1
	scores := make([]float64, steps)
	at := -1
	for i := range steps {
		scores[i] = math.NaN()
		d := p.center - searchSpan + float64(float64(i)*searchStep)
		lo, hi := p.span(d)
		if hi-lo < minOverlap {
			continue
		}
		score, ok := p.score(on, lo, hi, d)
		if !ok {
			continue
		}
		scores[i] = score
		if score > best.score || score == best.score && math.Abs(d-p.center) < math.Abs(best.shift-p.center) {
			best, found, at = fit{shift: d, score: score, overlap: hi - lo}, true, i
		}
	}
	if found {
		best.runnerUp = runnerUp(scores, at)
	}
	return best, found
}

// peakSeparation is how far, in steps of the search, another peak must be from
// the best to count as another candidate rather than the shoulder of the same.
const peakSeparation = 10 // 100 ms

// runnerUp is the highest local maximum of the scores more than peakSeparation
// steps from the best one, or minus infinity when there is none. A shift that
// could not be scored is NaN and is no peak.
func runnerUp(scores []float64, best int) float64 {
	out := math.Inf(-1)
	for i, s := range scores {
		if math.IsNaN(s) || abs(int64(i-best)) <= peakSeparation {
			continue
		}
		left := i == 0 || math.IsNaN(scores[i-1]) || s >= scores[i-1]
		right := i == len(scores)-1 || math.IsNaN(scores[i+1]) || s >= scores[i+1]
		if left && right {
			out = max(out, s)
		}
	}
	return out
}

func (p *pair) score(on []int, lo, hi int, d float64) (float64, bool) {
	if len(on) == 1 && on[0] == throttle {
		x := p.rad[throttle][lo:hi]
		y := p.sample(throttle, lo, hi, d)
		if c := corr(x, y); !math.IsNaN(c) {
			return c, true
		}
		var s float64
		for i := range x {
			s += math.Abs(x[i] - y[i])
		}
		return -s / float64(len(x)), true
	}
	var sum float64
	n := 0
	for _, a := range on {
		if !p.moving[a] {
			continue
		}
		c := corr(p.rad[a][lo:hi], p.sample(a, lo, hi, d))
		if !math.IsNaN(c) {
			sum += c
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// Agreement is how well one stick of the radio and the blackbox agree over the
// rows of the overlap.
type Agreement struct {
	Axis string `json:"axis"`
	// Corr is Pearson's correlation, null unless the radio stick moved.
	Corr *float64 `json:"correlation"`
	// Gain and OffsetUs are the least-squares line of the blackbox against the
	// radio, with no gain unless the radio stick moved. A stick that did not move
	// has the mean difference as its offset.
	Gain     *float64 `json:"gain"`
	OffsetUs float64  `json:"offset_us"`
	RMSUs    float64  `json:"rms_us"`
	MaxUs    float64  `json:"max_us"`
	// Moves says whether the radio stick moved during the overlap.
	Moves bool `json:"moves"`

	// corr and meanSq are the correlation and the mean squared difference before
	// rounding, for the placement's own evidence. corr is NaN for a stick the
	// radio moved and the blackbox did not, and zero for one the radio did not move.
	corr, meanSq float64
}

// check compares every stick at the fitted shift.
func (p *pair) check(f fit) []Agreement {
	lo, hi := p.span(f.shift)
	out := make([]Agreement, 0, axes)
	for _, a := range []int{roll, pitch, yaw, throttle} {
		x := p.rad[a][lo:hi]
		y := p.sample(a, lo, hi, f.shift)
		ag := Agreement{Axis: axisNames[a], Moves: std(x) >= stickMoves}
		// A stick that did not move has only noise to correlate and no line to fit.
		if c := corr(x, y); ag.Moves {
			ag.corr = c // NaN when the blackbox stick did not move
			if !math.IsNaN(c) {
				c = round(c, 4)
				ag.Corr = &c
			}
		}
		res := make([]float64, len(x))
		var sq, worst float64
		for i := range x {
			res[i] = y[i] - x[i]
			sq += float64(res[i] * res[i])
			worst = max(worst, math.Abs(res[i]))
		}
		if len(x) > 0 {
			ag.meanSq = sq / float64(len(x))
			ag.RMSUs = round(math.Sqrt(ag.meanSq), 1)
			ag.MaxUs = round(worst, 1)
		}
		if sx := std(x); ag.Moves {
			mx, my := mean(x), mean(y)
			var sxy float64
			for i := range x {
				sxy += float64((x[i] - mx) * (y[i] - my))
			}
			g := sxy / (sx * sx * float64(len(x)))
			ag.OffsetUs = round(my-float64(g*mx), 1)
			g = round(g, 4)
			ag.Gain = &g
		} else if len(x) > 0 {
			ag.OffsetUs = round(mean(res), 1)
		}
		out = append(out, ag)
	}
	return out
}
