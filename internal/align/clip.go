package align

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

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
)

// The bars a fit must clear to place a clip, and the evidence for them. They were
// set on the 12-12 clips and logs: the clips' true fits have a correlation of at
// least 0.81 and a margin of at least 0.33 (and 0.08 for one), and the best of
// the wrong pairs has 0.74 and 0.18. The wrong fits are the ones with the
// short logs left out; a log needs to be long enough to say anything.
const (
	// minFitCorr is the weakest correlation of the picture's turning with the gyro
	// that places a clip on a log.
	minFitCorr = 0.80
	// minFitMargin is how far the fit's correlation must stand above the best fit
	// in another place in the same pair. A fit that no other place falls short of
	// is as likely to be chance as a match.
	minFitMargin = 0.20
	// minLogS is the shortest log a clip is fitted to. Over a few seconds some part
	// of any clip fits the log by chance, and the bars above cannot tell it from the
	// match, so a short log is not tried. A clip with only short logs is not placed.
	minLogS = 20.0
	// minPictureContrast is the spread of grey levels, of 255, below which the
	// pictures show nothing: a camera with no power, so no flight, such as a clip
	// recorded with no pack connected. A real scene has 30 or more.
	minPictureContrast = 5.0
	// rateAllowanceMsPerS is how much the clip's clock rate is trusted: a log that
	// far from the clip's start in seconds adds this many milliseconds a second to
	// the placement's uncertainty. The two logs furthest apart in a clip agree with
	// each other to 0.03 ms a second.
	rateAllowanceMsPerS = 0.05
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
	// ClipRate), and it is what the picture shows, so it includes the time the
	// camera and the link take to deliver a picture.
	OffsetMs int64 `json:"offset_ms"`
	// UncertaintyMs bounds OffsetMs in whole milliseconds, rounded up, by the
	// method's own reckoning: the larger of one frame and three standard
	// deviations of the fit, and the allowance for the clip's clock rate over the
	// time between the clip's start and the log's.
	UncertaintyMs int64 `json:"uncertainty_ms"`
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
	// ClipRate is how many seconds of the log pass for each second of the clip's
	// own clock: 1.001001 for a recorder that stamps NTSC frames as 60 a second, and
	// 1 for a true clock. It is a model of the clip, chosen for the clip as a whole.
	ClipRate float64 `json:"clip_rate"`
	// OverlapS is how much of the log the clip covers, in seconds of the log.
	OverlapS   float64  `json:"overlap_s"`
	Confidence string   `json:"confidence"`
	Notes      []string `json:"notes"`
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
	Rate        float64 `json:"rate,omitempty"`
	Correlation float64 `json:"correlation,omitempty"`
	RunnerUp    float64 `json:"runner_up_correlation,omitempty"`
	Margin      float64 `json:"margin,omitempty"`
	OverlapS    float64 `json:"overlap_s,omitempty"`
	OffsetMs    int64   `json:"offset_ms,omitempty"`
	Reason      string  `json:"reason,omitempty"`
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
	// Rate is the clip's clock rate the placements were made at.
	Rate float64 `json:"clip_rate,omitempty"`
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
func (in input) placeClip(c clipInput, logs []clipBox) (placements []ClipPlacement, sum ClipSummary) {
	sum = ClipSummary{Outcome: "unplaced", Fits: []ClipFit{}, OSD: osdNotDone}
	sum.Contrast = median(c.series.Contrast)
	if sum.Contrast < minPictureContrast {
		sum.Reason = ReasonNoPack
		sum.Detail = fmt.Sprintf("the pictures show nothing: their grey levels spread by %.1f of 255 (a real scene has 30 or more), as with a camera that has no power, so there was no flight to fit", sum.Contrast)
		return nil, sum
	}
	// Two models of the clip's clock are tried. A fit at each, for every log long
	// enough, is kept, and the clock that places more of the clips' logs better is
	// the clip's.
	type attempt struct {
		rate float64
		fits []tried
	}
	var attempts []attempt
	for _, rate := range []float64{RateNTSC, RateTrue} {
		a := attempt{rate: rate}
		for _, l := range logs {
			a.fits = append(a.fits, tryFit(c.series, l, rate))
		}
		attempts = append(attempts, a)
	}
	score := func(a attempt) (s float64) {
		for _, t := range a.fits {
			if t.placed {
				s += t.fit.overlapS * t.fit.corr
			}
		}
		return s
	}
	chosen := attempts[0]
	if score(attempts[1]) > score(chosen) {
		chosen = attempts[1]
	}
	for _, t := range chosen.fits {
		sum.Fits = append(sum.Fits, t.record(chosen.rate))
	}
	var made []ClipPlacement
	for i, t := range chosen.fits {
		if t.placed {
			made = append(made, in.clipPlacement(c, logs[i], t.fit, chosen.rate))
		}
	}
	if len(made) == 0 {
		switch {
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
	// chain, then the best correlation, as the placement facet's note has it.
	best := slices.MinFunc(made, func(a, b ClipPlacement) int {
		return cmp.Or(cmp.Compare(chainBound(a), chainBound(b)), cmp.Compare(b.Correlation, a.Correlation), strings.Compare(a.ReferenceFile, b.ReferenceFile), cmp.Compare(a.ReferenceLog, b.ReferenceLog))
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
}

func (t tried) record(rate float64) ClipFit {
	f := ClipFit{File: t.box.file, Log: t.box.index, Tried: t.ran, Placed: t.placed, Reason: t.why}
	if t.ran {
		f.Rate, f.Correlation, f.RunnerUp, f.Margin = rate, t.fit.corr, t.fit.runnerUp, t.fit.corr-t.fit.runnerUp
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
	case margin < minFitMargin:
		t.why = fmt.Sprintf("the fit, %.2f, stands only %.2f above the best fit in another place, %.2f, under the %.2f the fit needs to be more than chance", f.corr, margin, f.runnerUp, minFitMargin)
	default:
		t.placed = true
	}
	return t
}

// clipPlacement builds the placement of a clip on a log.
func (in input) clipPlacement(c clipInput, l clipBox, f clipFit, rate float64) ClipPlacement {
	off := int64(math.Round(f.offset * 1000))
	frameMs := 1000 / c.series.FPS()
	// How far into the clip the log starts, in seconds, is how far the clip's clock
	// rate is extrapolated to reach the clip's start.
	distance := math.Max(0, -f.offset)
	u := int64(math.Ceil(math.Max(frameMs, 3*f.sigma*1000))) + int64(math.Ceil(distance*rateAllowanceMsPerS))
	p := ClipPlacement{
		Schema: PlacementSchema, Kind: "clip", File: c.file, SHA256: c.sha,
		ReferenceFile: l.box.file, ReferenceSHA256: l.box.sha, ReferenceLog: l.box.index, RadioFile: l.pl.RadioFile,
		OffsetMs: off, UncertaintyMs: u,
		StartMs: l.pl.StartMs + off, ReferenceStartMs: l.pl.StartMs, ReferenceOffsetMs: l.pl.OffsetMs, ReferenceMethod: l.pl.Method,
		ReferenceUncertaintyMs: l.pl.UncertaintyMs, Method: MethodGyroMotion,
		Correlation: f.corr, ResidualPx: f.residualPx, ClipRate: rate, OverlapS: f.overlapS, Notes: []string{},
	}
	p.Start = clock(p.StartMs, in.offset)
	if f.runnerUp > 0 {
		r := f.runnerUp
		p.RunnerUpCorrelation = &r
	}
	if l.pl.UncertaintyMs != nil {
		c := u + *l.pl.UncertaintyMs
		p.ChainUncertaintyMs = &c
	}
	p.Confidence = Medium
	if f.corr >= highCorr && f.corr-f.runnerUp >= highMargin {
		p.Confidence = High
	}
	if rate != RateTrue {
		p.Notes = append(p.Notes, fmt.Sprintf("the clip's clock runs a thousandth slow against the log's (rate %.6f), as a recorder that stamps NTSC frames as 60 a second does, and the offset is at the clip's start", rate))
	}
	p.Notes = append(p.Notes, "the offset is what the picture shows, and the camera and the link delay the picture, so the on-screen display's own clock may differ from it by the delay")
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
