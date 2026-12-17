package quality

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// ReportSchema is the deterministic, derived quality report contract.
const ReportSchema = "workbench.quality/1"

// Params contains every signature, state and baseline-selection threshold. These are
// measured defaults on the 12-12 training clips, not calibrated probabilities.
type Params struct {
	ColourRatio          float64 `json:"colour_ratio"`
	MADMultiplier        float64 `json:"mad_multiplier"`
	TearingMADMultiplier float64 `json:"tearing_mad_multiplier"`
	ChromaMADMultiplier  float64 `json:"chroma_mad_multiplier"`
	StaticHFMin          float64 `json:"static_hf_min"`
	StaticDiffMin        float64 `json:"static_diff_min"`
	StaticSatMax         float64 `json:"static_sat_max"`
	NoPictureShare       float64 `json:"no_picture_share"`
	BreakupShare         float64 `json:"breakup_share"`
	MatchMax             float64 `json:"match_max"`
	FrozenMax            float64 `json:"frozen_max"`
	BlackMax             float64 `json:"black_max"`
	NoPictureSDMax       float64 `json:"no_picture_sd_max"`
	FallbackFailShare    float64 `json:"fallback_fail_share"`
}

// DefaultParams returns a fresh value so callers cannot mutate shared defaults.
func DefaultParams() Params {
	return Params{
		ColourRatio: 0.1, MADMultiplier: 6, TearingMADMultiplier: 3,
		ChromaMADMultiplier: 3, MatchMax: 0.1, FrozenMax: 0.1,
		BlackMax: 16, NoPictureSDMax: 5, FallbackFailShare: 0.5,
		StaticHFMin: 25, StaticDiffMin: 30, StaticSatMax: 1,
		NoPictureShare: 0.8, BreakupShare: 0.05,
	}
}

// Frame contains picture measures and the match of the transition into this
// frame. Nil change or match means unmeasured, never zero. Plain HF is used
// only for the absolute receiver-static state, never as a breakup signature.
type Frame struct {
	Sat, RowJit, HFExc, LumaMean, LumaSD, HF, ChromaHF float64
	DiffPrev, Match                                    *float64
}

// Clip is the entire input to the index. There is deliberately no radio input.
// Recorder groups clips by dimensions and nominal rational rate, as align does.
type Clip struct {
	ID, Recorder   string
	FPSNum, FPSDen int
	Frames         []Frame
}

// Spread records a median and its unscaled median absolute deviation.
type Spread struct {
	Median float64 `json:"median"`
	MAD    float64 `json:"mad"`
}

// Baseline contains the relative signature references.
type Baseline struct {
	Sat      Spread `json:"sat"`
	RowJit   Spread `json:"rowjit"`
	HFExc    Spread `json:"hf_exc"`
	ChromaHF Spread `json:"chroma_hf"`
}

// Second contains shares of all frames in the bin. Snow is null if no match
// was measured in the bin. With partial matches its denominator is still all
// frames, so it and breakup are lower bounds when match coverage is incomplete.
type Second struct {
	Frames        int      `json:"frames"`
	MatchedFrames int      `json:"matched_frames"`
	Breakup       float64  `json:"breakup"`
	Colour        float64  `json:"colour"`
	Tearing       float64  `json:"tearing"`
	Snow          *float64 `json:"snow"`
	Frozen        float64  `json:"frozen"`
	Black         float64  `json:"black"`
	NoPicture     float64  `json:"no_picture"`
	State         string   `json:"state"`
}

// ClipQuality names baseline provenance and the source-relative bins.
type ClipQuality struct {
	ID                   string    `json:"id"`
	Baseline             *Baseline `json:"baseline"`
	BaselineBasis        string    `json:"baseline_basis"`
	BaselineClips        []string  `json:"baseline_clips"`
	ProvisionalFailShare float64   `json:"provisional_fail_share"`
	Seconds              []Second  `json:"seconds"`
}

// Report is the quality command's sole stdout document.
type Report struct {
	Schema      string        `json:"schema"`
	Version     string        `json:"version"`
	Session     string        `json:"session"`
	Params      Params        `json:"params"`
	OK          bool          `json:"ok"`
	Error       string        `json:"error,omitempty"`
	Clips       []ClipQuality `json:"clips"`
	Unavailable []Unavailable `json:"unavailable"`
}

// Unavailable names a missing or failed cache input and its reason.
type Unavailable struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// Analyze uses local baselines first. A failure is no-picture or any signature
// under that local baseline. More than FallbackFailShare failures uses pooled
// picture frames from other, non-majority-failing clips of the same recorder.
// Donors are decided once from local baselines, never recursively or by order.
// A missing donor keeps the local baseline and explicitly names that fallback.
func Analyze(clips []Clip, p Params) ([]ClipQuality, error) {
	if err := validateParams(p); err != nil {
		return nil, err
	}
	ordered := slices.Clone(clips)
	slices.SortFunc(ordered, func(a, b Clip) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	local := make([]*Baseline, len(ordered))
	failed := make([]float64, len(ordered))
	for i, c := range ordered {
		if i > 0 && c.ID == ordered[i-1].ID {
			return nil, errors.New("duplicate quality clip id")
		}
		if err := validateClip(c); err != nil {
			return nil, fmt.Errorf("%s: %w", c.ID, err)
		}
		local[i] = baseline(c.Frames, p)
		for _, f := range c.Frames {
			if s := signatures(f, local[i], p); s.any() || noPicture(f, p) {
				failed[i]++
			}
		}
		if len(c.Frames) > 0 {
			failed[i] /= float64(len(c.Frames))
		}
	}
	out := make([]ClipQuality, 0, len(ordered))
	for i, c := range ordered {
		b, basis, from := local[i], "clip", []string{c.ID}
		if failed[i] > p.FallbackFailShare {
			var frames []Frame
			from = []string{}
			for j, d := range ordered {
				if j != i && c.Recorder != "" && d.Recorder == c.Recorder && failed[j] <= p.FallbackFailShare && local[j] != nil {
					frames = append(frames, d.Frames...)
					from = append(from, d.ID)
				}
			}
			if len(from) > 0 {
				b, basis = baseline(frames, p), "session-same-recorder"
			} else {
				basis, from = "clip-no-session-baseline", []string{c.ID}
			}
		}
		out = append(out, ClipQuality{c.ID, b, basis, from, failed[i], binBreakup(c, b, p)})
	}
	return out, nil
}

func validateParams(p Params) error {
	for _, v := range []float64{p.ColourRatio, p.MADMultiplier, p.TearingMADMultiplier, p.ChromaMADMultiplier, p.StaticHFMin, p.StaticDiffMin, p.StaticSatMax, p.NoPictureShare, p.BreakupShare, p.MatchMax, p.FrozenMax, p.BlackMax, p.NoPictureSDMax, p.FallbackFailShare} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return errors.New("quality params must be finite and nonnegative")
		}
	}
	if p.ColourRatio > 1 || p.FallbackFailShare > 1 || p.NoPictureShare > 1 || p.BreakupShare > 1 {
		return errors.New("quality ratio params must be at most one")
	}
	return nil
}

func validateClip(c Clip) error {
	// Bound integer clock products and the output allocation, as lanes does.
	if c.FPSNum <= 0 || c.FPSDen <= 0 || c.FPSNum > 1e9 || c.FPSDen > 1e9 {
		return ErrClock
	}
	if len(c.Frames) > 0 && int64(len(c.Frames)-1)*int64(c.FPSDen)/int64(c.FPSNum) >= 1<<20 {
		return ErrClock
	}
	for _, f := range c.Frames {
		values := []float64{f.Sat, f.RowJit, f.HFExc, f.LumaMean, f.LumaSD, f.HF, f.ChromaHF}
		for _, v := range []*float64{f.DiffPrev, f.Match} {
			if v != nil {
				values = append(values, *v)
			}
		}
		for _, v := range values {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return errors.New("nonfinite picture measure")
			}
		}
	}
	return nil
}

func noPicture(f Frame, p Params) bool {
	return f.LumaSD <= p.NoPictureSDMax || f.LumaMean <= p.BlackMax ||
		f.HF >= p.StaticHFMin && f.Sat <= p.StaticSatMax && f.DiffPrev != nil && *f.DiffPrev >= p.StaticDiffMin
}

func baseline(frames []Frame, p Params) *Baseline {
	var sat, row, hf, chroma []float64
	for _, f := range frames {
		if !noPicture(f, p) {
			sat = append(sat, f.Sat)
			row = append(row, f.RowJit)
			hf = append(hf, f.HFExc)
			chroma = append(chroma, f.ChromaHF)
		}
	}
	if len(sat) == 0 {
		return nil
	}
	return &Baseline{spread(sat), spread(row), spread(hf), spread(chroma)}
}

func spread(v []float64) Spread {
	m := middle(v)
	for i, x := range v {
		v[i] = math.Abs(x - m)
	}
	return Spread{m, middle(v)}
}
func middle(v []float64) float64 {
	slices.Sort(v)
	n := len(v)
	if n%2 == 0 {
		return (v[n/2-1] + v[n/2]) / 2
	}
	return v[n/2]
}

type signature struct{ colour, tearing, snow, frozen, black bool }

func (s signature) any() bool { return s.colour || s.tearing || s.snow || s.frozen }
func signatures(f Frame, b *Baseline, p Params) signature {
	// No-picture is a state, never a breakup signature. Black remains an
	// explanatory share, but does not make any() true for absent picture.
	if noPicture(f, p) {
		return signature{black: f.LumaMean <= p.BlackMax}
	}
	s := signature{frozen: f.DiffPrev != nil && *f.DiffPrev <= p.FrozenMax}
	if b != nil {
		excess := f.HFExc > b.HFExc.Median+p.MADMultiplier*b.HFExc.MAD
		chroma := f.ChromaHF > b.ChromaHF.Median+p.ChromaMADMultiplier*b.ChromaHF.MAD
		s.colour = f.Sat < p.ColourRatio*b.Sat.Median || chroma && excess
		s.tearing = f.RowJit > b.RowJit.Median+p.TearingMADMultiplier*b.RowJit.MAD
		s.snow = excess && chroma && f.Match != nil && *f.Match < p.MatchMax
	}
	return s
}

func binBreakup(c Clip, b *Baseline, p Params) []Second {
	out := []Second{}
	for i, f := range c.Frames {
		n := int(int64(i) * int64(c.FPSDen) / int64(c.FPSNum))
		for len(out) <= n {
			out = append(out, Second{State: "no-samples"})
		}
		s := &out[n]
		s.Frames++
		sig := signatures(f, b, p)
		if sig.any() {
			s.Breakup++
		}
		if sig.colour {
			s.Colour++
		}
		if sig.tearing {
			s.Tearing++
		}
		if sig.frozen {
			s.Frozen++
		}
		if sig.black {
			s.Black++
		}
		if f.Match != nil {
			s.MatchedFrames++
			if s.Snow == nil {
				v := 0.0
				s.Snow = &v
			}
			if sig.snow {
				*s.Snow++
			}
		}
		if noPicture(f, p) {
			s.NoPicture++
		}
	}
	finishSeconds(out, p)
	return out
}

func finishSeconds(out []Second, p Params) {
	for i := range out {
		s := &out[i]
		if s.Frames == 0 {
			continue
		}
		n := float64(s.Frames)
		s.Breakup /= n
		s.Colour /= n
		s.Tearing /= n
		s.Frozen /= n
		s.Black /= n
		s.NoPicture /= n
		if s.Snow != nil {
			*s.Snow /= n
		}
		if s.NoPicture >= p.NoPictureShare {
			s.State = "no-picture"
		} else {
			s.State = "clean"
			if s.Breakup > p.BreakupShare {
				s.State = "breakup"
			}
		}
	}
}

// BreakupLanes appends to the raw recording lanes without placements or cache.
func BreakupLanes(c ClipQuality) []Lane {
	keys := []string{"breakup", "colour", "tearing", "snow", "frozen", "black", "no_picture"}
	labels := []string{"Breakup", "Colour dropout", "Tearing", "Snow", "Frozen", "Black", "No picture"}
	out := make([]Lane, len(keys))
	for i, key := range keys {
		out[i] = Lane{Key: key, Label: labels[i], Unit: "share", Lo: 0, Hi: 1, Bad: "high", V: make([]*float64, len(c.Seconds))}
	}
	for n, s := range c.Seconds {
		if s.Frames == 0 {
			continue
		}
		values := []*float64{&s.Breakup, &s.Colour, &s.Tearing, s.Snow, &s.Frozen, &s.Black, &s.NoPicture}
		for i, v := range values {
			out[i].V[n] = v
		}
	}
	return out
}
