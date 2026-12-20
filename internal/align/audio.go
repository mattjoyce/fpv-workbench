package align

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// MethodMotorTone places a recording on a blackbox log by the tone its motors
// make: the rotation each logged eRPM predicts, and its multiples, found in the
// recording's spectrum.
const MethodMotorTone = "motor-tone-fit"

// AudioJob is the job name of a recording's result.
const AudioJob = "audio-align"

// The bars a fit must clear to place a recording, and where they come from. They
// are provisional, as the clip bars are: set on 12-12's recording and its logs,
// and checked against the hold-out of 12-06 and a negative control (a recording
// fitted to another session's logs), which the parity test reads again on every
// run and fails if either nears a bar. The true session fits stand at 14 (12-06,
// the weakest) to 31 (12-12) with margins of 11 to 28; the best wrong fits seen
// stand at 3 to 4.3 with margins under 1; the bars sit between. Scores are in robust
// standard deviations over the median of the lag curve; the session's is on the
// coarse curve, a log's on the shifts within a minute of the session's fit.
const (
	// minSessionZ and minSessionMargin are what the fit of all the logs together
	// must clear: its own score, and its margin over the best other place.
	minSessionZ      = 8.0
	minSessionMargin = 3.0
	// minLogZ and minLogMargin are the same for one log on its own.
	minLogZ      = 4.0
	minLogMargin = 1.5
	// highSessionMargin is the margin a high-confidence placement needs.
	highSessionMargin = 6.0
)

// AudioBars are the bars, reported with every result so that a reader sees what
// a placement was held to.
type AudioBars struct {
	MinSessionZ       float64 `json:"min_session_z"`
	MinSessionMargin  float64 `json:"min_session_margin_z"`
	MinLogZ           float64 `json:"min_log_z"`
	MinLogMargin      float64 `json:"min_log_margin_z"`
	HighSessionMargin float64 `json:"high_session_margin_z"`
	MinOverlapS       float64 `json:"min_overlap_s"`
}

func audioBars() AudioBars {
	return AudioBars{minSessionZ, minSessionMargin, minLogZ, minLogMargin, highSessionMargin, minOverlapS}
}

// AudioPlacement is where one recording sits on one blackbox log, and through that
// log's own placement on the radio's clock. It is a value: nothing edits it.
// Version 4 of the placement schema added it.
type AudioPlacement struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	// File and SHA256 are the recording, and Reference* the blackbox log it is
	// placed on.
	File            string `json:"file"`
	SHA256          string `json:"sha256"`
	ReferenceFile   string `json:"reference_file"`
	ReferenceSHA256 string `json:"reference_sha256"`
	ReferenceLog    int    `json:"reference_log"`
	// RadioFile is the radio log the blackbox log was paired with.
	RadioFile string `json:"radio_file"`
	// Start is the recording's first sample on the radio clock, as text and as
	// StartMs, which are the radio's wall clock read as if it were UTC, as a
	// blackbox placement's are. It puts the recording in step with the motors:
	// the sound's travel time, which is its distance over 343 m/s, is in it as
	// its mean over the block that was fitted, and the recorder's true first
	// sample is later by that mean.
	Start   string `json:"start"`
	StartMs int64  `json:"start_ms"`
	// OffsetMs is the recording's first sample less the log's first frame, as a
	// signed integer: the offset analysis.placement carries.
	OffsetMs int64 `json:"offset_ms"`
	// UncertaintyMs bounds OffsetMs in whole milliseconds, rounded up: the largest
	// of three standard deviations of the fit (from the sharpness of its peak),
	// the spread of the logs' fits and half a hop, and the recorder's clock over
	// the distance to the middle of the block fitted. ChainUncertaintyMs adds the
	// log's own, and is absent when that is unknown.
	UncertaintyMs      int64  `json:"uncertainty_ms"`
	ChainUncertaintyMs *int64 `json:"chain_uncertainty_ms,omitempty"`
	// ReferenceStartMs, ReferenceOffsetMs, ReferenceMethod and
	// ReferenceUncertaintyMs are the log's own placement, the link of the chain.
	ReferenceStartMs       int64  `json:"reference_start_ms"`
	ReferenceOffsetMs      int64  `json:"reference_offset_ms"`
	ReferenceMethod        string `json:"reference_method"`
	ReferenceUncertaintyMs *int64 `json:"reference_uncertainty_ms,omitempty"`
	Method                 string `json:"method"`
	// Correlation is the normalised correlation, from -1 to 1, of the whitened
	// spectrum with the weighted comb at the fit, over this log's frames.
	Correlation float64 `json:"correlation"`
	// ScoreZ is how far the log's fit stands above the median of the lag curve
	// near it, in robust standard deviations, MarginZ how far above the best
	// other shift more than two seconds away, which is RunnerUpOffsetMs.
	ScoreZ           float64  `json:"score_z"`
	MarginZ          float64  `json:"margin_z"`
	RunnerUpOffsetMs *int64   `json:"runner_up_offset_ms,omitempty"`
	SessionScoreZ    float64  `json:"session_score_z"`
	SessionMarginZ   float64  `json:"session_margin_z"`
	ResidualPct      *float64 `json:"residual_pct,omitempty"`
	AudibleShare     float64  `json:"audible_share"`
	OverlapS         float64  `json:"overlap_s"`
	RatePPM          *float64 `json:"rate_ppm,omitempty"`
	RateBasis        string   `json:"rate_basis"`
	HeaderOffsetMs   *int64   `json:"header_offset_ms,omitempty"`
	Confidence       string   `json:"confidence"`
	Notes            []string `json:"notes"`
}

// AudioLog says what became of one log in the fit of a recording.
type AudioLog struct {
	File string `json:"file"`
	Log  int    `json:"log"`
	// InFit says the log was in the prediction. Tried says it was fitted on its
	// own, Placed that its fit cleared the bars, and Why says what stopped it.
	InFit    bool    `json:"in_fit"`
	Tried    bool    `json:"tried"`
	Placed   bool    `json:"placed"`
	Why      string  `json:"why,omitempty"`
	OverlapS float64 `json:"overlap_s"`
	StartMs  *int64  `json:"start_ms,omitempty"`
	ScoreZ   float64 `json:"score_z"`
	MarginZ  float64 `json:"margin_z"`
}

// AudioSearch says how the recording was looked for on the radio clock.
type AudioSearch struct {
	// FromMs and ToMs bound the recording's start on the radio clock, as the radio's
	// wall clock read as UTC, and Shifts is how many were tried at StepMs, those
	// that leave MinOverlapS of armed flight inside the recording.
	FromMs      int64   `json:"from_ms"`
	ToMs        int64   `json:"to_ms"`
	StepMs      int     `json:"step_ms"`
	Shifts      int     `json:"shifts"`
	Tried       int     `json:"shifts_tried"`
	SpanS       float64 `json:"span_s"`
	MinOverlapS float64 `json:"min_overlap_s"`
}

// AudioSummary is what became of a recording.
type AudioSummary struct {
	// Outcome is "placed" or "unplaced". Reason is the code of an unplaced
	// recording (see the Reason constants) and Detail says it in words.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
	// HeaderStart is the recorder's own date and time reference, which is never
	// an input to the fit, and HeaderOffsetMs is the header's start less the
	// placed one, which tracks the recorder's clock from session to session.
	HeaderStart    string `json:"header_start,omitempty"`
	HeaderStartMs  *int64 `json:"header_start_ms,omitempty"`
	HeaderOffsetMs *int64 `json:"header_offset_ms,omitempty"`
	// Start and StartMs are the recording's first sample on the radio clock by the
	// placement with the least chain uncertainty, FromFile the log it is from.
	Start    string `json:"start,omitempty"`
	StartMs  int64  `json:"start_ms,omitempty"`
	FromFile string `json:"from_file,omitempty"`
	FromLog  int    `json:"from_log,omitempty"`
	// SpreadMs is how far apart the placements put the recording's start, which
	// is the fit's own check on itself. It is absent when one log placed it.
	SpreadMs   *int64 `json:"spread_ms,omitempty"`
	Confidence string `json:"confidence,omitempty"`
	// Recording is what the file says of itself.
	Recording AudioFormat  `json:"recording"`
	Search    *AudioSearch `json:"search,omitempty"`
	Session   *AudioFit    `json:"session_fit,omitempty"`
	// Harmonics is the fitted weight of each multiple of the rotation, and
	// Continuous the best multiples of it found in a scan of every twentieth
	// from a half to twelve and a half.
	Harmonics  []harmonicFit `json:"harmonics,omitempty"`
	Continuous []float64     `json:"continuous_multiples,omitempty"`
	// PolePairs is the pairs of poles the rotation was made with, and PolesFrom
	// says where they came from.
	PolePairs int        `json:"pole_pairs,omitempty"`
	PolesFrom string     `json:"poles_from,omitempty"`
	Logs      []AudioLog `json:"logs"`
	Bars      AudioBars  `json:"bars"`
}

// AudioFormat is the recording's format and length, as the file's header has them.
type AudioFormat struct {
	DurationS  float64 `json:"duration_s"`
	SampleRate int     `json:"sample_rate"`
	Channels   int     `json:"channels"`
	Bits       int     `json:"bits_per_sample"`
}

// Codec is the name ffprobe gives the samples: pcm_s24le for 24 bits.
func (f AudioFormat) Codec() string { return fmt.Sprintf("pcm_s%dle", f.Bits) }

// AudioFit is the fit of all the logs together.
type AudioFit struct {
	StartMs      float64     `json:"start_ms"`
	ScoreZ       float64     `json:"score_z"`
	MarginZ      float64     `json:"margin_z"`
	RunnerUpMs   float64     `json:"runner_up_start_ms"`
	ScoreDB      float64     `json:"score_db"`
	MedianDB     float64     `json:"median_db"`
	SigmaMs      float64     `json:"sigma_ms"`
	Correlation  float64     `json:"correlation"`
	AudibleShare float64     `json:"audible_share"`
	ResidualPct  *float64    `json:"residual_pct,omitempty"`
	OverlapS     float64     `json:"armed_overlap_s"`
	Candidates   []candidate `json:"candidates"`
}

var errNoERPM = errors.New("no eRPM")

// newToneLog reads a log's rotation, each motor's, from its eRPM and the poles
// its header names. Nothing here assumes a count of poles or of blades.
func newToneLog(b *box, pl Placement) (*toneLog, error) {
	poles, err := strconv.Atoi(b.log.Info["motor_poles"])
	if err != nil || poles < 2 || poles%2 != 0 {
		return nil, fmt.Errorf("%w: the log header names no usable motor_poles (%q), so eRPM cannot be turned into rotation", errNoERPM, b.log.Info["motor_poles"])
	}
	tc, ok := b.log.Column("time_us")
	if !ok || len(tc.Data) < 2 {
		return nil, errors.New("the log has no time column")
	}
	var cols [4]traces.Column
	for m := range cols {
		c, ok := b.log.Column("erpm_" + strconv.Itoa(m))
		if !ok || len(c.Data) != len(tc.Data) {
			return nil, fmt.Errorf("%w: the log has no erpm_%d column", errNoERPM, m)
		}
		cols[m] = c
	}
	pairs := float64(poles / 2)
	n := len(tc.Data)
	dur := float64(tc.Data[n-1]-tc.Data[0]) / 1e6
	if dur <= 0 {
		return nil, errors.New("the log has no duration")
	}
	l := &toneLog{key: b.key(), startMs: pl.StartMs, durS: dur}
	g := int(dur/rotStepS) + 2
	moved := false
	for m := range cols {
		l.rot[m] = make([]float32, g)
		rows := 0
		for i := 0; i < g; i++ {
			t := float64(i) * rotStepS
			// The rows either side of t, by time since the first.
			for rows+1 < n && float64(tc.Data[rows+1]-tc.Data[0])/1e6 < t {
				rows++
			}
			a := rotHz(cols[m].Data[rows], pairs)
			bb := a
			var ta, tb float64 = float64(tc.Data[rows]-tc.Data[0]) / 1e6, 0
			if rows+1 < n {
				bb = rotHz(cols[m].Data[rows+1], pairs)
				tb = float64(tc.Data[rows+1]-tc.Data[0]) / 1e6
			}
			v := a
			switch {
			case a == 0 || bb == 0:
				v = 0
			case tb > ta:
				v = a + (bb-a)*(t-ta)/(tb-ta)
			}
			l.rot[m][i] = float32(v)
			moved = moved || v >= minRotHz
		}
	}
	if !moved {
		return nil, fmt.Errorf("%w: the eRPM is zero in every row, as with bidirectional DShot off", errNoERPM)
	}
	return l, nil
}

// rotHz is a motor's rotation from the logged eRPM, which counts hundreds of
// electrical revolutions a minute, and the pairs of poles. A cell with no
// reading is zero.
func rotHz(erpm100 int64, pairs float64) float64 {
	if erpm100 == traces.Missing || erpm100 <= 0 {
		return 0
	}
	return float64(erpm100) * 100 / 60 / pairs
}

// placeAudioResult writes what became of a recording into its result. A
// recording that is not placed is an answer, with its reason, and not a failed
// file.
func (in input) placeAudioResult(ctx context.Context, res *Result, f loaded, logs []clipBox) {
	res.Status = StatusOK
	if f.spec == nil {
		res.Status, res.Reason = StatusFailed, "the spectrum was not read"
		return
	}
	spec := *f.spec
	sum := AudioSummary{Outcome: "unplaced", Logs: []AudioLog{}, Bars: audioBars(),
		Recording: AudioFormat{DurationS: round(spec.DurationS(), 3), SampleRate: spec.Recording.SampleRate, Channels: spec.Recording.Channels, Bits: spec.Recording.BitsPerSample}}
	hdr, hasHeader := spec.Recording.StartTime()
	if hasHeader {
		ms := hdr.UnixMilli()
		sum.HeaderStart, sum.HeaderStartMs = clock(ms, in.offset), &ms
	}
	res.Audio = &sum
	// Which logs can be predicted.
	var tl []*toneLog
	var cb []clipBox
	var poles string
	for _, c := range logs {
		sum.Logs = append(sum.Logs, AudioLog{File: c.box.file, Log: c.box.index})
		t, err := newToneLog(c.box, c.pl)
		if err != nil {
			sum.Logs[len(sum.Logs)-1].Why = err.Error()
			continue
		}
		poles = c.box.log.Info["motor_poles"]
		sum.Logs[len(sum.Logs)-1].InFit = true
		tl = append(tl, t)
		cb = append(cb, c)
	}
	if poles != "" {
		pn, _ := strconv.Atoi(poles)
		sum.PolePairs, sum.PolesFrom = pn/2, fmt.Sprintf("motor_poles %s in the blackbox log header", poles)
	}
	switch {
	case spec.DurationS() < minOverlapS:
		sum.Reason = ReasonTooShort
		sum.Detail = fmt.Sprintf("the recording is %.1f s long, and %.0f s of armed flight is the least a fit can be told from chance over", spec.DurationS(), minOverlapS)
		return
	case len(logs) == 0:
		sum.Reason, sum.Detail = ReasonNoArmOverlap, "no blackbox log is placed on the radio clock, so no armed flight is known to lay the recording over"
		return
	case len(tl) == 0:
		sum.Reason = ReasonNoERPM
		sum.Detail = "no log of the session gives a motor's speed: " + sum.Logs[0].Why
		return
	}
	r, err := fitTone(ctx, prepare(spec), tl)
	if err != nil {
		res.Audio = nil
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			res.Status, res.Reason, res.RetryMayHelp = StatusSkipped, "interrupted: "+err.Error(), true
			return
		}
		// The fit failed on what it was given, which a retry does not change.
		res.Status, res.Reason = StatusFailed, "the fit of the recording failed: "+err.Error()
		return
	}
	in.audioOutcome(res, &sum, spec, r, cb, tl, hasHeader)
}

// audioOutcome turns the fit into placements and a summary.
func (in input) audioOutcome(res *Result, sum *AudioSummary, spec spectrum.File, r toneResult, cb []clipBox, tl []*toneLog, hasHeader bool) {
	sum.Search = searchSummary(r)
	sum.Harmonics, sum.Continuous = r.Harmonics, r.Continuous
	if r.Session != nil {
		sum.Session = sessionSummary(r.Session)
	}
	if r.Reason != "" {
		sum.Reason, sum.Detail = r.Reason, r.Detail
		return
	}
	s := r.Session
	placed := judgeLogFits(sum, r.Logs, tl)
	switch {
	case s.ScoreZ < minSessionZ || s.MarginZ < minSessionMargin:
		sum.Reason = ReasonNoToneFit
		sum.Detail = fmt.Sprintf("the best fit of all the logs stands %.1f standard deviations over the lag curve and %.1f over the best other place, and the bars are %.1f and %.1f; the tone was not heard well enough to place the recording (it was audible in %.0f%% of the armed frames)",
			s.ScoreZ, finite(s.MarginZ), minSessionZ, minSessionMargin, s.Audible*100)
		return
	case len(placed) == 0:
		sum.Reason = ReasonNoToneFit
		sum.Detail = "the fit of all the logs clears its bars, but no log's own fit does, so no placement stands on a single log's evidence"
		return
	}
	// A log that puts the recording where the others do not is left out and says
	// so, and does not widen the others' uncertainty. With no majority nothing
	// is trusted.
	halfHop := spectrum.Hop / float64(spec.SampleRate) * 1000 / 2
	kept, noMajority := rejectOutliers(sum, placed, tl, halfHop)
	// Drift, and the placements.
	rate, ppm := recorderRate(kept)
	lo, hi := kept[0].StartMs, kept[0].StartMs
	for _, lf := range kept {
		lo, hi = min(lo, lf.StartMs), max(hi, lf.StartMs)
	}
	spread := hi - lo
	var pls []AudioPlacement
	var own []int64
	for _, lf := range kept {
		pls = append(pls, in.audioPlacement(res, spec, cb[lf.li], lf, s, spread, rate, ppm, hasHeader))
		own = append(own, ownUncertaintyMs(lf, clockAllowance(ppm), halfHop))
	}
	conf, note := audioConfidence(pls, own, s.MarginZ, noMajority)
	for i := range pls {
		pls[i].Confidence = conf
		if note != "" {
			pls[i].Notes = append(pls[i].Notes, note)
		}
	}
	res.AudioPlacements = pls
	sum.placed(pls, conf, note, spread, hasHeader)
}

// placed writes a placement of the recording into its summary: the one of least
// chain uncertainty, how far the logs spread and the header's error.
func (sum *AudioSummary) placed(pls []AudioPlacement, conf, note string, spread float64, hasHeader bool) {
	best := slices.MinFunc(pls, func(a, b AudioPlacement) int {
		return cmp.Or(cmp.Compare(audioChain(a), audioChain(b)), cmp.Compare(b.ScoreZ, a.ScoreZ), cmp.Compare(a.ReferenceFile, b.ReferenceFile), cmp.Compare(a.ReferenceLog, b.ReferenceLog))
	})
	sum.Outcome, sum.Confidence = "placed", conf
	sum.Start, sum.StartMs, sum.FromFile, sum.FromLog = best.Start, best.StartMs, best.ReferenceFile, best.ReferenceLog
	if len(pls) > 1 {
		sp := int64(math.Round(spread))
		sum.SpreadMs = &sp
	}
	if hasHeader && sum.HeaderStartMs != nil {
		off := *sum.HeaderStartMs - best.StartMs
		sum.HeaderOffsetMs = &off
	}
	if conf == Low {
		sum.Outcome, sum.Reason = "unplaced", ReasonNoToneFit
		sum.Detail = note
	}
}

// searchSummary says how far, and in what step, the recording was looked for.
func searchSummary(r toneResult) *AudioSearch {
	step := int(math.Round(r.StepS * 1000))
	se := &AudioSearch{FromMs: r.S0Ms, ToMs: r.S0Ms + int64(step)*int64(max(0, r.Shifts-1)), StepMs: step, Shifts: r.Shifts, MinOverlapS: minOverlapS}
	se.SpanS = float64(se.ToMs-se.FromMs) / 1000
	if r.Session != nil {
		se.Tried = r.Session.Tried
	}
	return se
}

// sessionSummary is the fit of all the logs as the report has it.
func sessionSummary(s *sessionFit) *AudioFit {
	fit := &AudioFit{StartMs: s.StartMs, ScoreZ: round(s.ScoreZ, 2), MarginZ: round(finite(s.MarginZ), 2), RunnerUpMs: s.RunnerUpMs, ScoreDB: round(s.ScoreDB, 3), MedianDB: round(s.MedianDB, 3),
		SigmaMs: round(s.SigmaMs, 1), Correlation: round(s.Correlation, 4), AudibleShare: round(s.Audible, 3), OverlapS: round(s.OverlapS, 1), Candidates: s.Candidates}
	if s.ResidualPct != nil {
		v := round(*s.ResidualPct, 2)
		fit.ResidualPct = &v
	}
	return fit
}

// judgeLogFits records every log's own fit in the summary and returns those that
// cleared their bars.
func judgeLogFits(sum *AudioSummary, fits []logFit, tl []*toneLog) []logFit {
	idx := map[boxKey]int{}
	for i, l := range sum.Logs {
		idx[boxKey{l.File, l.Log}] = i
	}
	var placed []logFit
	for _, lf := range fits {
		al := &sum.Logs[idx[tl[lf.li].key]]
		al.OverlapS = round(lf.OverlapS, 1)
		al.Tried, al.Why = lf.Tried, lf.Why
		if !lf.Tried {
			continue
		}
		ms := int64(math.Round(lf.StartMs))
		al.StartMs = &ms
		al.ScoreZ, al.MarginZ = round(lf.ScoreZ, 2), round(finite(lf.MarginZ), 2)
		switch {
		case !lf.Peak:
			al.Why = "the log's best shift is at the edge of the second either side of the session's fit, so it is not a peak"
		case lf.ScoreZ < minLogZ:
			al.Why = fmt.Sprintf("the log's fit stands %.1f over its lag curve, under the %.1f the bar asks", lf.ScoreZ, minLogZ)
		case lf.MarginZ < minLogMargin:
			al.Why = fmt.Sprintf("the log's fit stands only %.1f over the best other place, under the %.1f the bar asks", lf.MarginZ, minLogMargin)
		default:
			al.Placed = true
			placed = append(placed, lf)
		}
	}
	return placed
}

// ownUncertaintyMs is how far a log's fit can say the recording starts: three
// standard deviations of the fit or half a hop, and the recorder's clock over
// the distance to the middle of the block fitted. It leaves out the spread of
// the logs, which is how far they disagree and so cannot be what they are
// tested against.
func ownUncertaintyMs(lf logFit, allowance, halfHopMs float64) int64 {
	return int64(math.Ceil(math.Max(3*lf.SigmaMs, halfHopMs))) + int64(math.Ceil(allowance*lf.MidS))
}

// clockAllowance is the milliseconds a second the recorder's clock may be out.
func clockAllowance(ppm *float64) float64 {
	if ppm != nil {
		return 0.02
	}
	return 0.05
}

// rejectOutliers drops each placed log whose start is further from the median
// of the starts than its own uncertainty and the median uncertainty together,
// marks it in the summary, and says whether the logs that remain are not the
// majority.
func rejectOutliers(sum *AudioSummary, placed []logFit, tl []*toneLog, halfHop float64) (kept []logFit, noMajority bool) {
	if len(placed) < 3 {
		return placed, false
	}
	starts := make([]float64, len(placed))
	owns := make([]float64, len(placed))
	for i, lf := range placed {
		starts[i], owns[i] = lf.StartMs, float64(ownUncertaintyMs(lf, clockAllowance(nil), halfHop))
	}
	med, _ := robust(starts)
	medOwn, _ := robust(owns)
	idx := map[boxKey]int{}
	for i, l := range sum.Logs {
		idx[boxKey{l.File, l.Log}] = i
	}
	for i, lf := range placed {
		if math.Abs(lf.StartMs-med) <= owns[i]+medOwn {
			kept = append(kept, lf)
			continue
		}
		al := &sum.Logs[idx[tl[lf.li].key]]
		al.Placed = false
		al.Why = fmt.Sprintf("the log puts the recording %.0f ms from where most logs do (the median), more than its own uncertainty of %.0f ms and theirs of %.0f ms allow, so it is left out", lf.StartMs-med, owns[i], medOwn)
	}
	if len(kept)*2 <= len(placed) {
		return placed, true
	}
	return kept, false
}

// audioConfidence says how sure the placement is. The logs must agree within
// what each says it can tell, its own uncertainty, which leaves out their spread.
func audioConfidence(pls []AudioPlacement, own []int64, sessionMargin float64, noMajority bool) (conf, note string) {
	if noMajority {
		return Low, "no majority of the logs agree where the recording starts"
	}
	for i := range pls {
		for j := i + 1; j < len(pls); j++ {
			if math.Abs(float64(pls[i].StartMs-pls[j].StartMs)) > float64(own[i]+own[j]) {
				return Low, "the logs' fits disagree by more than their uncertainties allow"
			}
		}
	}
	if len(pls) >= 2 && sessionMargin >= highSessionMargin {
		return High, ""
	}
	return Medium, ""
}

func audioChain(p AudioPlacement) int64 {
	if p.ChainUncertaintyMs == nil {
		return math.MaxInt64
	}
	return *p.ChainUncertaintyMs
}

// finite stands in for a margin that is not known, where there is no other peak.
func finite(v float64) float64 {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 999
	}
	return v
}

// recorderRate settles the recorder's clock from the logs' fits when logs at
// least 600 s apart in the recording are explained by a line and are not by a
// constant. It returns the radio seconds that pass for each second of the
// recording, and its difference from one in parts per million, or nil for a
// clock that is taken to be true.
func recorderRate(fits []logFit) (rate float64, ppm *float64) {
	if len(fits) < 2 {
		return 1, nil
	}
	tmin, tmax := math.Inf(1), math.Inf(-1)
	for _, f := range fits {
		tmin, tmax = math.Min(tmin, f.MidS), math.Max(tmax, f.MidS)
	}
	if tmax-tmin < 600 {
		return 1, nil
	}
	var n, st, ss, stt, sts float64
	for _, f := range fits {
		n++
		st += f.MidS
		ss += f.StartMs
		stt += f.MidS * f.MidS
		sts += f.MidS * f.StartMs
	}
	den := n*stt - st*st
	if den == 0 {
		return 1, nil
	}
	slope := (n*sts - st*ss) / den // milliseconds of the radio's clock for each second of the recording's
	icpt := (ss - slope*st) / n
	mean := ss / n
	var rssLine, rssConst, uMax float64
	for _, f := range fits {
		rssLine += sq(f.StartMs - (icpt + slope*f.MidS))
		rssConst += sq(f.StartMs - mean)
		uMax = math.Max(uMax, f.SigmaMs*3)
	}
	// The line must change the starts over the span by more than the fits can
	// tell, and must leave far less unexplained than a constant does.
	if math.Abs(slope)*(tmax-tmin) < 2*math.Max(uMax, 13) || rssLine > 0.5*rssConst {
		return 1, nil
	}
	v := slope * 1000
	return 1 + slope/1000, &v
}

// audioPlacement builds the placement of the recording on one log.
func (in input) audioPlacement(res *Result, spec spectrum.File, c clipBox, lf logFit, s *sessionFit, spread, rate float64, ppm *float64, hasHeader bool) AudioPlacement {
	allowance := clockAllowance(ppm)
	basis := BasisAssumed
	start := lf.StartMs
	if ppm != nil {
		basis = BasisFit
		// The line's value at the recording's start is what every log gives.
		start = lf.StartMs - (rate-1)*1000*lf.MidS
	}
	startMs := int64(math.Round(start))
	// Its own uncertainty, widened by how far the logs spread.
	halfHop := spectrum.Hop / float64(spec.SampleRate) * 1000 / 2
	u := int64(math.Ceil(math.Max(3*lf.SigmaMs, math.Max(spread, halfHop)))) + int64(math.Ceil(allowance*lf.MidS))
	p := AudioPlacement{
		Schema: PlacementSchema, Kind: "audio", File: res.File, SHA256: res.SHA256,
		ReferenceFile: c.box.file, ReferenceSHA256: c.box.sha, ReferenceLog: c.box.index, RadioFile: c.pl.RadioFile,
		StartMs: startMs, OffsetMs: startMs - c.pl.StartMs, UncertaintyMs: u,
		ReferenceStartMs: c.pl.StartMs, ReferenceOffsetMs: c.pl.OffsetMs, ReferenceMethod: c.pl.Method, ReferenceUncertaintyMs: c.pl.UncertaintyMs,
		Method: MethodMotorTone, Correlation: round(lf.Correlation, 4), ScoreZ: round(lf.ScoreZ, 2), MarginZ: round(finite(lf.MarginZ), 2),
		SessionScoreZ: round(s.ScoreZ, 2), SessionMarginZ: round(finite(s.MarginZ), 2), AudibleShare: round(lf.Audible, 3), OverlapS: round(lf.OverlapS, 1),
		RateBasis: basis, Notes: []string{},
	}
	p.Start = clock(p.StartMs, in.offset)
	if lf.RunnerUpMs != 0 {
		r := int64(math.Round(lf.RunnerUpMs)) - c.pl.StartMs
		p.RunnerUpOffsetMs = &r
	}
	if lf.ResidualPct != nil {
		v := round(*lf.ResidualPct, 2)
		p.ResidualPct = &v
	}
	if ppm != nil {
		v := round(*ppm, 1)
		p.RatePPM = &v
	}
	if c.pl.UncertaintyMs != nil {
		ch := u + *c.pl.UncertaintyMs
		p.ChainUncertaintyMs = &ch
	}
	if hasHeader {
		if t, ok := spec.Recording.StartTime(); ok {
			off := t.UnixMilli() - startMs
			p.HeaderOffsetMs = &off
		}
	}
	p.Notes = append(p.Notes,
		"the offset puts the sound in step with the motors, which is what playing it beside the video wants; the sound's travel time (its distance over 343 m/s, 30 to 300 ms for 10 to 100 m) is in it as its mean over the fitted block, and the recorder's true first sample is later by that mean, which this method cannot measure without the range",
		"the recorder's own clock is not an input to the fit; header_offset_ms is the header's start less this placement's, so the clock is tracked across sessions without being trusted")
	if ppm == nil {
		p.Notes = append(p.Notes, "the recorder's clock rate is taken to be true, and the uncertainty carries 0.05 ms for each second from the middle of the block fitted to the recording's start")
	}
	return p
}

func sq(x float64) float64 { return x * x }
