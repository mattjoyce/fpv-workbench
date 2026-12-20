package propose

import (
	"fmt"

	"github.com/mattjoyce/fpv-workbench/internal/align"
)

// Bar is what a placement must clear to be sent. Every ceiling is about 1.5
// times the worst 12-12 value of its method, so it guards against a fit that
// has gone wrong and is not a proved bound: one session. They are the review's
// recommendation for open question 10, which Matt took on 2026-12-13; they stay provisional. The parity test
// reads this table again on every run, as the bars of 3.1 and 3.2 are, and says
// how far the 12-12 values sit under each ceiling.
type Bar struct {
	// MinCorrelation is the weakest correlation sent. Align holds its own bars
	// and this is the second line.
	MinCorrelation float64
	// MaxResidual is the largest residual sent: microseconds of pulse width for a
	// log, pixels for a clip. Zero means the method has none to check.
	MaxResidual float64
	// MaxUncertaintyMs is the widest uncertainty sent, the chain's for a clip.
	// RequireUncertainty says that an unknown one is not sent.
	MaxUncertaintyMs   int64
	RequireUncertainty bool
	// HeldMargin is how far, as a fraction, a recording's new uncertainty may be
	// from the one Anam holds, either way, for the held time to stand. PreferMargin
	// is how much wider than the best placement's the uncertainty of the log the held
	// time rests on may be, for that log still to be preferred. Both are zero for a
	// method that places no clip. Like the ceilings they are set on 12-12 and
	// provisional.
	HeldMargin, PreferMargin float64
	// HeldCorrelation and HeldResidualPx are how far a clip placement's correlation
	// and picture residual may be from those of the placement Anam holds for the
	// same pair, either way, for the held placement to stand. They are with
	// HeldMargin, and the offset within the held uncertainty, the rule that makes a
	// run on another machine a no-op: the fit is not bit-identical across machines,
	// and the sub-pixel shift is good to a few hundredths of a pixel. A tolerance
	// of 0.01 in correlation and 0.02 px. Provisional, as the ceilings are.
	HeldCorrelation, HeldResidualPx float64
}

// Bars is the table, by method. A method that is not in it is never sent, and
// first-row is deliberately absent: it is the default when nothing fitted, its
// uncertainty is unknown, and sending it would make an identity that a later fit
// has to retire (review 3.3 H3, Q6).
var Bars = map[string]Bar{
	align.MethodThrottle:    {MinCorrelation: 0.95, MaxResidual: 60},
	align.MethodPackPowerOn: {MaxResidual: 60, MaxUncertaintyMs: 50, RequireUncertainty: true},
	align.MethodSticks:      {MinCorrelation: 0.98, MaxResidual: 60},
	// A recording placed by the tone of its motors has no correlation to hold it
	// to: the comb of a few lines against a whole spectrum correlates at a few
	// hundredths even where it is right, and the fit's own bars (score and margin,
	// in align) are what say it is. The ceiling on the chain's uncertainty is
	// about twice the worst 12-12 placement's. Provisional, as the others are.
	align.MethodMotorTone: {MaxUncertaintyMs: 300, RequireUncertainty: true, HeldMargin: 0.5, PreferMargin: 0.2},
	align.MethodGyroMotion: {MinCorrelation: 0.85, MaxResidual: 0.4, MaxUncertaintyMs: 100, RequireUncertainty: true, HeldMargin: 0.2, PreferMargin: 0.2,
		HeldCorrelation: 0.01, HeldResidualPx: 0.02},
}

// The reason codes of a placement that is not sent, and of an unplaced one.
const (
	ReasonMethodNotSent   = "method-not-sent"
	ReasonLowConfidence   = "low-confidence"
	ReasonBelowThreshold  = "below-threshold"
	ReasonMethodNA        = "method-not-applicable"
	ReasonNoPartner       = "no-partner"
	ReasonDuplicate       = "duplicate-of-another-log"
	ReasonEvidenceMissing = "evidence-missing"
	// ReasonFileFailed holds a file whose align or extract result failed, and
	// ReasonNotJudged a live placement whose target this run did not judge.
	ReasonFileFailed = "file-failed"
	ReasonNotJudged  = "not-judged"
	// ReasonReferenceNotPlaced holds a clip whose every placement that clears the
	// bars is on a log that is held or retired in this run.
	ReasonReferenceNotPlaced = "reference-not-placed"
)

// judgeLog says why a blackbox placement is not sent, or "" when it is.
func judgeLog(p align.Placement) (reason, detail string) {
	bar, ok := Bars[p.Method]
	switch {
	case !ok:
		return ReasonMethodNotSent, p.Method + " is a guess, not a measurement, and is never sent"
	case p.Confidence == align.Low:
		return ReasonLowConfidence, "confidence is low"
	case p.Correlation == nil:
		return ReasonBelowThreshold, "no correlation was measured, since the sticks did not move to fit one"
	case *p.Correlation < bar.MinCorrelation:
		return ReasonBelowThreshold, fmt.Sprintf("correlation %.3f is under %.2f", *p.Correlation, bar.MinCorrelation)
	case bar.RequireUncertainty && p.UncertaintyMs == nil:
		return ReasonBelowThreshold, "the uncertainty is not known"
	case p.UncertaintyMs != nil && bar.MaxUncertaintyMs > 0 && *p.UncertaintyMs > bar.MaxUncertaintyMs:
		return ReasonBelowThreshold, fmt.Sprintf("uncertainty %d ms is over %d ms", *p.UncertaintyMs, bar.MaxUncertaintyMs)
	}
	resid := p.ResidualUs
	if p.Method != align.MethodThrottle {
		resid = p.SticksResidualUs
	}
	if bar.MaxResidual > 0 && resid == nil {
		return ReasonBelowThreshold, "no residual was measured"
	}
	if bar.MaxResidual > 0 && *resid > bar.MaxResidual {
		return ReasonBelowThreshold, fmt.Sprintf("residual %.3f us is over %.0f us", *resid, bar.MaxResidual)
	}
	return "", ""
}

// judgeClip is judgeLog for a clip placed on a log.
func judgeClip(p align.ClipPlacement) (reason, detail string) {
	bar, ok := Bars[p.Method]
	switch {
	case !ok:
		return ReasonMethodNotSent, p.Method + " is not a method the workbench sends"
	case p.Confidence == align.Low:
		return ReasonLowConfidence, "confidence is low"
	case p.Correlation < bar.MinCorrelation:
		return ReasonBelowThreshold, fmt.Sprintf("correlation %.3f is under %.2f", p.Correlation, bar.MinCorrelation)
	case p.ResidualPx > bar.MaxResidual:
		return ReasonBelowThreshold, fmt.Sprintf("residual %.3f px is over %.1f px", p.ResidualPx, bar.MaxResidual)
	case p.ChainUncertaintyMs == nil:
		return ReasonBelowThreshold, "the chain's uncertainty is not known"
	case *p.ChainUncertaintyMs > bar.MaxUncertaintyMs:
		return ReasonBelowThreshold, fmt.Sprintf("chain uncertainty %d ms is over %d ms", *p.ChainUncertaintyMs, bar.MaxUncertaintyMs)
	}
	return "", ""
}
