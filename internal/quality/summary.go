package quality

// SummaryMethod is the identity of this interpretation of cached picture stats.
// A changed algorithm or Params requires a new method identity.
const (
	SummaryMethod = "workbench-breakup-2"
	// These pins describe SummaryMethod, independent of the workbench release.
	// Change the method identity before changing its algorithm or defaults.
	summaryAlgorithm    = "picture-signatures-2/30s-picture-bins/merge-0.3s"
	summaryParamsSHA256 = "cd194dccc0d430730df2667a1bd31a72382afd73fa5da7651f7d494cfd942b25"
)

// SummaryBinSeconds and SummaryMergeGapSeconds are on the clip's own clock.
const (
	SummaryBinSeconds      = 30
	SummaryMergeGapSeconds = 0.3
)

// Summary contains counts before the Anam boundary rounds and spells numbers.
// Frames counts analysed picture frames, excluding no-picture frames.
// Fractions use that same denominator. Run lengths include the gaps merged into
// them, while NoPictureSeconds independently counts absent picture.
type Summary struct {
	DurationSeconds, FPS, Fraction, NoPictureSeconds float64
	Frames, Events                                   int
	TotalSeconds, LongestSeconds, MedianSeconds      float64
	Bins                                             []SummaryBin
}

// SummaryBin covers a half-open range, including the last frame's duration.
type SummaryBin struct {
	From, To, Fraction float64
}

// Summarize applies the same frame signatures as Analyze, with its selected
// baseline. It has no placement or radio input and writes no cache.
func Summarize(c Clip, b *Baseline, p Params) (Summary, error) {
	if err := validateParams(p); err != nil {
		return Summary{}, err
	}
	if err := validateClip(c); err != nil {
		return Summary{}, err
	}
	s := Summary{FPS: float64(c.FPSNum) / float64(c.FPSDen), Bins: []SummaryBin{}}
	seconds := func(n int) float64 { return float64(int64(n)*int64(c.FPSDen)) / float64(c.FPSNum) }
	s.DurationSeconds = seconds(len(c.Frames))
	bins, all, absent, runs := countSummary(c, b, p)
	picture, bad := all.picture, all.bad
	s.Frames = picture
	if picture > 0 {
		s.Fraction = float64(bad) / float64(picture)
	}
	s.NoPictureSeconds = seconds(absent)
	for n, b := range bins {
		if b.picture == 0 {
			continue
		}
		v := SummaryBin{From: float64(n * SummaryBinSeconds), To: min(float64((n+1)*SummaryBinSeconds), s.DurationSeconds)}
		v.Fraction = float64(b.bad) / float64(b.picture)
		s.Bins = append(s.Bins, v)
	}
	s.Events, s.TotalSeconds, s.LongestSeconds, s.MedianSeconds = summarizeRuns(runs, seconds)
	return s, nil
}

type summaryCount struct{ picture, bad int }

func countSummary(c Clip, b *Baseline, p Params) (bins []summaryCount, all summaryCount, absent int, runs []int) {
	start, end := -1, 0
	// Integer clock arithmetic makes the inclusive 0.3 s boundary exact on
	// integer and NTSC rates, without accumulated floating point time.
	maxGap := int(3 * int64(c.FPSNum) / (10 * int64(c.FPSDen)))
	for i, f := range c.Frames {
		n := int(int64(i) * int64(c.FPSDen) / (SummaryBinSeconds * int64(c.FPSNum)))
		for len(bins) <= n {
			bins = append(bins, summaryCount{})
		}
		if noPicture(f, p) {
			absent++
			continue
		}
		all.picture++
		bins[n].picture++
		if !signatures(f, frameBaseline(c, i, b, p), p).any() {
			continue
		}
		all.bad++
		bins[n].bad++
		if start >= 0 && i-end > maxGap {
			runs = append(runs, end-start)
			start = -1
		}
		if start < 0 {
			start = i
		}
		end = i + 1
	}
	if start >= 0 {
		runs = append(runs, end-start)
	}
	return bins, all, absent, runs
}

func summarizeRuns(runs []int, seconds func(int) float64) (events int, totalS, longestS, medianS float64) {
	if len(runs) == 0 {
		return 0, 0, 0, 0
	}
	total, longest := 0, 0
	durations := make([]float64, len(runs))
	for i, n := range runs {
		total += n
		longest = max(longest, n)
		durations[i] = seconds(n)
	}
	return len(runs), seconds(total), seconds(longest), middle(durations)
}
