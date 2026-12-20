package align

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

// fitLogs fits each log to the recording on its own, around the shift all the
// logs gave together. A log's fit is the placement of the recording against that
// log: it has its own score, found against the coarse shifts around it, and its
// own margin over the best other place in them.
func fitLogs(ctx context.Context, fs *fineScan, mt [][]float32, h spectrum.Header, logs []*toneLog, sess *sessionFit, step float64, active [nHarmonics]bool) ([]logFit, error) {
	out := make([]logFit, len(logs))
	for li := range logs {
		lf, err := fitOneLog(ctx, fs, mt, h, li, sess, step, active)
		if err != nil {
			return nil, err
		}
		out[li] = lf
	}
	return out, nil
}

func fitOneLog(ctx context.Context, fs *fineScan, mt [][]float32, h spectrum.Header, li int, sess *sessionFit, step float64, active [nHarmonics]bool) (logFit, error) {
	l := fs.logs[li]
	lf := logFit{li: li}
	d := (sess.StartMs - float64(l.startMs)) / 1000
	lf.OverlapS = max(0, min(l.durS, d+h.DurationS())-max(0, d))
	if lf.OverlapS < minLogOverlapS {
		lf.Why = fmt.Sprintf("only %.1f s of the log is inside the recording at the session's fit, and %.0f s is the least a log is fitted on", lf.OverlapS, minLogOverlapS)
		return lf, nil
	}
	// The log's own coarse curve, over the shifts near the session's.
	s0 := int64(math.Round(sess.StartMs)) - int64(localHalfS*1000)
	k := int(2*localHalfS/step) + 1
	cv, err := toneCoarse(ctx, mt, h, fs.logs[li:li+1], s0, k, active)
	if err != nil {
		return lf, err
	}
	sum, cnt := cv.sumOf(fs.weights)
	ok := make([]bool, k)
	for i, o := range cv.ovl {
		ok[i] = o >= minLogOverlapS
	}
	zl := standardize(sum, cnt, ok)
	if zl.tried < 20 {
		lf.Why = "the log leaves too few shifts to tell its fit from chance"
		return lf, nil
	}
	// Its fine fit, within a second of the session's.
	centre := int64(math.Round(sess.StartMs))
	n := int(logHalfS / toneFineStepS)
	shifts := make([]int64, 0, 2*n+1)
	for i := -n; i <= n; i++ {
		shifts = append(shifts, centre+int64(math.Round(float64(i)*toneFineStepS*1000)))
	}
	num, den, err := fs.scan(ctx, li, shifts)
	if err != nil {
		return lf, err
	}
	score := make([]float64, len(shifts))
	for i := range score {
		score[i] = math.NaN()
		if den[i] > 0 {
			score[i] = num[i] / den[i]
		}
	}
	at, height, curv, found := peak(score, toneFineStepS, 0.03)
	if !found {
		lf.Why = "the log leaves no shift to fit in"
		return lf, nil
	}
	start := float64(shifts[0]) + at*1000
	lines := den[max(0, min(len(den)-1, int(math.Round(at/toneFineStepS))))] / float64(fs.decim)
	lf.Tried, lf.StartMs = true, start
	lf.ScoreZ = (height - zl.med) * math.Sqrt(lines/zl.cntRef) / zl.sd
	if fm := height - zl.med; curv > 0 && fm > 0 {
		lf.SigmaMs = zl.sd * math.Sqrt(zl.cntRef/lines) / math.Sqrt(curv*fm) * 1000
	}
	lf.MarginZ, lf.RunnerUpMs = logMargin(zl, lf.ScoreZ, int(math.Round((start-float64(s0))/(step*1000))), int(separationS/step+0.5), s0, step)
	// Where in the recording the log is heard, and for how long.
	dl := (start - float64(l.startMs)) / 1000
	lo, hi := max(0, -dl), min(h.DurationS(), l.durS-dl)
	lf.MidS, lf.OverlapS = (lo+hi)/2, max(0, hi-lo)
	lf.Peak = math.Abs(at/toneFineStepS-float64(n)) < float64(n-1)
	return lf, nil
}

// logMargin is how far a log's fit stands over the best other place in its
// local curve, more than sep shifts from the fit at kp, and where that place is.
func logMargin(zl standard, score float64, kp, sep int, s0 int64, step float64) (margin, runnerUpMs float64) {
	runZ, runK := math.Inf(-1), -1
	for i, z := range zl.z {
		if !math.IsNaN(z) && abs(int64(i-kp)) > int64(sep) && z > runZ {
			runZ, runK = z, i
		}
	}
	if runK < 0 {
		return math.Inf(1), 0
	}
	return score - runZ, shiftMs(s0, step, runK)
}

// detail is what the fit looks like at one shift over some logs.
type detail struct {
	corr     float64
	audible  float64
	residual *float64
	frames   int
}

// detail measures the fit at startMs over the logs given: the correlation of the
// whitened spectrum with the weighted comb, the share of frames in which the
// tone stands audibleDB above floorDB, and the median gap, as a percentage of the
// predicted frequency, between the measured peak and the predicted line of the
// heaviest multiple in those frames.
func (fs *fineScan) detail(ctx context.Context, lis []int, startMs int64, floorDB float64) (detail, error) {
	h := fs.p.Header
	top := 0
	for hh, w := range fs.weights {
		if w > fs.weights[top] {
			top = hh
		}
	}
	type task struct{ li, lo, hi int }
	var tasks []task
	const chunk = 128
	for _, li := range lis {
		l := fs.logs[li]
		x0 := float64(l.startMs-startMs) / 1000
		jLo := max(0, int(math.Floor((x0*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
		jHi := min(h.Frames-1, int(math.Ceil(((x0+l.durS)*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
		for lo := jLo; lo <= jHi; lo += chunk {
			tasks = append(tasks, task{li, lo, min(jHi+1, lo+chunk)})
		}
	}
	accs := make([]detailAcc, len(tasks))
	err := parallel(ctx, len(tasks), func(ti int) {
		t := tasks[ti]
		accs[ti] = fs.detailFrames(fs.logs[t.li], startMs, t.lo, t.hi, floorDB, top)
	})
	if err != nil {
		return detail{}, err
	}
	var tot detailAcc
	for i := range accs {
		tot.merge(&accs[i])
	}
	return tot.result(), nil
}

// detailAcc are the sums over some frames that the correlation, the audible share
// and the residual are made from.
type detailAcc struct {
	n, sx, sxx, sy, syy, sxy float64
	frames, audible          int
	gaps                     []float64
}

func (a *detailAcc) merge(b *detailAcc) {
	a.n += b.n
	a.sx += b.sx
	a.sxx += b.sxx
	a.sy += b.sy
	a.syy += b.syy
	a.sxy += b.sxy
	a.frames += b.frames
	a.audible += b.audible
	a.gaps = append(a.gaps, b.gaps...)
}

func (a *detailAcc) result() detail {
	d := detail{frames: a.frames}
	if a.n > 0 {
		cov := a.sxy/a.n - a.sx/a.n*a.sy/a.n
		vx := a.sxx/a.n - (a.sx/a.n)*(a.sx/a.n)
		vy := a.syy/a.n - (a.sy/a.n)*(a.sy/a.n)
		if vx > 0 && vy > 0 {
			d.corr = cov / math.Sqrt(vx*vy)
		}
	}
	if a.frames > 0 {
		d.audible = float64(a.audible) / float64(a.frames)
	}
	if len(a.gaps) > 0 {
		slices.Sort(a.gaps)
		g := a.gaps[len(a.gaps)/2]
		d.residual = &g
	}
	return d
}

// detailFrames reads frames lo to hi of the recording against one log at startMs.
func (fs *fineScan) detailFrames(l *toneLog, startMs int64, lo, hi int, floorDB float64, top int) detailAcc {
	h := fs.p.Header
	var a detailAcc
	w := newWhitener(fs.p, poolTol)
	row := make([]float32, h.Bins)
	pooled := make([]float32, h.Bins)
	comb := make([]float64, h.Bins)
	for j := lo; j < hi; j++ {
		tau := float64(startMs-l.startMs)/1000 + h.FrameTime(j)
		if tau < 0 || tau > l.durS {
			continue
		}
		w.whiten(j, row)
		copy(pooled, row)
		w.pool(pooled)
		clear(comb)
		var lvl, wt float64
		var gaps []float64
		for m := 0; m < 4; m++ {
			rot := l.rotAt(m, tau)
			if rot < minRotHz {
				continue
			}
			for hh, wh := range fs.weights {
				b := lineBin(rot, hh+1, h.BinHz, h.Bins)
				if wh == 0 || b < 0 {
					continue
				}
				comb[b] += wh
				lvl += wh * float64(pooled[b])
				wt += wh
				if hh == top {
					gaps = append(gaps, peakGap(row, int(w.tolLo[b]), int(w.tolHi[b]), rot*float64(hh+1)/h.BinHz))
				}
			}
		}
		if wt == 0 {
			continue
		}
		a.frames++
		if lvl/wt >= floorDB+audibleDB {
			a.audible++
			a.gaps = append(a.gaps, gaps...)
		}
		for b := minBin; b < h.Bins; b++ {
			x, y := float64(row[b]), comb[b]
			a.n++
			a.sx += x
			a.sxx += x * x
			a.sy += y
			a.syy += y * y
			a.sxy += x * y
		}
	}
	return a
}

// peakGap is how far the greatest level of a frame between bins lo and hi is from
// the predicted position, as a percentage of the predicted position.
func peakGap(row []float32, lo, hi int, pred float64) float64 {
	pk := lo
	for x := lo; x <= hi; x++ {
		if row[x] > row[pk] {
			pk = x
		}
	}
	return (float64(pk) - pred) / pred * 100
}

// continuousMultiples scans multiples of the rotation from one half to twelve
// and a half, in steps of a twentieth, at the session's shift, and returns the
// best few that are a third of a multiple or more apart. A craft whose lines are
// on whole multiples has them there; a two-blade prop or the wrong pole count has
// them elsewhere.
func continuousMultiples(mt [][]float32, h spectrum.Header, logs []*toneLog, startMs float64, step float64) []float64 {
	x0 := h.FrameTime(0)
	nf := len(mt[0])
	var mults []float64
	for m := 0.5; m <= 12.5001; m += 0.05 {
		mults = append(mults, m)
	}
	score := make([]float64, len(mults))
	count := make([]float64, len(mults))
	for _, l := range logs {
		for i := 0; i < nf; i++ {
			tau := (startMs-float64(l.startMs))/1000 + x0 + step*float64(i)
			if tau < 0 || tau > l.durS {
				continue
			}
			for m := 0; m < 4; m++ {
				rot := l.rotAt(m, tau)
				if rot < minRotHz {
					continue
				}
				for mi, mu := range mults {
					b := int(math.Round(rot * mu / h.BinHz))
					if b < minBin || b >= h.Bins {
						continue
					}
					score[mi] += float64(mt[b][i])
					count[mi]++
				}
			}
		}
	}
	for i := range score {
		if count[i] > 0 {
			score[i] /= count[i]
		} else {
			score[i] = math.Inf(-1)
		}
	}
	score = trendExcess(score)
	idx := make([]int, 0, len(mults))
	for i := range mults {
		if i > 0 && i < len(mults)-1 && score[i] >= score[i-1] && score[i] > score[i+1] {
			idx = append(idx, i)
		}
	}
	slices.SortFunc(idx, func(a, b int) int { return cmp.Compare(score[b], score[a]) })
	var out []float64
	for _, i := range idx {
		if len(out) == 6 {
			break
		}
		if !slices.ContainsFunc(out, func(m float64) bool { return math.Abs(m-mults[i]) < 0.3 }) {
			out = append(out, math.Round(mults[i]*100)/100)
		}
	}
	slices.Sort(out)
	return out
}

// trendExcess reads a scan against its own slow trend. A wider tolerance at a
// higher multiple lifts its mean level whether or not a line is there, so each
// multiple is the excess of its level over the median of its neighbours a tenth to
// a half either side.
func trendExcess(score []float64) []float64 {
	excess := make([]float64, len(score))
	for i := range score {
		var near []float64
		for k := max(0, i-30); k <= min(len(score)-1, i+30); k++ {
			if !math.IsInf(score[k], -1) && (k < i-2 || k > i+2) {
				near = append(near, score[k])
			}
		}
		excess[i] = math.Inf(-1)
		if len(near) > 0 && !math.IsInf(score[i], -1) {
			slices.Sort(near)
			excess[i] = score[i] - near[len(near)/2]
		}
	}
	return excess
}
