package events

import (
	"cmp"
	"math"
	"slices"

	"github.com/mattjoyce/fpv-workbench/internal/align"
)

// How a clip time was reached.
const (
	// BasisLog means the clip was placed on the event's own log by the fit of
	// 3.2, so the clip time is the event's time in the log less the clip's offset
	// on it, and the radio never comes into it.
	BasisLog = "fitted-on-log"
	// BasisRadioClock means the clip was not fitted to the event's log (a log under
	// 20 s is not fitted to any clip), so the clip time is the event's instant on
	// the radio clock less the clip's start on it, which goes through the clip's
	// best placement and the log's own.
	BasisRadioClock = "radio-clock"
)

// ClipRef is the clip an event falls in and where.
type ClipRef struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	// TimeS is the second of the clip's own clock the event is at, to the
	// millisecond.
	TimeS float64 `json:"time_s"`
	Basis string  `json:"basis"`
	// UncertaintyMs bounds the clip time by the placement's own reckoning, absent
	// when the placement does not give one.
	UncertaintyMs *int64 `json:"uncertainty_ms,omitempty"`
}

// clip is one placed clip, as Locate reads it.
type clip struct {
	file, sha  string
	durationS  float64
	startMs    int64
	rate       float64
	chainMs    *int64
	placements []align.ClipPlacement
}

// Clips are the placed clips of a session. The zero value holds none.
type Clips struct{ list []clip }

// Placed says whether the clip has a placement and a known length in this run.
func (c Clips) Placed(sha string) bool {
	return slices.ContainsFunc(c.list, func(cl clip) bool { return cl.sha == sha })
}

// NewClips reads the clip results of an align report. durationS gives each clip's
// length by its file, and a clip with no length is left out: an instant cannot be
// said to be in a clip that has no end.
func NewClips(results []align.Result, durationS map[string]float64) Clips {
	var c Clips
	for _, r := range results {
		if r.Job != align.VideoJob || r.Clip == nil || r.Clip.Outcome != "placed" || durationS[r.File] <= 0 {
			continue
		}
		cl := clip{file: r.File, sha: r.SHA256, durationS: durationS[r.File], startMs: r.Clip.StartMs, rate: r.Clip.Rate, placements: r.ClipPlacements}
		if cl.rate <= 0 {
			cl.rate = align.RateTrue
		}
		// The least chain uncertainty is the placement the summary's start is from.
		for _, p := range r.ClipPlacements {
			if p.ChainUncertaintyMs != nil && (cl.chainMs == nil || *p.ChainUncertaintyMs < *cl.chainMs) {
				v := *p.ChainUncertaintyMs
				cl.chainMs = &v
			}
		}
		c.list = append(c.list, cl)
	}
	slices.SortStableFunc(c.list, func(a, b clip) int { return cmp.Compare(a.startMs, b.startMs) })
	return c
}

// At is where an event is: in a blackbox log at a time since the log's first
// frame, or only at an instant on the radio clock (a radio event, or an event in
// a log that was not placed has no instant and so is left without a clip unless
// its log is one a clip was fitted to).
type At struct {
	// File and Log name the blackbox log, empty for a radio event. OffsetS is the
	// time since the log's first frame.
	File    string
	Log     int
	OffsetS float64
	// InstantMs is the instant on the radio clock, and HasInstant whether there is
	// one.
	InstantMs  int64
	HasInstant bool
	// LogUncertaintyMs is the placement's bound on the event's log, for an event in
	// one. It is added to the clip's chain when the clip is reached through the radio
	// clock, since the instant is the log's start plus the offset. Absent for a radio
	// event, whose instant is the radio's own, and when the log's bound is unknown.
	LogUncertaintyMs *int64
}

// Locate finds the clip an event is in. A clip fitted to the event's own log is
// preferred to one reached through the radio clock, since the fit is direct. Of
// the rest, the clip that started first wins, and none is a nil result.
func (c Clips) Locate(at At) *ClipRef {
	var viaClock *ClipRef
	for _, cl := range c.list {
		fitted := false // the clip has a fit to the event's own log
		if at.File != "" {
			for _, p := range cl.placements {
				if p.ReferenceFile != at.File || p.ReferenceLog != at.Log {
					continue
				}
				fitted = true
				rate := p.ClipRate
				if rate <= 0 {
					rate = cl.rate
				}
				t := (at.OffsetS - float64(p.OffsetMs)/1000) / rate
				if t >= 0 && t <= cl.durationS {
					u := p.UncertaintyMs
					return &ClipRef{File: cl.file, SHA256: cl.sha, TimeS: ms(t), Basis: BasisLog, UncertaintyMs: &u}
				}
			}
		}
		// A clip fitted to the event's log has said where the event is in it, so when
		// that is outside the clip the radio clock does not overrule the fit.
		if viaClock == nil && at.HasInstant && !fitted {
			t := float64(at.InstantMs-cl.startMs) / 1000 / cl.rate
			if t >= 0 && t <= cl.durationS {
				viaClock = &ClipRef{File: cl.file, SHA256: cl.sha, TimeS: ms(t), Basis: BasisRadioClock, UncertaintyMs: cl.chainMs}
				if at.File != "" { // the event's own log is one more link in the chain
					viaClock.UncertaintyMs = nil
					if cl.chainMs != nil && at.LogUncertaintyMs != nil {
						sum := *cl.chainMs + *at.LogUncertaintyMs
						viaClock.UncertaintyMs = &sum
					}
				}
			}
		}
	}
	return viaClock
}

// ms rounds seconds to the millisecond.
func ms(s float64) float64 { return math.Round(s*1000) / 1000 }

// Cover is a clip and how much of a blackbox log's arm it holds.
type Cover struct {
	File   string
	SHA256 string
	// ArmAtS is the second of the clip's own clock at which the log's first frame
	// falls, negative when the clip began after the log did.
	ArmAtS float64
	// Covers is "whole" when the clip holds the whole arm, "start-cut" when it
	// began after the arm did, "end-cut" when it ended before the arm, "partial"
	// when both, and "no-arm" when the arm is not in the clip at all: the words of
	// activity.flight's recordings.
	Covers string
	// Basis is how the clip was reached: BasisLog when it was fitted to this log,
	// BasisRadioClock when the log's first frame was taken through the radio clock.
	Basis string
}

// Covering lists the clips that hold some of a log's arm, in the order the clips
// start, each with where the log's arm begins on it and how much of the arm it
// holds. A clip fitted to the log is read by that fit, and any other by the radio
// clock, from the log's first frame at startMs (a log that was not placed has none:
// pass hasStart false, and only a fitted clip is listed). armS is the arm's length
// in seconds.
func (c Clips) Covering(file string, log int, startMs int64, hasStart bool, armS float64) []Cover {
	var out []Cover
	for _, cl := range c.list {
		var from, rate float64
		basis := ""
		for _, p := range cl.placements {
			if p.ReferenceFile == file && p.ReferenceLog == log {
				rate = p.ClipRate
				if rate <= 0 {
					rate = cl.rate
				}
				from, basis = -float64(p.OffsetMs)/1000/rate, BasisLog
				break
			}
		}
		if basis == "" {
			if !hasStart {
				continue
			}
			rate = cl.rate
			from, basis = float64(startMs-cl.startMs)/1000/rate, BasisRadioClock
		}
		to := from + armS/rate
		startIn, endIn := from >= 0, to <= cl.durationS
		covers := "whole"
		switch {
		case to < 0 || from > cl.durationS:
			covers = "no-arm"
		case !startIn && !endIn:
			covers = "partial"
		case !startIn:
			covers = "start-cut"
		case !endIn:
			covers = "end-cut"
		}
		out = append(out, Cover{File: cl.file, SHA256: cl.sha, ArmAtS: ms(from), Covers: covers, Basis: basis})
	}
	return out
}
