package align

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// MethodGyroMotion places a clip on a blackbox log by fitting the turning of the
// camera, measured in the pictures, to the turning of the craft, measured by the
// gyro.
const MethodGyroMotion = "gyro-motion-fit"

// Reason codes of a clip that was not placed. They are slugs so that they can
// travel as the reason of an unplaced analysis.placement.
const (
	// ReasonNoPack: the pictures show nothing, so there was no flight to fit.
	ReasonNoPack = "no-pack-connected"
	// ReasonNoLog: no blackbox log is long enough to fit the clip to.
	ReasonNoLog = "no-log-long-enough"
	// ReasonNoFit: no log fits the clip well enough to place it.
	ReasonNoFit = "no-log-fits"
	// ReasonFitsDisagree: logs fit the clip at different starts, and none of the
	// starts has clearly more behind it.
	ReasonFitsDisagree = "fits-disagree"
	// ReasonOtherStart is the reason of a fit, not of a clip: it puts the clip's
	// start away from where the clip's other fits put it.
	ReasonOtherStart = "disagrees-with-clip"
)

// The bars a fit must clear to place a clip, and the evidence for them. They were
// set on the 12-12 clips and logs, so they are measured on one session and not
// proved: the clips' true fits on logs of 20 s or more have a correlation of 0.80
// to 0.98 (all but two over 0.86) and a margin of 0.30 to 0.62 (0.08 for one),
// and the best of the wrong pairs has a correlation of 0.74 and a margin of 0.18.
// The negative control in the parity test reads the wrong pairs again on every
// run and fails if one nears a bar.
const (
	// minFitCorr is the weakest correlation of the picture's turning with the gyro
	// that places a clip on a log.
	minFitCorr = 0.85
	// minFitMargin is how far the fit's correlation must stand above the best fit
	// in another place in the same pair. A fit that no other place falls short of
	// is as likely to be chance as a match.
	minFitMargin = 0.20
	// minMotionPx is the least the picture may slide, frame to frame, over a fit that
	// places a clip by itself. With the craft still on the ground there is next to
	// nothing to explain, and a correlation is a share of what there is, so a still
	// stretch can fit a log well by chance. Measured over the sessions to 2027-01-01,
	// four placements had 0.08 to 0.12 px and the rest 0.31 or more. Three of the four
	// were false, two by minutes against the clip's other log. The fourth agreed with
	// two other logs, which is what joinNear is for.
	minMotionPx = 0.2
	// sameStartMs is how far apart two fits may put a clip's start and still be about
	// the same start. True placements of one clip have agreed to 256 ms.
	sameStartMs = 1000
	// clearlyMore is how many times the seconds of log one start needs behind it to
	// be taken over another.
	clearlyMore = 2.0
	// minLogS is the shortest log a clip is fitted to. Over a few seconds some part
	// of any clip fits the log by chance, and the bars above cannot tell it from the
	// match, so a short log is not tried. A clip with only short logs is not placed.
	minLogS = 20.0
	// minPictureContrast is the spread of grey levels, of 255, below which the
	// pictures show nothing: a camera with no power, so no flight, such as a clip
	// recorded with no pack connected. A real scene has 30 or more.
	minPictureContrast = 5.0
	// rateAllowanceMsPerS is how much the clip's clock rate is trusted when the data
	// settled it: a log that far from the clip's start in seconds adds this many
	// milliseconds a second to the placement's uncertainty. The two logs furthest
	// apart in a clip agree with each other to 0.03 ms a second. When the data did not
	// settle it the allowance is rateUnsettledMsPerS, the whole difference between
	// the two clocks.
	rateAllowanceMsPerS = 0.05
	rateUnsettledMsPerS = 1.0
	// rateInheritedMsPerS is the allowance for a clock taken from sister clips: the
	// recorder's clock is shared, but it is not measured on this clip.
	rateInheritedMsPerS = 0.2
	// rateGain is how much less of the picture's motion one clock must leave
	// unexplained than the other, as a ratio, for the data to settle the clock. On
	// the 12-12 logs of a minute or more it is 1.3 to 1.8 where the NTSC clock is
	// the clip's, and over a short log the two clocks differ by a few tens of
	// milliseconds and fit alike.
	rateGain = 1.25
	// highCorr and highMargin make a placement high confidence.
	highCorr   = 0.90
	highMargin = 0.30
)

// ClipPlacement is where one clip sits on one blackbox log, and through that
// log's own placement on the radio's clock. It is a value: nothing edits it.
// Version 3 of the placement schema added it.
type ClipPlacement struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	// File and SHA256 are the clip, and Reference* the blackbox log it is placed on.
	File            string `json:"file"`
	SHA256          string `json:"sha256"`
	ReferenceFile   string `json:"reference_file"`
	ReferenceSHA256 string `json:"reference_sha256"`
	ReferenceLog    int    `json:"reference_log"`
	// RadioFile is the radio log the blackbox log was paired with.
	RadioFile string `json:"radio_file"`
	// OffsetMs is the clip's first frame less the log's first frame, in
	// milliseconds, as a signed integer: the offset analysis.placement carries. It
	// is the offset at the start of the clip, at the clip's own clock rate (see
	// ClipRate), and it is what the picture shows. Anything the camera and the link
	// delay a picture by is in it, and this method cannot tell it from the fit.
	OffsetMs int64 `json:"offset_ms"`
	// UncertaintyMs bounds OffsetMs in whole milliseconds, rounded up, by the
	// method's own reckoning: the largest of one frame, three standard deviations
	// of the fit and BlockDeviationMs, and the allowance for the clip's clock rate
	// over the time between the clip's start and the log's.
	UncertaintyMs int64 `json:"uncertainty_ms"`
	// BlockDeviationMs is the most that a quarter of the overlap, fitted on its
	// own, puts the offset from the whole fit's, in milliseconds.
	BlockDeviationMs int64 `json:"block_deviation_ms"`
	// Start is the clip's first frame on the radio clock, derived by the chain: the
	// reference log's start plus OffsetMs. It is as in a blackbox placement, the
	// radio's wall clock as text and as StartMs.
	Start   string `json:"start"`
	StartMs int64  `json:"start_ms"`
	// ReferenceStartMs, ReferenceOffsetMs, ReferenceMethod and
	// ReferenceUncertaintyMs are the log's own placement, the link of the chain.
	ReferenceStartMs       int64  `json:"reference_start_ms"`
	ReferenceOffsetMs      int64  `json:"reference_offset_ms"`
	ReferenceMethod        string `json:"reference_method"`
	ReferenceUncertaintyMs *int64 `json:"reference_uncertainty_ms,omitempty"`
	// ChainUncertaintyMs is UncertaintyMs and the reference's added, or absent when
	// the reference's is unknown.
	ChainUncertaintyMs *int64 `json:"chain_uncertainty_ms,omitempty"`
	Method             string `json:"method"`
	// Correlation is the multiple correlation of the picture's three motions with
	// the gyro at the placement, after the worst fitting fifth of the samples is
	// left out. RunnerUpCorrelation is the best in any other place of the same
	// pair. ResidualPx is what the gyro does not explain of the picture's slide,
	// as the root mean square in pixels of the analysis width for one frame. They
	// keep full precision; the scale Anam wants is applied when a placement
	// becomes a fact (rung 3.3).
	Correlation         float64  `json:"correlation"`
	RunnerUpCorrelation *float64 `json:"runner_up_correlation,omitempty"`
	ResidualPx          float64  `json:"residual_px"`
	// ReferenceArmGapMs is how long before the log's first frame the flight
	// controller armed, from the log's sync beep, and absent when the log has none.
	// The OSD flight timer counts from the arm, so a reader that anchors on the timer
	// subtracts it from the log's start.
	ReferenceArmGapMs *int64 `json:"reference_arm_gap_ms,omitempty"`
	// ClipRate is how many seconds of the log pass for each second of the clip's
	// own clock: 1.001 for a recorder that stamps NTSC frames as 60 a second, and
	// 1 for a true clock. It is a model of the clip, chosen for the clip as a whole,
	// and ClipRateBasis says how.
	ClipRate      float64 `json:"clip_rate"`
	ClipRateBasis string  `json:"clip_rate_basis"`
	// OverlapS is how much of the log the clip covers, in seconds of the log.
	OverlapS   float64  `json:"overlap_s"`
	Confidence string   `json:"confidence"`
	Notes      []string `json:"notes"`
	// Joined says the fit does not clear the bars by itself and was taken because it
	// agrees with one that does. The clip's start is not quoted from it.
	Joined bool `json:"joined,omitempty"`
}

// ClipFit is one fit of a clip to one log, whether or not it placed the clip. It
// is what the negative control reads.
type ClipFit struct {
	File string `json:"file"`
	Log  int    `json:"log"`
	// Tried is false for a log that was not fitted, and Reason says why.
	Tried bool `json:"tried"`
	// Placed says whether this fit placed the clip.
	Placed      bool    `json:"placed"`
	Rate        float64 `json:"rate"`
	Correlation float64 `json:"correlation"`
	// RunnerUp and Margin are absent when no fit in another place was found, so the
	// margin is not known.
	RunnerUp *float64 `json:"runner_up_correlation,omitempty"`
	Margin   *float64 `json:"margin,omitempty"`
	// MotionPx is how much the picture slid, frame to frame, over the fit.
	MotionPx float64 `json:"motion_px,omitempty"`
	// Refused is the reason code of a fit that cleared the bars and was refused.
	Refused string `json:"refused,omitempty"`
	// SHA256 is the log's file, given for a refused fit, so that a placement held for
	// the pair can be found.
	SHA256   string  `json:"sha256,omitempty"`
	OverlapS float64 `json:"overlap_s"`
	OffsetMs int64   `json:"offset_ms"`
	Reason   string  `json:"reason,omitempty"`
}

// margin is the fit's margin, and zero when it is not known.
func (f ClipFit) margin() float64 {
	if f.Margin == nil {
		return 0
	}
	return *f.Margin
}

// ClipSummary is what became of a clip.
type ClipSummary struct {
	// Outcome is "placed" or "unplaced". Reason is the code of an unplaced clip
	// (see the Reason constants) and Detail says it in words.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
	// Start and StartMs are the clip's first frame on the radio clock by the
	// placement with the least chain uncertainty, FromFile the log it is from. They
	// are absent for an unplaced clip.
	Start    string `json:"start,omitempty"`
	StartMs  int64  `json:"start_ms,omitempty"`
	FromFile string `json:"from_file,omitempty"`
	FromLog  int    `json:"from_log,omitempty"`
	// SpreadMs is how far apart the placements of the clip put its start, which is
	// the fit's own check on itself: each log is a separate piece of evidence for
	// the same number. It is absent when one log placed the clip.
	SpreadMs *int64 `json:"spread_ms,omitempty"`
	// Rate is the clip's clock rate the placements were made at, and RateBasis how it
	// was settled (see BasisAgreement).
	Rate      float64 `json:"clip_rate,omitempty"`
	RateBasis string  `json:"clip_rate_basis,omitempty"`
	// Contrast is the median spread of grey levels in the pictures.
	Contrast float64   `json:"picture_contrast"`
	Fits     []ClipFit `json:"fits"`
	// OSD is the cross-check by the on-screen timer.
	OSD OSDCheck `json:"osd_check"`
}

// OSDCheck is the secondary method of the card: find the on-screen flight timer's
// tick from 00:00 to 00:01 by matching a template of its digits on a few frames,
// as a check on the camera motion. It is not done yet, and says so, rather than
// being left out of the report.
type OSDCheck struct {
	Status string `json:"status"`
	Note   string `json:"note"`
}

var osdNotDone = OSDCheck{
	Status: "not-implemented",
	Note:   "the OSD timer's 00:00 to 00:01 tick is not yet found by template matching; placements rest on the camera motion alone",
}

// clipInput is a clip as the placement reads it.
type clipInput struct {
	file, sha string
	series    video.Series
}

// clipBox is a blackbox log a clip can be placed on: a log the radio clock has a
// placement for.
type clipBox struct {
	box *box
	pl  Placement
}

// placeClip fits one clip to the logs of a session and places it where it fits.
func (in input) placeClip(c clipInput, logs []clipBox) ([]ClipPlacement, ClipSummary) {
	return in.placeWith(c, logs, fitAll(c.series, logs), nil)
}

// placeWith places a clip from its fits at both clocks. A clip whose own data do
// not settle its clock takes inherit's, the clock that the clips from the same
// recorder that are settled agree on, when there is one (nil when there is not).
func (in input) placeWith(c clipInput, logs []clipBox, attempts []attempt, inherit *sharedClock) (placements []ClipPlacement, sum ClipSummary) {
	sum = ClipSummary{Outcome: "unplaced", Fits: []ClipFit{}, OSD: osdNotDone}
	sum.Contrast = median(c.series.Contrast)
	chosen, basis := clockOf(c.series, attempts, inherit)
	sum.RateBasis = basis
	for _, t := range chosen.fits {
		sum.Fits = append(sum.Fits, t.record(chosen.rate))
	}
	place := func(i int, f clipFit) ClipPlacement {
		return in.clipPlacement(c, logs[i], f, chosen.rate, basis, inherit)
	}
	made, torn := oneStart(chosen.fits, sum.Fits, place)
	if len(made) > 0 {
		made = joinNear(c.series, chosen, logs, sum.Fits, made, place)
	}
	if len(made) == 0 {
		switch {
		case torn:
			sum.Reason = ReasonFitsDisagree
			sum.Detail = "the logs that fit the clip put its start in different places, and none of them has clearly more flying behind it"
		case sum.Contrast < minPictureContrast:
			// A flat picture is what was measured. It is called no pack only because no
			// log fits it either.
			sum.Reason = ReasonNoPack
			sum.Detail = fmt.Sprintf("the picture is flat (its grey levels spread by %.1f of 255, where a real scene has 30 or more) and no log fits it, as with a camera that has no power, so there was no flight to fit", sum.Contrast)
		case len(logs) == 0 || !slices.ContainsFunc(chosen.fits, func(t tried) bool { return t.ran }):
			sum.Reason = ReasonNoLog
			sum.Detail = fmt.Sprintf("no blackbox log placed on the radio clock is %.0f s long, the least a fit can tell from chance", minLogS)
		default:
			sum.Reason = ReasonNoFit
			sum.Detail = fmt.Sprintf("no log fits: the best correlation of the picture's turning with a gyro, over the logs that were tried, is %.2f, and the bars are %.2f with a margin of %.2f over any other place", bestCorr(chosen.fits), minFitCorr, minFitMargin)
		}
		return nil, sum
	}
	// The placement to quote is the one with the least uncertainty along its
	// chain, then the best correlation, as the placement facet's note has it. One that
	// joined is not quoted, since it was taken on the word of the others.
	best := slices.MinFunc(made, func(a, b ClipPlacement) int {
		return cmp.Or(joinedLast(a, b), cmp.Compare(chainBound(a), chainBound(b)), cmp.Compare(b.Correlation, a.Correlation), strings.Compare(a.ReferenceFile, b.ReferenceFile), cmp.Compare(a.ReferenceLog, b.ReferenceLog))
	})
	sum.Outcome, sum.Rate = "placed", chosen.rate
	sum.Start, sum.StartMs, sum.FromFile, sum.FromLog = best.Start, best.StartMs, best.ReferenceFile, best.ReferenceLog
	if len(made) > 1 {
		lo, hi := made[0].StartMs, made[0].StartMs
		for _, p := range made {
			lo, hi = min(lo, p.StartMs), max(hi, p.StartMs)
		}
		spread := hi - lo
		sum.SpreadMs = &spread
	}
	return made, sum
}

// oneStart makes the placements of the fits that place the clip, and keeps those
// that agree about where it starts, since a clip has one start. The start with the
// most seconds of log behind it is kept, if it has clearly more than any other. If
// not, none is and torn is true. A fit left out is marked in recs, which holds the
// fits' records in the same order.
func oneStart(fits []tried, recs []ClipFit, place func(int, clipFit) ClipPlacement) (kept []ClipPlacement, torn bool) {
	var at []int
	var all []ClipPlacement
	for i, t := range fits {
		if t.placed {
			at, all = append(at, i), append(all, place(i, t.fit))
		}
	}
	if len(all) == 0 {
		return nil, false
	}
	starts := make([]start, len(all))
	for k, p := range all {
		starts[k] = start{ms: p.StartMs, behindS: p.OverlapS}
	}
	b, torn := bestStart(starts)
	best := all[b]
	for k, p := range all {
		if !torn && sameStart(p, best) {
			kept = append(kept, p)
			continue
		}
		r := &recs[at[k]]
		r.Placed, r.Refused, r.SHA256 = false, ReasonOtherStart, p.ReferenceSHA256
		r.Reason = fmt.Sprintf("the fit starts the clip at %s, and another log's fit starts it at %s", p.Start, best.Start)
		if torn && sameStart(p, best) {
			r.Reason = fmt.Sprintf("the fit starts the clip at %s, and another log's fit starts it elsewhere with about as much behind it", p.Start)
		}
	}
	return kept, torn
}

// start is where one log's fit starts the clip, and the seconds of log behind it.
type start struct {
	ms      int64
	behindS float64
}

func (s start) same(o start) bool { return max(s.ms-o.ms, o.ms-s.ms) <= sameStartMs }

// bestStart picks the start with the most seconds of log about it. torn says that
// another start has too nearly as much for it to be believed.
func bestStart(all []start) (best int, torn bool) {
	behind := make([]float64, len(all))
	for i, a := range all {
		for _, b := range all {
			if a.same(b) {
				behind[i] += b.behindS
			}
		}
		if behind[i] > behind[best] {
			best = i
		}
	}
	for i, a := range all {
		torn = torn || (!a.same(all[best]) && behind[best] < clearlyMore*behind[i])
	}
	return best, torn
}

func sameStart(a, b ClipPlacement) bool { return start{ms: a.StartMs}.same(start{ms: b.StartMs}) }

// joinNear adds the near fits that put the clip's start where the placements made
// have it, within the two uncertainties. Such a fit could be chance by itself, but
// chance would have to land on the same start among minutes of others.
func joinNear(v video.Series, chosen attempt, logs []clipBox, recs []ClipFit, made []ClipPlacement, place func(int, clipFit) ClipPlacement) []ClipPlacement {
	out := slices.Clone(made)
	for i, t := range chosen.fits {
		if !t.near {
			continue
		}
		f := t.fit
		f.blocks = blockDeviation(v, logs[i].box.gyro, chosen.rate, f.offset)
		p := place(i, f)
		if !slices.ContainsFunc(made, func(m ClipPlacement) bool { return agree(p, m) }) {
			continue
		}
		p.Confidence, p.Joined = Medium, true
		p.Notes = append(p.Notes, "by itself this fit does not clear the bars ("+t.why+"); it is taken because it starts the clip where another log's fit does")
		recs[i].Placed, recs[i].Reason = true, ""
		out = append(out, p)
	}
	return out
}

// agree says two placements put the clip's start in the same place within their
// uncertainties. An uncertainty that is not known agrees with nothing.
func agree(a, b ClipPlacement) bool {
	if a.ChainUncertaintyMs == nil || b.ChainUncertaintyMs == nil {
		return false
	}
	return max(a.StartMs-b.StartMs, b.StartMs-a.StartMs) <= *a.ChainUncertaintyMs+*b.ChainUncertaintyMs
}

// clockOf settles a clip's clock from its fits, or takes the shared one when the
// clip's own data do not settle it.
func clockOf(v video.Series, attempts []attempt, inherit *sharedClock) (attempt, string) {
	chosen, basis := chooseRate(attempts[0], attempts[1], int64(math.Ceil(1000/v.FPS())))
	if basis == BasisAssumed && inherit != nil {
		for _, a := range attempts {
			if a.rate == inherit.rate {
				return a, BasisSession
			}
		}
	}
	return chosen, basis
}

// sharedClock is a clock that the settled clips of one recorder agree on, and the
// clips that settled it.
type sharedClock struct {
	rate float64
	from []string
}

// recorder identifies what recorded a clip by what a recorder fixes: the frame size
// and the nominal frame rate. Clips of another size or rate are not its sister clips.
type recorder struct{ w, h, num, den int }

func recorderOf(v video.Series) recorder {
	return recorder{v.Info.Width, v.Info.Height, v.Info.FPSNum, v.Info.FPSDen}
}

// clipFits is a clip with its fits at both clocks.
type clipFits struct {
	file     string
	series   video.Series
	attempts []attempt
}

// sharedClocks finds, for each recorder, the clock that every clip of it whose own
// data settled its clock agrees on, and gives it to that recorder's other clips. A
// recorder's clock is the recorder's and not the clip's, so a clip with only a short
// log takes it from its sister clips, but not from clips of another recorder, and
// not when the settled ones disagree.
func sharedClocks(all []clipFits) map[string]*sharedClock {
	settled := map[recorder]*sharedClock{}
	broken := map[recorder]bool{}
	for _, c := range all {
		chosen, basis := chooseRate(c.attempts[0], c.attempts[1], int64(math.Ceil(1000/c.series.FPS())))
		if basis == BasisAssumed {
			continue
		}
		k := recorderOf(c.series)
		switch sc := settled[k]; {
		case sc == nil:
			settled[k] = &sharedClock{rate: chosen.rate, from: []string{path.Base(c.file)}}
		case sc.rate != chosen.rate:
			broken[k] = true
		default:
			sc.from = append(sc.from, path.Base(c.file))
		}
	}
	out := map[string]*sharedClock{}
	for _, c := range all {
		if k := recorderOf(c.series); settled[k] != nil && !broken[k] {
			out[c.file] = settled[k]
		}
	}
	return out
}

// attempt is the fits of a clip to every log at one model of the clip's clock.
type attempt struct {
	rate float64
	fits []tried
	// counts are the fits that place the clip at its one start (settle), placed how
	// many they are, and spread how far apart they put it.
	counts []bool
	placed int
	spread int64
}

func (a attempt) counted(i int) bool { return i < len(a.counts) && a.counts[i] }

// settle finds the fits that count as evidence for the clip's clock, which are
// those that place it at the start oneStart will keep. A false fit may clear the
// bars at one clock and not the other, and its start, minutes away, would make the
// right clock look like the one whose logs disagree.
func (a *attempt) settle(logs []clipBox) {
	a.counts, a.placed, a.spread = make([]bool, len(a.fits)), 0, 0
	var at []int
	var all []start
	for j, t := range a.fits {
		if t.placed {
			at, all = append(at, j), append(all, start{ms: logs[j].pl.StartMs + int64(math.Round(t.fit.offset*1000)), behindS: t.fit.overlapS})
		}
	}
	if len(all) == 0 {
		return
	}
	best, torn := bestStart(all)
	if torn {
		return
	}
	lo, hi := all[best].ms, all[best].ms
	for k, s := range all {
		if s.same(all[best]) {
			a.counts[at[k]] = true
			a.placed++
			lo, hi = min(lo, s.ms), max(hi, s.ms)
		}
	}
	a.spread = hi - lo
}

// How the clip's clock rate was settled. Agreement: logs far apart in the clip
// agree about where it starts at this rate and not at the other. Fit: this rate
// explains the logs clearly better. Assumed: the data do not say, so the clock the
// container states is taken to be true, and the placement's uncertainty carries the
// other model's difference.
const (
	BasisAgreement = "agreement"
	BasisFit       = "fit"
	BasisAssumed   = "assumed"
	// BasisSession: the clip's own data did not settle its clock, and those of the
	// clips of its recorder that were settled agree on this one.
	BasisSession = "session"
)

// chooseRate settles the clock of a clip. It is taken to be true unless the
// evidence is for the NTSC one. Logs far apart in a clip must agree about where it
// starts, and under a clock that runs a thousandth off they differ by a
// thousandth of the distance, so where both clocks place two logs or more, the
// one that brings them together is used if the other does not. Failing that, the
// clock that leaves less of the picture's motion unexplained is used when it
// leaves a good deal less (rateGain times).
func chooseRate(ntsc, truth attempt, frameMs int64) (attempt, string) {
	if ntsc.placed > 1 && truth.placed > 1 {
		switch {
		case truth.spread > 2*ntsc.spread+frameMs:
			return ntsc, BasisAgreement
		case ntsc.spread > 2*truth.spread+frameMs:
			return truth, BasisAgreement
		}
	}
	// The unexplained share, over the logs that either clock placed, each as heavy
	// as the stretch of log it rests on.
	var un, ut, w float64
	for i := range ntsc.fits {
		n, tr := ntsc.fits[i], truth.fits[i]
		if !n.ran || !tr.ran || (!ntsc.counted(i) && !truth.counted(i)) {
			continue
		}
		un += n.fit.overlapS * (1 - n.fit.corr*n.fit.corr)
		ut += tr.fit.overlapS * (1 - tr.fit.corr*tr.fit.corr)
		w += n.fit.overlapS
	}
	switch {
	case w > 0 && ut > rateGain*un:
		return ntsc, BasisFit
	case w > 0 && un > rateGain*ut:
		return truth, BasisFit
	}
	return truth, BasisAssumed
}

func joinedLast(a, b ClipPlacement) int {
	switch {
	case a.Joined == b.Joined:
		return 0
	case a.Joined:
		return 1
	}
	return -1
}

// chainBound orders placements by chain uncertainty, with an unknown one last.
func chainBound(p ClipPlacement) int64 {
	if p.ChainUncertaintyMs == nil {
		return math.MaxInt64
	}
	return *p.ChainUncertaintyMs
}

func bestCorr(ts []tried) float64 {
	var b float64
	for _, t := range ts {
		if t.ran {
			b = max(b, t.fit.corr)
		}
	}
	return b
}

func median(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := slices.Clone(x)
	slices.Sort(s)
	return s[len(s)/2]
}

// tried is the outcome of fitting a clip to one log.
type tried struct {
	box *box
	// ran says a fit was made. A log too short is not tried.
	ran    bool
	fit    clipFit
	placed bool
	why    string
	// near says the fit clears the correlation bar and fails another. It does not
	// place a clip by itself, but may join a placement that puts the start in the
	// same place.
	near bool
}

func (t tried) record(rate float64) ClipFit {
	f := ClipFit{File: t.box.file, Log: t.box.index, Tried: t.ran, Placed: t.placed, Reason: t.why}
	if t.ran {
		f.Rate, f.Correlation, f.MotionPx = rate, t.fit.corr, t.fit.motionPx
		if t.fit.hasRunnerUp {
			r, m := t.fit.runnerUp, t.fit.corr-t.fit.runnerUp
			f.RunnerUp, f.Margin = &r, &m
		}
		f.OverlapS, f.OffsetMs = t.fit.overlapS, int64(math.Round(t.fit.offset*1000))
	}
	return f
}

// tryFit fits the clip to a log, and says whether the fit places the clip.
func tryFit(v video.Series, l clipBox, rate float64) tried {
	t := tried{box: l.box}
	g := l.box.gyro
	switch {
	case l.box.gyroErr != nil:
		t.why = "the log has no gyro to compare: " + l.box.gyroErr.Error()
		return t
	case g.duration() < minLogS:
		t.why = fmt.Sprintf("the log is %.1f s long, shorter than the %.0f s a fit needs to be told from chance", g.duration(), minLogS)
		return t
	}
	t.ran = true
	f, err := fitClip(v, g, rate)
	if err != nil {
		t.ran, t.why = false, err.Error()
		return t
	}
	t.fit = f
	margin := f.corr - f.runnerUp
	switch {
	case f.corr < minFitCorr:
		t.why = fmt.Sprintf("the picture's turning correlates with the gyro at %.2f, under %.2f", f.corr, minFitCorr)
	case f.hasRunnerUp && margin < minFitMargin:
		t.near = true
		t.why = fmt.Sprintf("the fit, %.2f, stands only %.2f above the best fit in another place, %.2f, under the %.2f the fit needs to be more than chance", f.corr, margin, f.runnerUp, minFitMargin)
	case f.motionPx < minMotionPx:
		t.near = true
		t.why = fmt.Sprintf("the picture hardly moves over the fit, %.2f px a frame, under the %.2f a fit needs to be more than chance", f.motionPx, minMotionPx)
	default:
		t.placed = true
		t.fit.blocks = blockDeviation(v, g, rate, f.offset)
	}
	return t
}

// clipPlacement builds the placement of a clip on a log.
func (in input) clipPlacement(c clipInput, l clipBox, f clipFit, rate float64, basis string, inherit *sharedClock) ClipPlacement {
	off := int64(math.Round(f.offset * 1000))
	frameMs := 1000 / c.series.FPS()
	// The fit pins the offset where the evidence is, the middle of the overlap, and
	// the clip's clock rate is extrapolated from there to the clip's start: the
	// clip's seconds to where the log starts, and half the overlap on.
	distance := math.Max(0, -f.offset/rate) + f.overlapS/2/rate
	allowance := rateAllowanceMsPerS
	switch basis {
	case BasisAssumed:
		allowance = rateUnsettledMsPerS
	case BasisSession:
		allowance = rateInheritedMsPerS
	}
	u := int64(math.Ceil(math.Max(frameMs, math.Max(3*f.sigma, f.blocks)*1000))) + int64(math.Ceil(distance*allowance))
	p := ClipPlacement{
		Schema: PlacementSchema, Kind: "clip", File: c.file, SHA256: c.sha,
		ReferenceFile: l.box.file, ReferenceSHA256: l.box.sha, ReferenceLog: l.box.index, RadioFile: l.pl.RadioFile,
		OffsetMs: off, UncertaintyMs: u, BlockDeviationMs: int64(math.Round(f.blocks * 1000)),
		StartMs: l.pl.StartMs + off, ReferenceStartMs: l.pl.StartMs, ReferenceOffsetMs: l.pl.OffsetMs, ReferenceMethod: l.pl.Method,
		ReferenceUncertaintyMs: l.pl.UncertaintyMs, ReferenceArmGapMs: l.box.armGapMs, Method: MethodGyroMotion,
		Correlation: f.corr, ResidualPx: f.residualPx, ClipRate: rate, ClipRateBasis: basis, OverlapS: f.overlapS, Notes: []string{},
	}
	p.Start = clock(p.StartMs, in.offset)
	if f.hasRunnerUp {
		r := f.runnerUp
		p.RunnerUpCorrelation = &r
	}
	if l.pl.UncertaintyMs != nil {
		c := u + *l.pl.UncertaintyMs
		p.ChainUncertaintyMs = &c
	}
	p.Confidence = Medium
	// A margin that is not known is not a wide one, so it cannot make a placement high.
	if f.corr >= highCorr && f.hasRunnerUp && f.corr-f.runnerUp >= highMargin {
		p.Confidence = High
	}
	if !f.hasRunnerUp {
		p.Notes = append(p.Notes, "no fit in another place was found, so the margin of this fit over chance is not known")
	}
	if basis == BasisSession && inherit != nil {
		p.Notes = append(p.Notes, fmt.Sprintf("the data of this clip did not settle its clock rate, so it takes the clock that %s, from the same recorder, settled; the uncertainty carries a wider allowance than a clock settled here", strings.Join(inherit.from, ", ")))
	}
	if basis == BasisAssumed {
		p.Notes = append(p.Notes, "the data did not settle the clip's clock rate, so the clock the container states is taken to be true, and the uncertainty carries the difference to an NTSC clock")
	}
	if rate != RateTrue {
		p.Notes = append(p.Notes, fmt.Sprintf("the clip's clock runs a thousandth slow against the log's (rate %.6f), as a recorder that stamps NTSC frames as 60 a second does, and the offset is at the clip's start", rate))
	}
	if l.box.armGapMs != nil {
		p.Notes = append(p.Notes, fmt.Sprintf("the offset is the clip's start against the log's first frame, which is %d ms after the arm; a reader that anchors on the OSD timer takes the arm from the log's sync beep", *l.box.armGapMs))
	} else {
		p.Notes = append(p.Notes, "the log has no sync beep that is a sane distance before its first frame, so its arm is not known; the OSD timer counts from the arm and not from the first frame")
	}
	return p
}

// clipLogs lists the blackbox logs a clip can be placed on, in path and log order:
// every log the radio clock has a placement for.
func (in input) clipLogs(out outcome) []clipBox {
	var logs []clipBox
	for _, b := range in.boxes {
		if p, ok := out.placements[b.key()]; ok {
			logs = append(logs, clipBox{box: b, pl: p})
		}
	}
	slices.SortFunc(logs, func(a, b clipBox) int {
		return cmp.Or(naturalCompare(a.box.file, b.box.file), cmp.Compare(a.box.index, b.box.index))
	})
	return logs
}

// placeClipResult writes what became of a clip into its result. A clip that is not
// placed is an answer, with its reason, and not a failed file: the reason says
// whether anything is wrong, and the fits say how near it came.
func (in input) placeClipResult(res *Result, f loaded, logs []clipBox, attempts []attempt, inherit *sharedClock) {
	res.Status = StatusOK
	made, sum := in.placeWith(clipInput{file: f.ev.Path, sha: f.ev.SHA256, series: *f.series}, logs, attempts, inherit)
	res.ClipPlacements, res.Clip = made, &sum
}

// fitAll fits a clip to every log at both models of the clip's clock. Every fit
// is a function of the clip and one log and shares nothing with the others, so
// they run side by side, each writing its own slot.
func fitAll(v video.Series, logs []clipBox) []attempt {
	rates := []float64{RateNTSC, RateTrue}
	attempts := make([]attempt, len(rates))
	for i, rate := range rates {
		attempts[i] = attempt{rate: rate, fits: make([]tried, len(logs))}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range rates {
		for j := range logs {
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				attempts[i].fits[j] = tryFit(v, logs[j], rates[i])
			}()
		}
	}
	wg.Wait()
	for i := range attempts {
		attempts[i].settle(logs)
	}
	return attempts
}

// fitClips fits every clip that was read to the logs, once, and finds the clocks
// that recorders share. Nothing is fitted when a radio log was skipped, since no log
// is placed then.
func fitClips(files []loaded, logs []clipBox, blocked bool) (map[string][]attempt, map[string]*sharedClock) {
	fits := map[string][]attempt{}
	if blocked {
		return fits, nil
	}
	var all []clipFits
	for _, f := range files {
		if f.kind != traces.KindVideo || f.status != "" || f.series == nil {
			continue
		}
		a := fitAll(*f.series, logs)
		fits[f.ev.Path] = a
		all = append(all, clipFits{file: f.ev.Path, series: *f.series, attempts: a})
	}
	return fits, sharedClocks(all)
}
