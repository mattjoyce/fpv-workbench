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
	RowShiftMin           float64 `json:"row_shift_min"`
	RowShiftMADMultiplier float64 `json:"row_shift_mad_multiplier"`
	RowShiftMinFrames     int     `json:"row_shift_min_frames"`
	ColourRatio           float64 `json:"colour_ratio"`
	MADMultiplier         float64 `json:"mad_multiplier"`
	TearingMADMultiplier  float64 `json:"tearing_mad_multiplier"`
	ChromaMADMultiplier   float64 `json:"chroma_mad_multiplier"`
	RegionalMatchMax      float64 `json:"regional_match_max"`
	RegionalMADMultiplier float64 `json:"regional_mad_multiplier"`
	RegionalRadiusSeconds float64 `json:"regional_radius_s"`
	StaticHFMin           float64 `json:"static_hf_min"`
	StaticDiffMin         float64 `json:"static_diff_min"`
	StaticSatMax          float64 `json:"static_sat_max"`
	NoPictureShare        float64 `json:"no_picture_share"`
	BreakupMinFrames      int     `json:"breakup_min_frames"`
	RegionalMinFrames     int     `json:"regional_min_frames"`
	MatchMax              float64 `json:"match_max"`
	FrozenMax             float64 `json:"frozen_max"`
	BlackMax              float64 `json:"black_max"`
	NoPictureSDMax        float64 `json:"no_picture_sd_max"`
	FallbackFailShare     float64 `json:"fallback_fail_share"`
}

// DefaultParams returns a fresh value so callers cannot mutate shared defaults.
func DefaultParams() Params {
	return Params{
		RowShiftMin: 1, RowShiftMADMultiplier: 6, RowShiftMinFrames: 1,
		ColourRatio: 0.1, MADMultiplier: 6, TearingMADMultiplier: 3,
		ChromaMADMultiplier: 3, RegionalMatchMax: 0.3, RegionalMADMultiplier: 6, RegionalRadiusSeconds: 1, MatchMax: 0.1, FrozenMax: 0.1,
		BlackMax: 16, NoPictureSDMax: 5, FallbackFailShare: 0.5,
		StaticHFMin: 25, StaticDiffMin: 30, StaticSatMax: 1,
		NoPictureShare: 0.8, BreakupMinFrames: 3, RegionalMinFrames: 1,
	}
}

// Frame contains picture measures and the match of the transition into this
// frame. Nil change or match means unmeasured, never zero. Plain HF is used
// only for the absolute receiver-static state, never as a breakup signature.
type Frame struct {
	Sat, RowJit, HFExc, LumaMean, LumaSD, HF, ChromaHF float64
	DiffPrev, Match                                    *float64
	BandRowJit, BandChromaHF                           float64
	ChromaBurst                                        *float64
	RowShift                                           *float64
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
	Sat          Spread `json:"sat"`
	RowJit       Spread `json:"rowjit"`
	HFExc        Spread `json:"hf_exc"`
	ChromaHF     Spread `json:"chroma_hf"`
	BandRowJit   Spread `json:"band_rowjit"`
	BandChromaHF Spread `json:"band_chroma_hf"`
	ChromaBurst  Spread `json:"chroma_burst"`
	RowShift     Spread `json:"row_shift"`
}

// Second divides damage counts by picture frames. Black and NoPicture use all
// frames. MatchedFrames counts picture frames with measured incoming match.
// Snow is null without such matches. RegionalMeasuredFrames requires both
// incoming match and chroma burst. Missing inputs make damage a lower bound.
type Second struct {
	RowShiftMeasuredFrames int      `json:"row_shift_measured_frames"`
	RowShift               float64  `json:"row_shift"`
	Frames                 int      `json:"frames"`
	PictureFrames          int      `json:"picture_frames"`
	MatchedFrames          int      `json:"matched_frames"`
	RegionalMeasuredFrames int      `json:"regional_measured_frames"`
	Breakup                float64  `json:"breakup"`
	Regional               float64  `json:"regional"`
	ColourLoss             float64  `json:"colour_loss"`
	ColourNoise            float64  `json:"colour_noise"`
	Tearing                float64  `json:"tearing"`
	Snow                   *float64 `json:"snow"`
	Frozen                 float64  `json:"frozen"`
	Black                  float64  `json:"black"`
	NoPicture              float64  `json:"no_picture"`
	State                  string   `json:"state"`
}

// ClipQuality names baseline provenance and the source-relative bins.
type ClipQuality struct {
	ID                   string    `json:"id"`
	Baseline             *Baseline `json:"baseline"`
	BaselineBasis        string    `json:"baseline_basis"`
	BaselineNote         string    `json:"baseline_note,omitempty"`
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
		for j, f := range c.Frames {
			if s := signatures(f, frameBaseline(c, j, local[i], p), p); s.any() || noPicture(f, p) {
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
		note := ""
		if b != nil && b.Sat.Median == 0 {
			note = "zero saturation baseline disables colour_loss"
		}
		out = append(out, ClipQuality{ID: c.ID, Baseline: b, BaselineBasis: basis, BaselineNote: note, BaselineClips: from, ProvisionalFailShare: failed[i], Seconds: binBreakup(c, b, p)})
	}
	return out, nil
}

func validateParams(p Params) error {
	if p.BreakupMinFrames < 1 || p.RegionalMinFrames < 1 || p.RowShiftMinFrames < 1 {
		return errors.New("breakup, regional and row-shift minimum frames must be positive")
	}
	for _, v := range []float64{p.RowShiftMin, p.RowShiftMADMultiplier, p.ColourRatio, p.MADMultiplier, p.TearingMADMultiplier, p.ChromaMADMultiplier, p.RegionalMatchMax, p.RegionalMADMultiplier, p.RegionalRadiusSeconds, p.StaticHFMin, p.StaticDiffMin, p.StaticSatMax, p.NoPictureShare, p.MatchMax, p.FrozenMax, p.BlackMax, p.NoPictureSDMax, p.FallbackFailShare} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return errors.New("quality params must be finite and nonnegative")
		}
	}
	if p.ColourRatio > 1 || p.FallbackFailShare > 1 || p.NoPictureShare > 1 {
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
		values := []float64{f.Sat, f.RowJit, f.HFExc, f.LumaMean, f.LumaSD, f.HF, f.ChromaHF, f.BandRowJit, f.BandChromaHF}
		for _, v := range []*float64{f.DiffPrev, f.Match, f.ChromaBurst, f.RowShift} {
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
	var sat, row, hf, chroma, bandRow, bandChroma, bursts, shifts []float64
	for _, f := range frames {
		if !noPicture(f, p) {
			sat = append(sat, f.Sat)
			row = append(row, f.RowJit)
			hf = append(hf, f.HFExc)
			chroma = append(chroma, f.ChromaHF)
			bandRow = append(bandRow, f.BandRowJit)
			bandChroma = append(bandChroma, f.BandChromaHF)
			if f.RowShift != nil {
				shifts = append(shifts, *f.RowShift)
			}
			if f.ChromaBurst != nil {
				bursts = append(bursts, *f.ChromaBurst)
			}
		}
	}
	if len(sat) == 0 {
		return nil
	}
	// With no measured bursts the reference is zero. Missing bursts cannot
	// flag, and a measured zero must strictly exceed zero before it can flag.
	burst := Spread{}
	if len(bursts) > 0 {
		burst = spread(bursts)
	}
	shift := Spread{}
	if len(shifts) > 0 {
		shift = spread(shifts)
	}
	return &Baseline{spread(sat), spread(row), spread(hf), spread(chroma), spread(bandRow), spread(bandChroma), burst, shift}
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

type signature struct{ colourLoss, colourNoise, tearing, snow, frozen, black, regional, rowShift bool }

func (s signature) any() bool {
	return s.colourLoss || s.colourNoise || s.tearing || s.snow || s.frozen
}
func signatures(f Frame, b *Baseline, p Params) signature {
	// No-picture is a state, never a breakup signature. Black remains an
	// explanatory share, but does not make any() true for absent picture.
	if noPicture(f, p) {
		return signature{black: f.LumaMean <= p.BlackMax}
	}
	s := signature{frozen: f.DiffPrev != nil && *f.DiffPrev <= p.FrozenMax}
	if b != nil {
		// Explicit product rounding prevents fused multiply-add from moving exact
		// threshold equality between arm64 and amd64.
		excess := f.HFExc > b.HFExc.Median+float64(p.MADMultiplier*b.HFExc.MAD)
		chroma := f.ChromaHF > b.ChromaHF.Median+float64(p.ChromaMADMultiplier*b.ChromaHF.MAD)
		lowMatch := f.Match != nil && *f.Match < p.MatchMax
		s.colourLoss = f.Sat < p.ColourRatio*b.Sat.Median
		s.colourNoise = chroma && excess && lowMatch
		s.tearing = f.RowJit > b.RowJit.Median+float64(p.TearingMADMultiplier*b.RowJit.MAD) && lowMatch

		// Two independent regional derivatives corroborate local damage.
		// The regional path tolerates a weaker camera match than the global path.
		bandRow := f.BandRowJit > b.BandRowJit.Median+float64(p.RegionalMADMultiplier*b.BandRowJit.MAD)
		bandHF := f.BandChromaHF > b.BandChromaHF.Median+float64(p.RegionalMADMultiplier*b.BandChromaHF.MAD)
		burst := f.Match != nil && *f.Match < p.RegionalMatchMax && f.ChromaBurst != nil && *f.ChromaBurst > max(0, b.ChromaBurst.Median+float64(p.RegionalMADMultiplier*b.ChromaBurst.MAD))
		s.rowShift = f.RowShift != nil && *f.RowShift > max(p.RowShiftMin, b.RowShift.Median+float64(p.RowShiftMADMultiplier*b.RowShift.MAD))
		s.tearing = s.tearing || bandRow && burst || s.rowShift
		s.colourNoise = s.colourNoise || bandHF && burst
		s.regional = burst && (bandRow || bandHF)
		s.snow = excess && lowMatch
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
		sig := signatures(f, frameBaseline(c, i, b, p), p)
		if sig.any() {
			s.Breakup++
		}
		if sig.rowShift {
			s.RowShift++
		}
		if sig.regional {
			s.Regional++
		}
		if sig.colourLoss {
			s.ColourLoss++
		}
		if sig.colourNoise {
			s.ColourNoise++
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
		if !noPicture(f, p) {
			s.PictureFrames++
			if f.RowShift != nil {
				s.RowShiftMeasuredFrames++
			}
		}
		if f.Match != nil && !noPicture(f, p) {
			s.MatchedFrames++
			if f.ChromaBurst != nil {
				s.RegionalMeasuredFrames++
			}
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
		flagged, regional, shift := int(s.Breakup), int(s.Regional), int(s.RowShift)
		s.Black /= float64(s.Frames)
		s.NoPicture /= float64(s.Frames)
		if s.PictureFrames > 0 {
			n := float64(s.PictureFrames)
			s.Breakup /= n
			s.Regional /= n
			s.RowShift /= n
			s.ColourLoss /= n
			s.ColourNoise /= n
			s.Tearing /= n
			s.Frozen /= n
			if s.Snow != nil {
				*s.Snow /= n
			}
		}
		s.State = "clean"
		if s.PictureFrames == 0 || s.NoPicture >= p.NoPictureShare {
			s.State = "no-picture"
		} else if flagged >= p.BreakupMinFrames || regional >= p.RegionalMinFrames || shift >= p.RowShiftMinFrames {
			s.State = "breakup"
		}
	}
}

// BreakupLanes appends to the raw recording lanes without placements or cache.
func BreakupLanes(c ClipQuality) []Lane {
	keys := []string{"breakup", "colour_loss", "colour_noise", "tearing", "snow", "frozen", "black", "no_picture"}
	labels := []string{"Breakup", "Colour loss", "Colour noise", "Tearing", "Snow", "Frozen", "Black", "No picture"}
	out := make([]Lane, len(keys))
	for i, key := range keys {
		out[i] = Lane{Key: key, Label: labels[i], Unit: "share", Lo: 0, Hi: 1, Bad: "high", V: make([]*float64, len(c.Seconds))}
	}
	for n, s := range c.Seconds {
		if s.Frames == 0 {
			continue
		}
		values := []*float64{&s.Breakup, &s.ColourLoss, &s.ColourNoise, &s.Tearing, s.Snow, &s.Frozen, &s.Black, &s.NoPicture}
		for i, v := range values {
			if s.PictureFrames > 0 || i >= len(values)-2 {
				out[i].V[n] = v
			}
		}
	}
	return out
}

// frameBaseline keeps the clip's references for whole-frame signatures. Each
// regional and row-shift reference also respects the surrounding picture frames within the
// reported radius. Taking the larger median and MAD prevents a sustained OSD
// or scene from becoming damage solely because the rest of the clip differs.
// The full cached clip is available, so this symmetric window adds no state.
func frameBaseline(c Clip, i int, b *Baseline, p Params) *Baseline {
	f := c.Frames[i]
	regionalCandidate := f.Match != nil && *f.Match < p.RegionalMatchMax && f.ChromaBurst != nil && *f.ChromaBurst > 0
	shiftCandidate := f.RowShift != nil && *f.RowShift > p.RowShiftMin
	if b == nil || noPicture(f, p) || !regionalCandidate && !shiftCandidate {
		return b
	}
	radius := int(math.Min(float64(len(c.Frames)), p.RegionalRadiusSeconds*float64(c.FPSNum)/float64(c.FPSDen)))
	var rows, hf, chromaRows, shifts []float64
	for _, f := range c.Frames[max(0, i-radius):min(len(c.Frames), i+radius+1)] {
		if !noPicture(f, p) {
			if f.RowShift != nil {
				shifts = append(shifts, *f.RowShift)
			}
			rows = append(rows, f.BandRowJit)
			hf = append(hf, f.BandChromaHF)
			if f.ChromaBurst != nil {
				chromaRows = append(chromaRows, *f.ChromaBurst)
			}
		}
	}
	if len(rows) == 0 {
		return b
	}
	out := *b
	conservative := func(clip Spread, v []float64) Spread {
		local := spread(v)
		return Spread{max(clip.Median, local.Median), max(clip.MAD, local.MAD)}
	}
	if len(shifts) > 0 {
		out.RowShift = conservative(b.RowShift, shifts)
	}
	out.BandRowJit = conservative(b.BandRowJit, rows)
	out.BandChromaHF = conservative(b.BandChromaHF, hf)
	if len(chromaRows) > 0 {
		out.ChromaBurst = conservative(b.ChromaBurst, chromaRows)
	}
	return &out
}
