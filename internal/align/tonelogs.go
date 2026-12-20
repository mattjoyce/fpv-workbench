package align

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

// fitLogs fits each log to the recording on its own, around the shift all the
// logs gave together. A log's fit is the placement of the recording against that
// log: it has its own score, found against the coarse shifts around it, and its
// own margin over the best other place in them.
func fitLogs(ctx context.Context, fs *fineScan, mt [][]float32, h spectrum.Header, logs []*toneLog, sess *sessionFit, step float64, active [nHarmonics]bool) ([]logFit, error) {
	out := make([]logFit, len(logs))
	sep := int(separationS/step + 0.5)
	for li, l := range logs {
		lf := logFit{li: li}
		d := (sess.StartMs - float64(l.startMs)) / 1000
		lf.OverlapS = max(0, min(l.durS, d+h.DurationS())-max(0, d))
		if lf.OverlapS < minLogOverlapS {
			lf.Why = fmt.Sprintf("only %.1f s of the log is inside the recording at the session's fit, and %.0f s is the least a log is fitted on", lf.OverlapS, minLogOverlapS)
			out[li] = lf
			continue
		}
		// The log's own coarse curve, over the shifts near the session's.
		s0 := int64(math.Round(sess.StartMs)) - int64(localHalfS*1000)
		k := int(2*localHalfS/step) + 1
		cv, err := toneCoarse(ctx, mt, h, logs[li:li+1], s0, k, active)
		if err != nil {
			return nil, err
		}
		sum, cnt := cv.sumOf(fs.weights)
		ok := make([]bool, k)
		for i, o := range cv.ovl {
			ok[i] = o >= minLogOverlapS
		}
		zl := standardize(sum, cnt, ok)
		if zl.tried < 20 {
			lf.Why = "the log leaves too few shifts to tell its fit from chance"
			out[li] = lf
			continue
		}
		centre := int64(math.Round(sess.StartMs))
		n := int(logHalfS / toneFineStepS)
		shifts := make([]int64, 0, 2*n+1)
		for i := -n; i <= n; i++ {
			shifts = append(shifts, centre+int64(math.Round(float64(i)*toneFineStepS*1000)))
		}
		num, den, err := fs.scan(ctx, li, shifts)
		if err != nil {
			return nil, err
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
			out[li] = lf
			continue
		}
		start := float64(shifts[0]) + at*1000
		bi := max(0, min(len(den)-1, int(math.Round(at/toneFineStepS))))
		lines := den[bi] / float64(fs.decim)
		lf.Tried, lf.StartMs = true, start
		lf.ScoreZ = (height - zl.med) * math.Sqrt(lines/zl.cntRef) / zl.sd
		fm := height - zl.med
		if curv > 0 && fm > 0 {
			lf.SigmaMs = zl.sd * math.Sqrt(zl.cntRef/lines) / math.Sqrt(curv*fm) * 1000
		}
		kp := int(math.Round((start - float64(s0)) / (step * 1000)))
		runZ, runK := math.Inf(-1), -1
		for i, z := range zl.z {
			if !math.IsNaN(z) && abs(int64(i-kp)) > int64(sep) && z > runZ {
				runZ, runK = z, i
			}
		}
		lf.MarginZ = math.Inf(1)
		if runK >= 0 {
			lf.MarginZ = lf.ScoreZ - runZ
			lf.RunnerUpMs = shiftMs(s0, step, runK)
		}
		// Where in the recording the log is heard, and for how long.
		dl := (start - float64(l.startMs)) / 1000
		lo, hi := max(0, -dl), min(h.DurationS(), l.durS-dl)
		lf.MidS = (lo + hi) / 2
		lf.OverlapS = max(0, hi-lo)
		lf.Peak = math.Abs(at/toneFineStepS-float64(n)) < float64(n-1)
		out[li] = lf
	}
	return out, nil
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
	type acc struct {
		n, sx, sxx, sy, syy, sxy float64
		frames, audible          int
		gaps                     []float64
	}
	var tasks []struct{ li, lo, hi int }
	const chunk = 128
	for _, li := range lis {
		l := fs.logs[li]
		x0 := float64(l.startMs-startMs) / 1000
		jLo := max(0, int(math.Floor((x0*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
		jHi := min(h.Frames-1, int(math.Ceil(((x0+l.durS)*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
		for lo := jLo; lo <= jHi; lo += chunk {
			tasks = append(tasks, struct{ li, lo, hi int }{li, lo, min(jHi+1, lo+chunk)})
		}
	}
	accs := make([]acc, len(tasks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	var mu sync.Mutex
	var firstErr error
	for ti, t := range tasks {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if err := ctx.Err(); err != nil {
				mu.Lock()
				firstErr = cmp.Or(firstErr, err)
				mu.Unlock()
				return
			}
			l := fs.logs[t.li]
			w := newWhitener(fs.p, poolTol)
			row := make([]float32, h.Bins)
			pooled := make([]float32, h.Bins)
			comb := make([]float64, h.Bins)
			a := &accs[ti]
			for j := t.lo; j < t.hi; j++ {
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
						if wh == 0 {
							continue
						}
						b := lineBin(rot, hh+1, h.BinHz, h.Bins)
						if b < 0 {
							continue
						}
						comb[b] += wh
						lvl += wh * float64(pooled[b])
						wt += wh
						if hh == top {
							pred := rot * float64(hh+1) / h.BinHz
							lo, hi := int(w.tolLo[b]), int(w.tolHi[b])
							pk := lo
							for x := lo; x <= hi; x++ {
								if row[x] > row[pk] {
									pk = x
								}
							}
							gaps = append(gaps, (float64(pk)-pred)/pred*100)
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
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return detail{}, firstErr
	}
	var tot acc
	for i := range accs {
		a := &accs[i]
		tot.n += a.n
		tot.sx += a.sx
		tot.sxx += a.sxx
		tot.sy += a.sy
		tot.syy += a.syy
		tot.sxy += a.sxy
		tot.frames += a.frames
		tot.audible += a.audible
		tot.gaps = append(tot.gaps, a.gaps...)
	}
	d := detail{frames: tot.frames}
	if tot.n > 0 {
		cov := tot.sxy/tot.n - tot.sx/tot.n*tot.sy/tot.n
		vx := tot.sxx/tot.n - math.Pow(tot.sx/tot.n, 2)
		vy := tot.syy/tot.n - math.Pow(tot.sy/tot.n, 2)
		if vx > 0 && vy > 0 {
			d.corr = cov / math.Sqrt(vx*vy)
		}
	}
	if tot.frames > 0 {
		d.audible = float64(tot.audible) / float64(tot.frames)
	}
	if len(tot.gaps) > 0 {
		slices.Sort(tot.gaps)
		g := tot.gaps[len(tot.gaps)/2]
		d.residual = &g
	}
	return d, nil
}

// continuousMultiples scans multiples of the rotation from one half to twelve
// and a half, in steps of a twentieth, at the session's shift, and returns the
// best few that are a third of a multiple or more apart. A craft whose lines are
// on whole multiples has them there; a two-blade prop or the wrong pole count has
// them elsewhere.
func continuousMultiples(mt [][]float32, h spectrum.Header, logs []*toneLog, startMs float64, step float64) []float64 {
	decim := decimation(h)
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
	_ = decim
	for i := range score {
		if count[i] > 0 {
			score[i] /= count[i]
		} else {
			score[i] = math.Inf(-1)
		}
	}
	// A wider tolerance at a higher multiple lifts its mean level whether or not a
	// line is there, so the scan is read against its own slow trend: the excess of
	// each multiple over the median of its neighbours a step of a tenth to a
	// half either side.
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
	score = excess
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
