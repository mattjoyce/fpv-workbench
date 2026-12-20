package align

import (
	"context"
	"math"
	"slices"
	"strconv"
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
	cv, err := toneCoarse(ctx, mt, h, logs, s0, k, allMultiples())
	if err != nil {
		return res, err
	}
	ok := cv.tried(minOverlapS)
	if !slices.Contains(ok, true) {
		res.Reason, res.Detail = ReasonNoArmOverlap, "no shift leaves 30 s of armed flight inside the recording"
		return res, nil
	}
	active, good := res.weigh(cv, ok)
	if !good {
		return res, nil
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
	sess.MedianDB = zw.med
	for _, l := range logs {
		d := (sess.StartMs - float64(l.startMs)) / 1000
		sess.OverlapS += max(0, min(l.durS, d+h.DurationS())-max(0, d))
	}
	// The scan of continuous multiples, and each log on its own.
	res.Continuous = continuousMultiples(mt, h, logs, sess.StartMs, res.StepS)
	if res.Logs, err = fitLogs(ctx, fs, mt, h, logs, sess, res.StepS, active); err != nil {
		return res, err
	}
	err = fs.describe(ctx, &res, zw.med)
	return res, err
}

// weigh is pass one: which multiples carry the sound. Each multiple's own lag
// curve is put in standard scores, and the shift where the sum of the squares of
// the positive scores is greatest is the one whose multiples are weighed. It
// fills the profile and the weights, and says false, with the reason set, when
// no multiple stands clear of its curve.
func (res *toneResult) weigh(cv *lagCurves, ok []bool) (active [nHarmonics]bool, good bool) {
	var zh [nHarmonics]standard
	p1 := make([]float64, cv.k)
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
	best1 := peaks(p1, 1, 1)
	if len(best1) == 0 {
		res.Reason, res.Detail = ReasonNoToneFit, "no shift scored"
		return active, false
	}
	kStar := best1[0]
	var wsum float64
	for hh := 0; hh < nHarmonics; hh++ {
		hf := harmonicFit{Multiple: hh + 1, ScoreZ: num0(zh[hh].z[kStar]), LevelDB: num0(zh[hh].score[kStar] - zh[hh].med)}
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
		res.Session = &sessionFit{StartMs: shiftMs(cv.s0Ms, res.StepS, kStar), ScoreZ: z, Tried: countTrue(ok)}
		return active, false
	}
	for hh := range res.Weights {
		if res.Weights[hh] > 0 {
			res.Weights[hh] /= wsum
			res.Harmonics[hh].Weight = res.Weights[hh]
			active[hh] = true
		}
	}
	return active, true
}

// describe measures the fit over every log together and over each fitted log on
// its own: the correlation, the audible share and the residual.
func (fs *fineScan) describe(ctx context.Context, res *toneResult, floorDB float64) error {
	all := make([]int, len(fs.logs))
	for i := range all {
		all[i] = i
	}
	sess := res.Session
	d, err := fs.detail(ctx, all, int64(math.Round(sess.StartMs)), floorDB)
	if err != nil {
		return err
	}
	sess.Correlation, sess.Audible, sess.ResidualPct = d.corr, d.audible, d.residual
	for i := range res.Logs {
		lf := &res.Logs[i]
		if !lf.Tried {
			continue
		}
		ld, err := fs.detail(ctx, []int{lf.li}, int64(math.Round(lf.StartMs)), floorDB)
		if err != nil {
			return err
		}
		lf.Correlation, lf.Audible, lf.ResidualPct = ld.corr, ld.audible, ld.residual
	}
	return nil
}

// allMultiples is every multiple of the rotation, as the first pass scores them.
func allMultiples() (all [nHarmonics]bool) {
	for i := range all {
		all[i] = true
	}
	return all
}

func zhAt(zh []standard, k int) []float64 {
	out := make([]float64, len(zh))
	for i := range zh {
		out[i] = num0(zh[i].z[k])
	}
	return out
}

// num0 is a number a report can hold: zero for one that is not, as a multiple
// with no line in the band has no score.
func num0(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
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
	err = parallel(ctx, nChunks, func(ci int) {
		numC[ci], denC[ci] = fs.scanFrames(l, shiftsMs, jLo+ci*chunk, min(jHi+1, jLo+(ci+1)*chunk))
	})
	if err != nil {
		return nil, nil, err
	}
	for ci := range numC {
		for si := range num {
			num[si] += numC[ci][si]
			den[si] += denC[ci][si]
		}
	}
	return num, den, nil
}

// scanFrames is the weighted sum of levels, and the weight, at each shift over
// the frames lo to hi of the recording.
func (fs *fineScan) scanFrames(l *toneLog, shiftsMs []int64, lo, hi int) (n, d []float64) {
	h := fs.p.Header
	w := newWhitener(fs.p, poolTol)
	row := make([]float32, h.Bins)
	n, d = make([]float64, len(shiftsMs)), make([]float64, len(shiftsMs))
	for j := lo; j < hi; j++ {
		w.whiten(j, row)
		w.pool(row)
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
					if b := lineBin(rot, hh+1, h.BinHz, h.Bins); wh != 0 && b >= 0 {
						n[si] += wh * float64(row[b])
						d[si] += wh
					}
				}
			}
		}
	}
	return n, d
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
	all := make([]int, len(fs.logs))
	for i := range all {
		all[i] = i
	}
	var fits []finePeak
	best := -1
	for _, k := range pk {
		fp, err := fs.fitAround(ctx, all, int64(math.Round(shiftMs(s0Ms, step, k))), fineHalfS, zw)
		if err != nil {
			return nil, err
		}
		fits = append(fits, fp)
		cand := candidate{CoarseZ: zw.z[k]}
		if fp.ok {
			cand.StartMs, cand.FineZ = fp.start, fp.z
			if best < 0 || fp.z > fits[best].z {
				best = len(fits) - 1
			}
		}
		sess.Candidates = append(sess.Candidates, cand)
	}
	if best < 0 {
		return nil, errNoShift
	}
	w := fits[best]
	sess.StartMs, sess.ScoreZ, sess.SigmaMs, sess.ScoreDB = w.start, w.z, w.sigmaMs, w.height
	// The margin is over the best other of the peaks, each fitted as finely as
	// this one and more than two seconds from it, so the two are read alike.
	sess.MarginZ = math.Inf(1)
	for i, fp := range fits {
		if i != best && fp.ok && (math.IsInf(sess.MarginZ, 1) || w.z-fp.z < sess.MarginZ) {
			sess.MarginZ, sess.RunnerUpMs = w.z-fp.z, fp.start
		}
	}
	return sess, nil
}

// finePeak is a fine fit's best shift, read against a coarse curve.
type finePeak struct {
	ok bool
	// start is the shift in milliseconds on the radio clock, z its standard score
	// over the curve it is read against, height its mean level and sigmaMs the
	// position error from the sharpness of the peak. index is where the peak is in
	// the window, in steps from its first shift, and half the window's size in steps.
	start, z, height, sigmaMs float64
	index, half               float64
}

// fitAround fits the logs lis together, finely, in a window of half seconds
// either side of centre, and reads the peak against the coarse curve ref. The
// fine fit's count is of lines at the full frame rate, so it is scaled to the
// coarse curve's before it is read against it.
func (fs *fineScan) fitAround(ctx context.Context, lis []int, centre int64, half float64, ref standard) (finePeak, error) {
	n := int(half/toneFineStepS + 1e-9)
	shifts := make([]int64, 0, 2*n+1)
	for i := -n; i <= n; i++ {
		shifts = append(shifts, centre+int64(math.Round(float64(i)*toneFineStepS*1000)))
	}
	num, den := make([]float64, len(shifts)), make([]float64, len(shifts))
	for _, li := range lis {
		nl, dl, err := fs.scan(ctx, li, shifts)
		if err != nil {
			return finePeak{}, err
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
	bi := max(0, min(len(den)-1, int(math.Round(at/toneFineStepS))))
	if !ok || den[bi] <= 0 {
		return finePeak{}, nil
	}
	lines := den[bi] / float64(fs.decim)
	fp := finePeak{ok: true, start: float64(shifts[0]) + at*1000, height: height, index: at / toneFineStepS, half: float64(n)}
	fp.z = (height - ref.med) * math.Sqrt(lines/ref.cntRef) / ref.sd
	if fm := height - ref.med; curv > 0 && fm > 0 {
		fp.sigmaMs = ref.sd * math.Sqrt(ref.cntRef/lines) / math.Sqrt(curv*fm) * 1000
	}
	return fp, nil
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
