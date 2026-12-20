package align

import (
	"cmp"
	"context"
	"errors"
	"math"
	"runtime"
	"slices"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

// The sound of a craft is its motors. A motor turning f times a second makes
// a tone at f and at multiples of f, the blade pass among them, and the blackbox
// logs each motor's eRPM many times a second, so what the recording should hold
// at any moment is a comb of lines, and it holds it at the moment the log says
// and at no other. A recording is placed by sliding the comb along it until it
// lies on the lines. This file is that fit, as a function of two values: the
// recording's spectrum, which knows nothing of the craft, and each log's
// rotation, which knows nothing of audio.

// The shape of the search. The spectrum is whitened (what is steady in a bin
// over the whole recording is taken out, then what is steady across a frame's
// nearby bins), and a comb's score at a shift is the mean whitened level at its
// lines, the best bin within a tolerance for the Doppler shift of a craft that
// moves.
const (
	// nHarmonics is how many multiples of a motor's rotation are scored.
	nHarmonics = 12
	// minRotHz is the least rotation counted: below it a motor is stopped, or
	// the log does not know its speed.
	minRotHz = 30.0
	// minOverlapS is the least armed flight a shift must leave inside the
	// recording to be tried. Over less, the score of a shift is the mean of too
	// few lines to be told from chance.
	minOverlapS = 30.0
	// minLogOverlapS is the least of one log inside the recording for that log
	// to be fitted on its own.
	minLogOverlapS = 10.0
	// coarseTargetS is the step of the coarse search, kept to a whole number of
	// spectrum frames.
	coarseTargetS = 0.1
	// toneFineStepS is the step of the fine search, on the full-rate spectrum.
	toneFineStepS = 0.005
	// fineHalfS is how far either side of a coarse peak the fine search goes.
	fineHalfS = 0.3
	// logHalfS is how far either side of the session's fit a log is fitted on
	// its own, and localHalfS the half-width of the stretch of coarse shifts
	// that gives that fit its score and margin.
	logHalfS   = 1.0
	localHalfS = 60.0
	// separationS is how far apart two peaks must be to be two.
	separationS = 2.0
	// candidates is how many of the best coarse peaks are fitted finely.
	candidates = 4
	// whitenHalf is the half-width, in bins, of the running mean that takes the
	// level of a stretch of a frame out of it: 17 bins is 100 Hz.
	whitenHalf = 17
	// minBin is the lowest bin a line is looked for in.
	minBin = 3
	// weightedZ is how far a multiple's own score must stand above its curve at
	// the best shift to carry weight in the fit.
	weightedZ = 3.0
	// poolTol is the Doppler tolerance as a fraction of the line's frequency, and
	// minTolBins the least tolerance in bins. The coarse and the fine search use
	// the same, so that a fine score is read against the coarse curve's median.
	poolTol    = 0.01
	minTolBins = 1
	// audibleDB is how far above the curve's median a frame's mean level must
	// stand for the predicted tone to count as heard in it.
	audibleDB = 6.0
	// chunkK is the number of shifts one task of the coarse search takes. Tasks
	// are cut to this size whatever the machine, so the sums are added in the
	// same order everywhere.
	chunkK = 256
)

// toneLog is a blackbox log as the fit reads it: where the radio clock has its
// first frame, and each motor's rotation in hertz on a regular grid from it.
type toneLog struct {
	key     boxKey
	startMs int64
	durS    float64
	// rot is each motor's rotation at every rotStepS from the first frame, zero
	// where the motor is stopped or its speed is not known.
	rot [4][]float32
}

// rotStepS is the spacing of a log's rotation grid.
const rotStepS = 0.005

// rotAt is motor m's rotation at tau seconds after the log's first frame, by
// linear interpolation, and zero outside the log.
func (l *toneLog) rotAt(m int, tau float64) float64 {
	if tau < 0 || tau > l.durS {
		return 0
	}
	x := tau / rotStepS
	i := int(x)
	r := l.rot[m]
	if i+1 >= len(r) {
		return float64(r[len(r)-1])
	}
	f := x - float64(i)
	a, b := float64(r[i]), float64(r[i+1])
	if a == 0 || b == 0 {
		// A motor that is stopped at either side has no line between them.
		return 0
	}
	return a + (b-a)*f
}

// prepared is a spectrum with what the whitening needs: the median of each bin
// over the recording, in bytes.
type prepared struct {
	spectrum.File
	med []uint8
}

func prepare(f spectrum.File) *prepared {
	p := &prepared{File: f, med: make([]uint8, f.Bins)}
	if f.Frames == 0 {
		return p
	}
	hist := make([][256]int32, f.Bins)
	for j := 0; j < f.Frames; j++ {
		for b, v := range f.Frame(j) {
			hist[b][v]++
		}
	}
	half := int32(min((f.Frames+1)/2, math.MaxInt32)) //nolint:gosec,nolintlint // bounded above
	for b := range hist {
		var cum int32
		for v := 0; v < 256; v++ {
			cum += hist[b][v]
			if cum >= half {
				p.med[b] = uint8(v) //nolint:gosec,nolintlint // v < 256
				break
			}
		}
	}
	return p
}

// whitener holds the scratch one frame's whitening needs. One belongs to one
// goroutine.
type whitener struct {
	p     *prepared
	pad   []float64
	cum   []float64
	dq    []int
	tolLo []int32
	tolHi []int32
}

func newWhitener(p *prepared, tolFrac float64) *whitener {
	w := &whitener{p: p, pad: make([]float64, p.Bins+2*whitenHalf), cum: make([]float64, p.Bins+2*whitenHalf+1),
		dq: make([]int, p.Bins), tolLo: make([]int32, p.Bins), tolHi: make([]int32, p.Bins)}
	for b := 0; b < p.Bins; b++ {
		tol := max(minTolBins, int(math.Ceil(tolFrac*float64(b))))
		w.tolLo[b], w.tolHi[b] = int32(max(0, b-tol)), int32(min(p.Bins-1, b+tol)) //nolint:gosec,nolintlint // a bin index
	}
	return w
}

// whiten writes frame j as decibels above the bin's median over the recording,
// less the running mean across the nearby bins of that frame. A frame the
// spectrum does not hold is zero.
func (w *whitener) whiten(j int, dst []float32) {
	if j < 0 || j >= w.p.Frames {
		clear(dst)
		return
	}
	fr := w.p.Frame(j)
	n := w.p.Bins
	for b := 0; b < n; b++ {
		w.pad[whitenHalf+b] = float64(int(fr[b])-int(w.p.med[b])) * spectrum.StepDB
	}
	for i := 0; i < whitenHalf; i++ {
		w.pad[i] = w.pad[whitenHalf]
		w.pad[whitenHalf+n+i] = w.pad[whitenHalf+n-1]
	}
	w.cum[0] = 0
	for i, v := range w.pad {
		w.cum[i+1] = w.cum[i] + v
	}
	span := float64(2*whitenHalf + 1)
	for b := 0; b < n; b++ {
		mean := (w.cum[b+2*whitenHalf+1] - w.cum[b]) / span
		dst[b] = float32(w.pad[whitenHalf+b] - mean)
	}
}

// pool replaces each bin of x, in place, by the greatest level within its
// tolerance of it, with a window that grows with the bin. The window's two ends
// only move up, so a queue of candidates does it in one pass.
func (w *whitener) pool(x []float32) {
	n := len(x)
	src := make([]float32, n)
	copy(src, x)
	dq := w.dq[:0]
	next := 0
	for b := 0; b < n; b++ {
		for next <= int(w.tolHi[b]) {
			for len(dq) > 0 && src[dq[len(dq)-1]] <= src[next] {
				dq = dq[:len(dq)-1]
			}
			dq = append(dq, next)
			next++
		}
		for dq[0] < int(w.tolLo[b]) {
			dq = dq[1:]
		}
		x[b] = src[dq[0]]
	}
}

// decimation is how many spectrum frames make one step of the coarse search.
func decimation(h spectrum.Header) int { return max(1, int(math.Round(coarseTargetS/h.StepS()))) }

// toneMatrix is the pooled, whitened spectrum of every decimation-th frame,
// stored by bin so that the search reads a bin's level over time in one run. It
// is what a lookup of one line in one frame is made from.
func toneMatrix(ctx context.Context, p *prepared, decim int) ([][]float32, error) {
	nf := (p.Frames + decim - 1) / decim
	mt := make([][]float32, p.Bins)
	for b := range mt {
		mt[b] = make([]float32, nf)
	}
	const chunk = 512
	err := parallel(ctx, (nf+chunk-1)/chunk, func(ci int) {
		w := newWhitener(p, poolTol)
		row := make([]float32, p.Bins)
		for i := ci * chunk; i < min(nf, (ci+1)*chunk); i++ {
			w.whiten(i*decim, row)
			w.pool(row)
			for b, v := range row {
				mt[b][i] = v
			}
		}
	})
	return mt, err
}

// parallel runs fn for each of n tasks, side by side, and returns the context's
// error if it ended before they were all started or while they ran. Each task
// writes only its own part of what it fills, and the tasks are cut by the caller
// to a size that does not depend on the machine, so the sums come out the same
// everywhere.
func parallel(ctx context.Context, n int, fn func(i int)) error {
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if ctx.Err() == nil {
				fn(i)
			}
		}()
	}
	wg.Wait()
	return ctx.Err()
}

// lagCurves are the sums of a comb's lines over every shift tried, by multiple,
// and what each shift leaves of the logs inside the recording.
type lagCurves struct {
	s0Ms int64
	k    int
	step float64
	sum  [nHarmonics][]float64
	cnt  [nHarmonics][]int32
	// ovl is the seconds of armed flight inside the recording at each shift.
	ovl []float64
}

// predTable is where one log's lines fall in the coarse spectrum: the bin of
// each multiple of each motor at each step of the coarse grid, or -1.
type predTable struct {
	n0   int
	bins [4][nHarmonics][]int16
}

// toneCoarse scores every shift from s0Ms in steps of one coarse step, k of
// them, against every log given. The sum of each multiple's lines is kept by
// itself so that the weights can be fitted from them afterwards.
func toneCoarse(ctx context.Context, mt [][]float32, h spectrum.Header, logs []*toneLog, s0Ms int64, k int, use [nHarmonics]bool) (*lagCurves, error) {
	step := float64(decimation(h)) * h.StepS()
	c := &lagCurves{s0Ms: s0Ms, k: k, step: step, ovl: make([]float64, k)}
	for hh := range c.sum {
		c.sum[hh] = make([]float64, k)
		c.cnt[hh] = make([]int32, k)
	}
	tables := make([]predTable, len(logs))
	for li, l := range logs {
		tables[li] = predict(l, h, step, h.FrameTime(0), s0Ms)
	}
	for ki := range c.ovl {
		s := float64(s0Ms) + step*1000*float64(ki)
		for _, l := range logs {
			d := (s - float64(l.startMs)) / 1000
			c.ovl[ki] += max(0, min(l.durS, d+h.DurationS())-max(0, d))
		}
	}
	err := parallel(ctx, (k+chunkK-1)/chunkK, func(ci int) {
		c.accumulate(mt, tables, use, ci*chunkK, min(k, (ci+1)*chunkK))
	})
	return c, err
}

// accumulate adds the lines of every log, motor and multiple to the sums of the
// shifts lo to hi. It writes only to those shifts.
func (c *lagCurves) accumulate(mt [][]float32, tables []predTable, use [nHarmonics]bool, lo, hi int) {
	nf := len(mt[0])
	diff := make([]int32, hi-lo+1)
	for hh := 0; hh < nHarmonics; hh++ {
		if !use[hh] {
			continue
		}
		clear(diff)
		sum := c.sum[hh]
		for li := range tables {
			t := &tables[li]
			for m := 0; m < 4; m++ {
				for off, b := range t.bins[m][hh] {
					n := t.n0 + off
					klo, khi := max(lo, n-nf+1), min(hi-1, n)
					if b < 0 || klo > khi {
						continue
					}
					col := mt[b]
					for ki := klo; ki <= khi; ki++ {
						sum[ki] += float64(col[n-ki])
					}
					diff[klo-lo]++
					diff[khi+1-lo]--
				}
			}
		}
		var run int32
		for i := lo; i < hi; i++ {
			run += diff[i-lo]
			c.cnt[hh][i] = run
		}
	}
}

// predict is a log's lines at the steps of the coarse grid. The grid's phase is
// fixed by where the search starts, so the recording's frame i at shift ki meets
// the log's step ki+i, whole.
func predict(l *toneLog, h spectrum.Header, step, x0 float64, s0Ms int64) predTable {
	cL := float64(s0Ms-l.startMs)/1000 + x0
	n0 := max(0, int(math.Ceil(-cL/step)))
	n1 := int(math.Floor((l.durS - cL) / step))
	t := predTable{n0: n0}
	if n1 < n0 {
		return t
	}
	cnt := n1 - n0 + 1
	for m := range t.bins {
		for hh := range t.bins[m] {
			t.bins[m][hh] = make([]int16, cnt)
		}
	}
	for off := 0; off < cnt; off++ {
		tau := cL + step*float64(n0+off)
		for m := 0; m < 4; m++ {
			f := l.rotAt(m, tau)
			for hh := 0; hh < nHarmonics; hh++ {
				t.bins[m][hh][off] = lineBin(f, hh+1, h.BinHz, h.Bins)
			}
		}
	}
	return t
}

// lineBin is the bin of the mult-th multiple of a rotation, or -1 when the motor
// is stopped or the line is out of the band.
func lineBin(rot float64, mult int, binHz float64, bins int) int16 {
	if rot < minRotHz {
		return -1
	}
	b := int(math.Round(rot * float64(mult) / binHz))
	if b < minBin || b >= bins {
		return -1
	}
	return int16(b) //nolint:gosec,nolintlint // below the bin count, which is under 32768
}

// robust returns the median of x and 1.4826 times its median absolute
// deviation.
func robust(x []float64) (med, sd float64) {
	if len(x) == 0 {
		return 0, 0
	}
	s := slices.Clone(x)
	slices.Sort(s)
	med = s[len(s)/2]
	for i := range s {
		s[i] = math.Abs(s[i] - med)
	}
	slices.Sort(s)
	return med, 1.4826 * s[len(s)/2]
}

// standard is a lag curve in robust standard deviations.
type standard struct {
	// z is the standard score at each shift, NaN where the shift is not tried.
	z []float64
	// score is the mean level at each shift, in decibels.
	score []float64
	// med is the median score over the tried shifts, sd the robust standard
	// deviation of the score scaled to cntRef lines, and cntRef the median count.
	med, sd, cntRef float64
	cnt             []float64
	tried           int
}

// standardize turns sums and counts into standard scores. A shift's mean is
// scaled by the square root of its count over the median count, so that a shift
// that leaves little of the recording over the logs, whose mean varies more, is
// not mistaken for a strong one.
func standardize(sum []float64, cnt []float64, ok []bool) standard {
	s := standard{z: make([]float64, len(sum)), score: make([]float64, len(sum)), cnt: cnt}
	var means, counts []float64
	for i := range sum {
		s.z[i], s.score[i] = math.NaN(), math.NaN()
		if ok[i] && cnt[i] > 0 {
			s.score[i] = sum[i] / cnt[i]
			means = append(means, s.score[i])
			counts = append(counts, cnt[i])
		}
	}
	s.tried = len(means)
	if s.tried == 0 {
		return s
	}
	s.med, _ = robust(means)
	s.cntRef, _ = robust(counts)
	dev := make([]float64, 0, len(means))
	for i := range sum {
		if !math.IsNaN(s.score[i]) {
			dev = append(dev, (s.score[i]-s.med)*math.Sqrt(cnt[i]/s.cntRef))
		}
	}
	_, s.sd = robust(dev)
	if s.sd <= 0 {
		s.sd = 1e-9
	}
	for i := range sum {
		if !math.IsNaN(s.score[i]) {
			s.z[i] = (s.score[i] - s.med) * math.Sqrt(cnt[i]/s.cntRef) / s.sd
		}
	}
	return s
}

// peaks returns up to n shifts of the greatest standard score, each more than
// sep shifts from a greater one.
func peaks(z []float64, sep, n int) []int {
	idx := make([]int, 0, len(z))
	for i, v := range z {
		if !math.IsNaN(v) {
			idx = append(idx, i)
		}
	}
	slices.SortFunc(idx, func(a, b int) int { return cmp.Or(cmp.Compare(z[b], z[a]), cmp.Compare(a, b)) })
	var out []int
	for _, i := range idx {
		if len(out) == n {
			break
		}
		if !slices.ContainsFunc(out, func(j int) bool { return abs(int64(i-j)) <= int64(sep) }) {
			out = append(out, i)
		}
	}
	return out
}

var errNoShift = errors.New("no shift leaves enough armed flight inside the recording")

// searchRange is the shifts to try: the first, in milliseconds on the radio
// clock, and how many, from the recording lying wholly before every log to
// wholly after.
func searchRange(logs []*toneLog, durS, step float64) (s0Ms int64, k int, err error) {
	if len(logs) == 0 {
		return 0, 0, errNoShift
	}
	first, last := logs[0].startMs, logs[0].startMs
	for _, l := range logs {
		first = min(first, l.startMs)
		last = max(last, l.startMs+int64(math.Ceil(l.durS*1000)))
	}
	s0Ms = first - int64(math.Ceil(durS*1000))
	k = int(math.Ceil(float64(last-s0Ms)/(step*1000))) + 1
	return s0Ms, k, nil
}

func (c *lagCurves) sumOf(w [nHarmonics]float64) (sum, cnt []float64) {
	sum, cnt = make([]float64, c.k), make([]float64, c.k)
	for hh, wh := range w {
		if wh == 0 {
			continue
		}
		for i := 0; i < c.k; i++ {
			sum[i] += wh * c.sum[hh][i]
			cnt[i] += wh * float64(c.cnt[hh][i])
		}
	}
	return sum, cnt
}

// tried says which shifts leave at least minOverlapS of armed flight inside the
// recording.
func (c *lagCurves) tried(minS float64) []bool {
	ok := make([]bool, c.k)
	for i, o := range c.ovl {
		ok[i] = o >= minS
	}
	return ok
}
