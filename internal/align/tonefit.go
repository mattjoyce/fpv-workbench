package align

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
)

// Reason codes of a recording that was not placed. They are slugs, as a clip's
// are, so that they can travel as the reason of an unplaced analysis.placement.
const (
	// ReasonNoERPM: no log of the session gives a motor's speed to fit with.
	ReasonNoERPM = "no-erpm"
	// ReasonNoArmOverlap: no shift leaves 30 s of armed flight inside the recording.
	ReasonNoArmOverlap = "no-arm-overlap"
	// ReasonTooShort: the recording is shorter than the least a fit can be told
	// from chance over.
	ReasonTooShort = "too-short"
	// ReasonNoToneFit: the comb lies on no stretch of the recording well enough.
	ReasonNoToneFit = "no-tone-fit"
)

// harmonicFit is what one multiple of the rotation carries in the recording.
type harmonicFit struct {
	Multiple int     `json:"multiple"`
	Weight   float64 `json:"weight"`
	// ScoreZ is the multiple's own score at the best shift, in robust standard
	// deviations over the median of its own lag curve.
	ScoreZ float64 `json:"score_z"`
	// LevelDB is how far its mean level stands above its own curve's median.
	LevelDB float64 `json:"level_db"`
}

// candidate is one of the best peaks of the coarse curve and what the fine fit
// made of it.
type candidate struct {
	StartMs float64 `json:"start_ms"`
	// CoarseZ is the peak's standard score on the coarse curve and FineZ the fine
	// fit's, which is the one that chooses.
	CoarseZ float64 `json:"coarse_z"`
	FineZ   float64 `json:"fine_z"`
}

// sessionFit is the one shift that all the logs together give the recording.
type sessionFit struct {
	StartMs float64 `json:"start_ms"`
	// ScoreZ is how far the fit stands above the coarse curve's median, in robust
	// standard deviations; MarginZ how far above the best other shift, more than
	// two seconds away, at RunnerUpMs.
	ScoreZ     float64 `json:"score_z"`
	MarginZ    float64 `json:"margin_z"`
	RunnerUpMs float64 `json:"runner_up_ms"`
	// ScoreDB is the fit's mean level and MedianDB the median of the curve.
	ScoreDB  float64 `json:"score_db"`
	MedianDB float64 `json:"median_db"`
	// SigmaMs is the position error of the fit from the sharpness of its peak.
	SigmaMs      float64     `json:"sigma_ms"`
	Correlation  float64     `json:"correlation"`
	Audible      float64     `json:"audible_share"`
	ResidualPct  *float64    `json:"residual_pct,omitempty"`
	Candidates   []candidate `json:"candidates"`
	Tried        int         `json:"shifts_tried"`
	OverlapS     float64     `json:"armed_overlap_s"`
	BestOtherLog string      `json:"-"`
}

// logFit is one log's own fit to the recording.
type logFit struct {
	li int
	// Tried is false for a log not fitted on its own, and Why says why.
	Tried bool
	Why   string
	// StartMs is the recording's start on the radio clock as this log has it, and
	// MidS the middle of the stretch of the recording the log covers, in seconds
	// from the recording's start.
	StartMs, MidS float64
	OverlapS      float64
	ScoreZ        float64
	MarginZ       float64
	RunnerUpMs    float64
	SigmaMs       float64
	Correlation   float64
	Audible       float64
	ResidualPct   *float64
	Peak          bool
}

// toneResult is everything the fit says about one recording.
type toneResult struct {
	Reason, Detail string
	S0Ms           int64
	Shifts         int
	StepS          float64
	Harmonics      []harmonicFit
	Continuous     []float64
	Session        *sessionFit
	Logs           []logFit
	Weights        [nHarmonics]float64
}

// fitTone places a recording on the radio clock by the comb its logs predict.
func fitTone(ctx context.Context, p *prepared, logs []*toneLog) (toneResult, error) {
	var res toneResult
	h := p.Header
	decim := decimation(h)
	res.StepS = float64(decim) * h.StepS()
	if h.DurationS() < minOverlapS || p.Frames < 2*decim {
		res.Reason, res.Detail = ReasonTooShort, "the recording is shorter than the 30 s of armed flight a fit needs"
		return res, nil
	}
	mt, err := toneMatrix(ctx, p, decim)
	if err != nil {
		return res, err
	}
	s0, k, err := searchRange(logs, h.DurationS(), res.StepS)
	if err != nil {
		res.Reason, res.Detail = ReasonNoArmOverlap, err.Error()
		return res, nil
	}
	res.S0Ms, res.Shifts = s0, k
	var all [nHarmonics]bool
	for i := range all {
		all[i] = true
	}
	cv, err := toneCoarse(ctx, mt, h, logs, s0, k, all)
	if err != nil {
		return res, err
	}
	ok := cv.tried(minOverlapS)
	if !slices.Contains(ok, true) {
		res.Reason, res.Detail = ReasonNoArmOverlap, "no shift leaves 30 s of armed flight inside the recording"
		return res, nil
	}
	// Pass one: which multiples carry the sound. Each multiple's own lag curve is
	// put in standard scores, and the shift where the multiples that stand clear
	// of their curves are most numerous and strongest is the one whose multiples
	// are weighed.
	var zh [nHarmonics]standard
	p1 := make([]float64, k)
	for hh := 0; hh < nHarmonics; hh++ {
		zh[hh] = standardize(cv.sum[hh], toFloat(cv.cnt[hh]), ok)
		for i, z := range zh[hh].z {
			if !math.IsNaN(z) && z > 0 {
				p1[i] += z * z
			}
		}
	}
	for i := range p1 {
		if !ok[i] {
			p1[i] = math.NaN()
		}
	}
	if v := os.Getenv("WB71_TRUTH_MS"); v != "" {
		tm, _ := strconv.ParseFloat(v, 64)
		kt := int(math.Round((tm - float64(s0)) / (res.StepS * 1000)))
		for d := -3; d <= 3; d++ {
			var zs []string
			for hh := 0; hh < nHarmonics; hh++ {
				zs = append(zs, f1(zh[hh].z[kt+d]))
			}
			fmt.Fprintf(os.Stderr, "TRUTH k%+d ovl=%.1f p1=%.1f z_h=%v\n", d, cv.ovl[kt+d], p1[kt+d], zs)
		}
		fmt.Fprintf(os.Stderr, "tried=%d p1max=%.1f\n", countTrue(ok), slices.Max(slices.DeleteFunc(slices.Clone(p1), math.IsNaN)))
		for _, win := range []int{50, 300, 3000} {
			bk, bv := kt, -1.0
			for d := -win; d <= win; d++ {
				if i := kt + d; i >= 0 && i < k && !math.IsNaN(p1[i]) && p1[i] > bv {
					bk, bv = i, p1[i]
				}
			}
			var zs []string
			for hh := 0; hh < nHarmonics; hh++ {
				zs = append(zs, f1(zh[hh].z[bk]))
			}
			fmt.Fprintf(os.Stderr, "within +-%.0fs best p1=%.1f at %+.1fs z_h=%v\n", float64(win)*res.StepS, bv, float64(bk-kt)*res.StepS, zs)
		}
	}
	best1 := peaks(p1, 1, 1)
	if len(best1) == 0 {
		res.Reason, res.Detail = ReasonNoToneFit, "no shift scored"
		return res, nil
	}
	kStar := best1[0]
	var wsum float64
	for hh := 0; hh < nHarmonics; hh++ {
		hf := harmonicFit{Multiple: hh + 1, ScoreZ: zh[hh].z[kStar], LevelDB: zh[hh].score[kStar] - zh[hh].med}
		if hf.ScoreZ >= weightedZ && hf.LevelDB > 0 {
			res.Weights[hh] = hf.LevelDB
			wsum += hf.LevelDB
		}
		res.Harmonics = append(res.Harmonics, hf)
	}
	if wsum == 0 {
		z := slices.Max(zhAt(zh[:], kStar))
		res.Reason = ReasonNoToneFit
		res.Detail = "no multiple of the rotation stands clear of its own lag curve at the best shift (the best stands " + f1(z) + " standard deviations over it, and " + f1(weightedZ) + " is the least)"
		res.Session = &sessionFit{StartMs: shiftMs(s0, res.StepS, kStar), ScoreZ: z, Tried: countTrue(ok)}
		return res, nil
	}
	var active [nHarmonics]bool
	for hh := range res.Weights {
		if res.Weights[hh] > 0 {
			res.Weights[hh] /= wsum
			res.Harmonics[hh].Weight = res.Weights[hh]
			active[hh] = true
		}
	}
	// Pass two: the weighted comb's lag curve.
	sum, cnt := cv.sumOf(res.Weights)
	zw := standardize(sum, cnt, ok)
	sep := int(separationS/res.StepS + 0.5)
	pk := peaks(zw.z, sep, candidates)
	if len(pk) == 0 {
		res.Reason, res.Detail = ReasonNoToneFit, "no shift scored"
		return res, nil
	}
	fs := &fineScan{p: p, weights: res.Weights, logs: logs, decim: decim}
	sess, err := fs.session(ctx, res.S0Ms, res.StepS, pk, zw)
	if err != nil {
		return res, err
	}
	sess.Tried = countTrue(ok)
	res.Session = sess
	// Runner-up and margin come from the coarse curve beyond the fitted peak.
	kBest := int(math.Round((sess.StartMs - float64(s0)) / (res.StepS * 1000)))
	kBest = max(0, min(k-1, kBest))
	runK, runZ := -1, math.Inf(-1)
	for i, z := range zw.z {
		if !math.IsNaN(z) && abs(int64(i-kBest)) > int64(sep) && z > runZ {
			runK, runZ = i, z
		}
	}
	if runK >= 0 {
		sess.RunnerUpMs = shiftMs(s0, res.StepS, runK)
		sess.MarginZ = sess.ScoreZ - runZ
	} else {
		sess.MarginZ = math.Inf(1)
	}
	sess.MedianDB = zw.med
	for _, l := range logs {
		d := (sess.StartMs - float64(l.startMs)) / 1000
		sess.OverlapS += max(0, min(l.durS, d+h.DurationS())-max(0, d))
	}
	// The multiples' profile and the continuous scan, from the weighted fit.
	res.Continuous = continuousMultiples(mt, h, logs, sess.StartMs, res.StepS)
	// Each log on its own.
	if res.Logs, err = fitLogs(ctx, fs, mt, h, logs, sess, res.StepS, active); err != nil {
		return res, err
	}
	// What the fit looks like, over every log together and over each on its own.
	all2 := make([]int, len(logs))
	for i := range all2 {
		all2[i] = i
	}
	d, err := fs.detail(ctx, all2, int64(math.Round(sess.StartMs)), zw.med)
	if err != nil {
		return res, err
	}
	sess.Correlation, sess.Audible, sess.ResidualPct = d.corr, d.audible, d.residual
	for i := range res.Logs {
		lf := &res.Logs[i]
		if !lf.Tried {
			continue
		}
		ld, err := fs.detail(ctx, []int{lf.li}, int64(math.Round(lf.StartMs)), zw.med)
		if err != nil {
			return res, err
		}
		lf.Correlation, lf.Audible, lf.ResidualPct = ld.corr, ld.audible, ld.residual
	}
	return res, nil
}

func zhAt(zh []standard, k int) []float64 {
	out := make([]float64, len(zh))
	for i := range zh {
		out[i] = zh[i].z[k]
	}
	return out
}

func toFloat(c []int32) []float64 {
	out := make([]float64, len(c))
	for i, v := range c {
		out[i] = float64(v)
	}
	return out
}

func countTrue(b []bool) int {
	n := 0
	for _, v := range b {
		if v {
			n++
		}
	}
	return n
}

func shiftMs(s0 int64, step float64, k int) float64 { return float64(s0) + step*1000*float64(k) }

func f1(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// fineScan scores a weighted comb against the full-rate spectrum, at shifts of
// a few milliseconds. It reads each frame once however many shifts it scores.
type fineScan struct {
	p       *prepared
	weights [nHarmonics]float64
	logs    []*toneLog
	decim   int
}

// scan is log li's weighted score at each shift, as a sum of levels and the
// weight that went into it, over every frame of the recording that the log
// covers at any of the shifts.
func (fs *fineScan) scan(ctx context.Context, li int, shiftsMs []int64) (num, den []float64, err error) {
	h := fs.p.Header
	l := fs.logs[li]
	num, den = make([]float64, len(shiftsMs)), make([]float64, len(shiftsMs))
	if len(shiftsMs) == 0 {
		return num, den, nil
	}
	smin, smax := slices.Min(shiftsMs), slices.Max(shiftsMs)
	// Frame j is covered at shift s when its time on the log, (s-T)/1000+x_j, is
	// inside the log.
	xLo := float64(l.startMs-smax) / 1000
	xHi := float64(l.startMs-smin)/1000 + l.durS
	jLo := max(0, int(math.Floor((xLo*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
	jHi := min(h.Frames-1, int(math.Ceil((xHi*float64(h.SampleRate)-float64(h.Window)/2)/float64(h.Hop))))
	if jHi < jLo {
		return num, den, nil
	}
	const chunk = 128
	nChunks := (jHi - jLo + chunk) / chunk
	numC, denC := make([][]float64, nChunks), make([][]float64, nChunks)
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	var mu sync.Mutex
	var firstErr error
	for ci := 0; ci < nChunks; ci++ {
		lo, hi := jLo+ci*chunk, min(jHi+1, jLo+(ci+1)*chunk)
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
			w := newWhitener(fs.p, poolTol)
			row := make([]float32, h.Bins)
			pooled := make([]float32, h.Bins)
			n, d := make([]float64, len(shiftsMs)), make([]float64, len(shiftsMs))
			for j := lo; j < hi; j++ {
				w.whiten(j, row)
				copy(pooled, row)
				w.pool(pooled)
				xj := h.FrameTime(j)
				for si, s := range shiftsMs {
					tau := float64(s-l.startMs)/1000 + xj
					if tau < 0 || tau > l.durS {
						continue
					}
					for m := 0; m < 4; m++ {
						rot := l.rotAt(m, tau)
						if rot < minRotHz {
							continue
						}
						for hh, wh := range fs.weights {
							if wh == 0 {
								continue
							}
							if b := lineBin(rot, hh+1, h.BinHz, h.Bins); b >= 0 {
								n[si] += wh * float64(pooled[b])
								d[si] += wh
							}
						}
					}
				}
			}
			numC[ci], denC[ci] = n, d
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, nil, firstErr
	}
	for ci := range numC {
		for si := range num {
			num[si] += numC[ci][si]
			den[si] += denC[ci][si]
		}
	}
	return num, den, nil
}

// peak refines the best of a fine curve to a fraction of a step by a parabola
// through the stretch of it within halfS seconds of the best, and says the
// parabola's curvature, which is the sharpness of the peak.
func peak(score []float64, stepS, halfS float64) (at, height, curvature float64, ok bool) {
	best := -1
	for i, v := range score {
		if !math.IsNaN(v) && (best < 0 || v > score[best]) {
			best = i
		}
	}
	if best < 0 {
		return 0, 0, 0, false
	}
	n := int(halfS/stepS + 1e-9)
	lo, hi := max(0, best-n), min(len(score)-1, best+n)
	// Least squares for y = a x^2 + b x + c in x = (i-best)*stepS.
	var s0, s1, s2, s3, s4, t0, t1, t2 float64
	for i := lo; i <= hi; i++ {
		if math.IsNaN(score[i]) {
			continue
		}
		x := float64(i-best) * stepS
		y := score[i]
		s0++
		s1 += x
		s2 += x * x
		s3 += x * x * x
		s4 += x * x * x * x
		t0 += y
		t1 += x * y
		t2 += x * x * y
	}
	if s0 < 5 {
		return float64(best) * stepS, score[best], 0, true
	}
	sol, solved := solve3([3][3]float64{{s4, s3, s2}, {s3, s2, s1}, {s2, s1, s0}}, [3]float64{t2, t1, t0})
	if !solved {
		return float64(best) * stepS, score[best], 0, true
	}
	a, b, c := sol[0], sol[1], sol[2]
	if a >= 0 {
		return float64(best) * stepS, score[best], 0, true
	}
	x := -b / (2 * a)
	if math.Abs(x) > 2*stepS*float64(n) {
		return float64(best) * stepS, score[best], 0, true
	}
	return float64(best)*stepS + x, c + b*x + a*x*x, -2 * a, true
}

// session fits the best coarse peaks finely, all the logs together, and keeps
// the one whose fine fit stands highest.
func (fs *fineScan) session(ctx context.Context, s0Ms int64, step float64, pk []int, zw standard) (*sessionFit, error) {
	sess := &sessionFit{}
	bestZ := math.Inf(-1)
	var bestStart, bestSigma, bestHeight float64
	var bestPk int
	for _, k := range pk {
		centre := int64(math.Round(shiftMs(s0Ms, step, k)))
		n := int(fineHalfS / toneFineStepS)
		shifts := make([]int64, 0, 2*n+1)
		for i := -n; i <= n; i++ {
			shifts = append(shifts, centre+int64(math.Round(float64(i)*toneFineStepS*1000)))
		}
		num, den := make([]float64, len(shifts)), make([]float64, len(shifts))
		for li := range fs.logs {
			nl, dl, err := fs.scan(ctx, li, shifts)
			if err != nil {
				return nil, err
			}
			for i := range num {
				num[i] += nl[i]
				den[i] += dl[i]
			}
		}
		score := make([]float64, len(shifts))
		for i := range score {
			score[i] = math.NaN()
			if den[i] > 0 {
				score[i] = num[i] / den[i]
			}
		}
		at, height, curv, ok := peak(score, toneFineStepS, 0.03)
		if os.Getenv("WB71_DEBUG") != "" && len(sess.Candidates) == 0 {
			fmt.Fprintf(os.Stderr, "fine curve around coarse k=%d: at=%.4f height=%.4f curv=%.4f\n", k, at, height, curv)
			for i, v := range score {
				fmt.Fprintf(os.Stderr, "%d %.4f\n", i, v)
			}
		}
		cand := candidate{CoarseZ: zw.z[k]}
		if !ok {
			sess.Candidates = append(sess.Candidates, cand)
			continue
		}
		start := float64(shifts[0]) + at*1000
		// The fine fit's count is of lines at the full frame rate, so it is
		// scaled to the coarse curve's before it is read against it.
		bi := int(math.Round(at / toneFineStepS))
		bi = max(0, min(len(den)-1, bi))
		z := (height - zw.med) * math.Sqrt(den[bi]/float64(fs.decim)/zw.cntRef) / zw.sd
		cand.StartMs, cand.FineZ = start, z
		sess.Candidates = append(sess.Candidates, cand)
		if z > bestZ {
			bestZ, bestStart, bestHeight, bestPk = z, start, height, k
			fm := height - zw.med
			sigmaF := zw.sd * math.Sqrt(zw.cntRef/(den[bi]/float64(fs.decim)))
			bestSigma = 0
			if curv > 0 && fm > 0 {
				bestSigma = sigmaF / math.Sqrt(curv*fm) * 1000
			}
		}
	}
	if math.IsInf(bestZ, -1) {
		return nil, errNoShift
	}
	sess.StartMs, sess.ScoreZ, sess.SigmaMs, sess.ScoreDB = bestStart, bestZ, bestSigma, bestHeight
	_ = bestPk
	return sess, nil
}

// solve3 solves a 3 by 3 system by elimination with partial pivoting.
func solve3(m [3][3]float64, v [3]float64) ([3]float64, bool) {
	for col := 0; col < 3; col++ {
		piv := col
		for r := col + 1; r < 3; r++ {
			if math.Abs(m[r][col]) > math.Abs(m[piv][col]) {
				piv = r
			}
		}
		if math.Abs(m[piv][col]) < 1e-300 {
			return v, false
		}
		m[col], m[piv] = m[piv], m[col]
		v[col], v[piv] = v[piv], v[col]
		for r := col + 1; r < 3; r++ {
			f := m[r][col] / m[col][col]
			for c := col; c < 3; c++ {
				m[r][c] -= f * m[col][c]
			}
			v[r] -= f * v[col]
		}
	}
	var x [3]float64
	for r := 2; r >= 0; r-- {
		x[r] = v[r]
		for c := r + 1; c < 3; c++ {
			x[r] -= m[r][c] * x[c]
		}
		x[r] /= m[r][r]
	}
	return x, true
}
