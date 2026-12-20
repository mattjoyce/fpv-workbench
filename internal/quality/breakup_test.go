package quality

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func number(v float64) *float64 { return &v }
func madeClip(id string, n int) Clip {
	c := Clip{ID: id, Recorder: "720x480@60/1", FPSNum: 60, FPSDen: 1, Frames: make([]Frame, n)}
	for i := range c.Frames {
		c.Frames[i] = Frame{Sat: 20, RowJit: 2, HFExc: 3, LumaMean: 100, LumaSD: 30, DiffPrev: number(2), Match: number(0.5)}
	}
	return c
}
func analyzeOne(t *testing.T, c Clip) ClipQuality {
	t.Helper()
	out, err := Analyze([]Clip{c}, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	return out[0]
}

func TestBreakupInvariance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Frame)
	}{
		{"half saturation", func(f *Frame) { f.Sat /= 2; f.ChromaHF /= 2 }},
		{"still texture", func(f *Frame) { f.HFExc += 40 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := madeClip("clip", 120)
			for i := range c.Frames {
				noise := float64(i%11-5) / 10
				c.Frames[i].Sat += noise
				c.Frames[i].RowJit += noise / 5
				c.Frames[i].HFExc += noise / 3
				c.Frames[i].ChromaHF = 1 + noise/5
			}
			for i := 70; i < 87; i++ {
				c.Frames[i].Sat = 1
				c.Frames[i].HFExc = 30
				c.Frames[i].ChromaHF = 10
				c.Frames[i].Match = number(0.01)
			}
			before := analyzeOne(t, c)
			if before.Baseline.Sat.MAD == 0 || before.Baseline.RowJit.MAD == 0 || before.Baseline.HFExc.MAD == 0 || before.Baseline.ChromaHF.MAD == 0 {
				t.Fatal("invariance needs nonzero MAD")
			}
			for i := range c.Frames {
				tc.change(&c.Frames[i])
			}
			after := analyzeOne(t, c)
			if !reflect.DeepEqual(before.Seconds, after.Seconds) {
				t.Fatalf("shares changed: %+v -> %+v", before.Seconds, after.Seconds)
			}
			if before.Seconds[1].ColourLoss != 17.0/60 || before.Seconds[1].ColourNoise != 17.0/60 || *before.Seconds[1].Snow != 17.0/60 || before.Seconds[1].Breakup != 17.0/60 {
				t.Fatal(before.Seconds)
			}
		})
	}
}

func TestSignatureThresholds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Frame)
		want   signature
	}{
		{"clean", func(*Frame) {}, signature{}},
		{"colour", func(f *Frame) { f.Sat = 1 }, signature{colourLoss: true}},
		{"colour boundary", func(f *Frame) { f.Sat = 2 }, signature{}},
		{"tear", func(f *Frame) { f.RowJit = 6; f.Match = number(0.01) }, signature{tearing: true}},
		{"tear boundary", func(f *Frame) { f.RowJit = 5 }, signature{}},
		{"snow", func(f *Frame) { f.HFExc = 10; f.ChromaHF = 10; f.Match = number(0.01) }, signature{colourNoise: true, snow: true}},
		{"snow without colour", func(f *Frame) { f.HFExc = 10; f.Match = number(0.01) }, signature{snow: true}},
		{"matched OSD", func(f *Frame) { f.RowJit = 10; f.HFExc = 20; f.ChromaHF = 20 }, signature{}},
		{"persistent detail", func(f *Frame) { f.HFExc = 10 }, signature{}},
		{"match missing", func(f *Frame) { f.HFExc = 10; f.Match = nil }, signature{}},
		{"match boundary", func(f *Frame) { f.HFExc = 10; f.Match = number(0.1) }, signature{}},
		{"frozen", func(f *Frame) { f.DiffPrev = number(0.1) }, signature{frozen: true}},
		{"first frame", func(f *Frame) { f.DiffPrev = nil }, signature{}},
		{"black", func(f *Frame) { f.LumaMean = 16 }, signature{black: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := madeClip("c", 1).Frames[0]
			tc.change(&f)
			b := &Baseline{Sat: Spread{20, 1}, RowJit: Spread{2, 1}, HFExc: Spread{3, 1}, ChromaHF: Spread{1, 1}}
			if got := signatures(f, b, DefaultParams()); got != tc.want {
				t.Fatalf("%+v want %+v", got, tc.want)
			}
		})
	}
}

func TestBaselineFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		fail     int
		recorder string
		basis    string
		sat      float64
	}{
		{"majority", 7, "720x480@60/1", "session-same-recorder", 20},
		{"exact half", 5, "720x480@60/1", "clip", 100},
		{"other recorder", 7, "other", "clip-no-session-baseline", 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target := madeClip("a", 10)
			donor := madeClip("b", 10)
			donor.Recorder = tc.recorder
			for i := range target.Frames {
				target.Frames[i].Sat = 100
				if i < tc.fail {
					target.Frames[i].DiffPrev = number(0)
				}
			}
			// No-picture frames never bias the baseline, even in a donor.
			donor.Frames[0].LumaSD = 0
			donor.Frames[0].Sat = 1000
			out, err := Analyze([]Clip{donor, target}, DefaultParams())
			if err != nil {
				t.Fatal(err)
			}
			got := out[0]
			if got.BaselineBasis != tc.basis || got.Baseline.Sat.Median != tc.sat {
				t.Fatalf("%+v", got)
			}
			if tc.basis == "session-same-recorder" && !reflect.DeepEqual(got.BaselineClips, []string{"b"}) {
				t.Fatal(got.BaselineClips)
			}
		})
	}
	// An all-no-picture target still inherits; an all-no-picture donor cannot lend.
	target, donor := madeClip("a", 3), madeClip("b", 3)
	for i := range target.Frames {
		target.Frames[i].LumaSD = 0
	}
	out, err := Analyze([]Clip{target, donor}, DefaultParams())
	if err != nil || out[0].BaselineBasis != "session-same-recorder" || out[0].Seconds[0].State != "no-picture" {
		t.Fatal(out, err)
	}
	for i := range donor.Frames {
		donor.Frames[i].LumaSD = 0
	}
	out, err = Analyze([]Clip{target, donor}, DefaultParams())
	if err != nil || out[0].Baseline != nil {
		t.Fatal(out, err)
	}
}

func TestBreakupBins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		num, den, n int
		counts      []int
	}{
		{"partial", 60, 1, 1, []int{1}},
		{"rational", 3, 2, 5, []int{2, 1, 2}},
		{"gap", 1, 2, 3, []int{1, 0, 1, 0, 1}},
		{"empty", 60, 1, 0, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := madeClip("c", tc.n)
			c.FPSNum, c.FPSDen = tc.num, tc.den
			for i := range c.Frames {
				c.Frames[i].Match = nil
			}
			got := analyzeOne(t, c)
			counts := []int{}
			for _, s := range got.Seconds {
				counts = append(counts, s.Frames)
				if s.Snow != nil {
					t.Fatal("invented snow without match")
				}
			}
			if !reflect.DeepEqual(counts, tc.counts) {
				t.Fatal(counts, tc.counts)
			}
			lanes := BreakupLanes(got)
			for i, s := range got.Seconds {
				if s.Frames == 0 && lanes[0].V[i] != nil {
					t.Fatal("gap not null")
				}
			}
		})
	}
}

func TestQualityReportDeterminismAndParams(t *testing.T) {
	t.Parallel()
	a, b := madeClip("a", 100), madeClip("b", 50)
	x, err := Analyze([]Clip{b, a}, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	y, err := Analyze([]Clip{a, b}, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	r := Report{Schema: ReportSchema, Params: DefaultParams(), Clips: x}
	first, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Clips = y
	second, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("nondeterministic report")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(first, &fields); err != nil {
		t.Fatal(err)
	}
	var params map[string]float64
	if err := json.Unmarshal(fields["params"], &params); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"row_shift_min": 1, "row_shift_mad_multiplier": 6, "row_shift_min_frames": 1,
		"colour_ratio": 0.1, "mad_multiplier": 6, "tearing_mad_multiplier": 3,
		"chroma_mad_multiplier": 3, "regional_match_max": 0.3, "regional_mad_multiplier": 6, "regional_radius_s": 1, "match_max": 0.1, "frozen_max": 0.1,
		"black_max": 16, "no_picture_sd_max": 5, "fallback_fail_share": 0.5,
		"static_hf_min": 25, "static_diff_min": 30, "static_sat_max": 1,
		"no_picture_share": 0.8, "breakup_min_frames": 3, "regional_min_frames": 1,
	}
	if !reflect.DeepEqual(params, want) {
		t.Fatal(params)
	}
}

func TestInvalidQualityInputs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Clip, *Params)
	}{
		{"rate", func(c *Clip, _ *Params) { c.FPSNum = 0 }},
		{"nonfinite frame", func(c *Clip, _ *Params) { c.Frames[0].Sat = math.NaN() }},
		{"regional frame bar", func(_ *Clip, p *Params) { p.RegionalMinFrames = 0 }},
		{"negative threshold", func(_ *Clip, p *Params) { p.BlackMax = -1 }},
		{"nonfinite threshold", func(_ *Clip, p *Params) { p.MADMultiplier = math.Inf(1) }},
		{"ratio", func(_ *Clip, p *Params) { p.ColourRatio = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, p := madeClip("c", 1), DefaultParams()
			tc.change(&c, &p)
			if _, err := Analyze([]Clip{c}, p); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
}

func TestBaselineMedianMAD(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		values []float64
		want   Spread
	}{
		{"odd", []float64{100, 2, 1, 3, 4}, Spread{3, 1}},
		{"even", []float64{1, 3, 5, 7}, Spread{4, 2}},
		{"flat", []float64{4, 4, 4}, Spread{4, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := madeClip("c", len(tc.values))
			for i, v := range tc.values {
				c.Frames[i].Sat = v
				c.Frames[i].RowJit = v
				c.Frames[i].HFExc = v
			}
			b := baseline(c.Frames, DefaultParams())
			if b == nil || b.Sat != tc.want || b.RowJit != tc.want || b.HFExc != tc.want {
				t.Fatal(b)
			}
		})
	}
}

func TestPictureFrameDenominators(t *testing.T) {
	t.Parallel()
	c := madeClip("mixed", 60)
	for i := 0; i < 48; i++ {
		c.Frames[i].LumaMean = 0
	}
	for i := 48; i < 51; i++ {
		c.Frames[i].Sat = 1
		c.Frames[i].RowJit = 10
		c.Frames[i].HFExc = 10
		c.Frames[i].ChromaHF = 10
		c.Frames[i].Match = number(0.01)
		c.Frames[i].DiffPrev = number(0)
	}
	s := binBreakup(c, &Baseline{Sat: Spread{20, 1}, RowJit: Spread{2, 1}, HFExc: Spread{3, 1}, ChromaHF: Spread{1, 1}}, DefaultParams())[0]
	if s.PictureFrames != 12 || s.MatchedFrames != 12 || s.Breakup != 0.25 || s.ColourLoss != 0.25 || s.ColourNoise != 0.25 || s.Tearing != 0.25 || *s.Snow != 0.25 || s.Frozen != 0.25 || s.State != "no-picture" {
		t.Fatal(s)
	}
}

func TestZeroSaturationBaselineNote(t *testing.T) {
	t.Parallel()
	c := madeClip("mono", 60)
	for i := range c.Frames {
		c.Frames[i].Sat = 0
	}
	q := analyzeOne(t, c)
	if q.BaselineNote != "zero saturation baseline disables colour_loss" || q.Seconds[0].ColourLoss != 0 {
		t.Fatal(q)
	}
}

func TestSignatureThresholdProductsRoundBeforeAdding(t *testing.T) {
	t.Parallel()
	p := DefaultParams()
	p.MADMultiplier = 3
	spread := Spread{Median: 0.3, MAD: 0.1}
	// The fused result is 0.6, one representable value below the separate sum.
	threshold := spread.Median + float64(p.MADMultiplier*spread.MAD)
	if math.FMA(p.MADMultiplier, spread.MAD, spread.Median) >= threshold {
		t.Fatal("test requires different fused rounding")
	}
	b := &Baseline{Sat: Spread{Median: 20}, RowJit: spread, HFExc: spread, ChromaHF: spread}
	c := madeClip("clip", 1)
	f := c.Frames[0]
	f.Match = number(0.01)
	f.RowJit, f.HFExc, f.ChromaHF = threshold, threshold, threshold
	if got := signatures(f, b, p); got.any() {
		t.Fatalf("threshold equality flagged %+v", got)
	}
	f.RowJit, f.HFExc, f.ChromaHF = math.Nextafter(threshold, math.Inf(1)), math.Nextafter(threshold, math.Inf(1)), math.Nextafter(threshold, math.Inf(1))
	if got := signatures(f, b, p); !got.tearing || !got.snow || !got.colourNoise {
		t.Fatalf("above threshold not flagged %+v", got)
	}
}

func TestRegionalEvidenceWithRelaxedCameraMatch(t *testing.T) {
	t.Parallel()
	b := &Baseline{Sat: Spread{20, 1}, RowJit: Spread{2, 1}, HFExc: Spread{3, 1}, ChromaHF: Spread{1, 1}, BandRowJit: Spread{4, 1}, BandChromaHF: Spread{2, 1}, ChromaBurst: Spread{1, 1}}
	for _, match := range []*float64{number(0.1), number(0.2)} {
		f := madeClip("c", 1).Frames[0]
		f.Match = match
		f.BandRowJit = 11
		if got := signatures(f, b, DefaultParams()); got.any() {
			t.Fatal("one derivative is insufficient", got)
		}
		f.BandChromaHF = 9
		if got := signatures(f, b, DefaultParams()); got.any() {
			t.Fatal(got)
		}
		f.ChromaBurst = number(8)
		if got := signatures(f, b, DefaultParams()); !got.tearing || !got.colourNoise {
			t.Fatal(got)
		}
		f.BandRowJit = 10 // Strict regional threshold equality does not tear.
		if got := signatures(f, b, DefaultParams()); got.tearing || !got.colourNoise {
			t.Fatal(got)
		}
		f.LumaMean = 0
		if got := signatures(f, b, DefaultParams()); got.any() {
			t.Fatal("no-picture is not damage", got)
		}
	}
}

func TestRegionalSceneReferenceAndStateBar(t *testing.T) {
	t.Parallel()
	c := madeClip("c", 600)
	for i := range c.Frames {
		c.Frames[i].Match = number(0.2)
		c.Frames[i].BandRowJit = 1
		c.Frames[i].BandChromaHF = 1
		c.Frames[i].ChromaBurst = number(1)
		if i >= 360 {
			c.Frames[i].BandRowJit = 10
			c.Frames[i].BandChromaHF = 10
			c.Frames[i].ChromaBurst = number(10)
		}
	}
	clean := analyzeOne(t, c)
	for _, s := range clean.Seconds {
		if s.State != "clean" {
			t.Fatal("persistent scene shift", s)
		}
	}
	c.Frames[420].BandRowJit = 30
	c.Frames[420].ChromaBurst = number(30)
	if s := analyzeOne(t, c).Seconds[7]; s.State != "breakup" || s.Regional != 1.0/60 {
		t.Fatal("isolated regional flag", s)
	}
	c.Frames[421] = c.Frames[420]
	if s := analyzeOne(t, c).Seconds[7]; s.State != "breakup" || s.Regional != 2.0/60 {
		t.Fatal("two regional frames cross the bar", s)
	}
	c.Frames[422] = c.Frames[420]
	out := analyzeOne(t, c)
	s := out.Seconds[7]
	if s.State != "breakup" || s.Breakup != 3.0/60 || s.Regional != 3.0/60 || s.Snow == nil || *s.Snow != 0 {
		t.Fatal("corroborated regional bands", s)
	}
	summary, err := Summarize(c, out.Baseline, DefaultParams())
	if err != nil || summary.Fraction != 3.0/600 {
		t.Fatal(summary, err)
	}
}

func TestRegionalZeroBurstThreshold(t *testing.T) {
	t.Parallel()
	f := madeClip("c", 1).Frames[0]
	f.Match = number(0.2)
	f.BandRowJit = 10
	f.ChromaBurst = number(0)
	b := &Baseline{Sat: Spread{20, 1}}
	if got := signatures(f, b, DefaultParams()); got.any() {
		t.Fatal("zero burst does not flag", got)
	}
	f.ChromaBurst = number(math.Nextafter(0, math.Inf(1)))
	if got := signatures(f, b, DefaultParams()); !got.regional || !got.tearing {
		t.Fatal("positive burst exceeds zero reference", got)
	}
}

func TestRegionalMatchGate(t *testing.T) {
	t.Parallel()
	f := madeClip("c", 1).Frames[0]
	f.BandRowJit = 20
	f.ChromaBurst = number(20)
	b := &Baseline{Sat: Spread{20, 1}}
	for _, match := range []*float64{nil, number(0.3), number(0.8)} {
		f.Match = match
		if got := signatures(f, b, DefaultParams()); got.any() {
			t.Fatal("regional match gate", got)
		}
	}
	f.Match = number(0.2)
	if got := signatures(f, b, DefaultParams()); !got.tearing || !got.regional {
		t.Fatal("relaxed regional match", got)
	}
}

func TestRegionalChromaGainInvariance(t *testing.T) {
	t.Parallel()
	c := madeClip("c", 180)
	for i := range c.Frames {
		noise := float64(i%11-5) / 10
		f := &c.Frames[i]
		f.Match = number(0.2)
		f.ChromaHF = 1 + noise/5
		f.BandChromaHF = 2 + noise/4
		f.ChromaBurst = number(1 + noise/3)
	}
	for i := 70; i < 75; i++ {
		c.Frames[i].BandChromaHF = 20
		c.Frames[i].ChromaBurst = number(20)
	}
	before := analyzeOne(t, c)
	if before.Baseline.ChromaBurst.MAD == 0 || before.Seconds[1].Regional != 5.0/60 {
		t.Fatal(before)
	}
	for i := range c.Frames {
		f := &c.Frames[i]
		f.Sat /= 2
		f.ChromaHF /= 2
		f.BandChromaHF /= 2
		f.ChromaBurst = number(*f.ChromaBurst / 2)
	}
	after := analyzeOne(t, c)
	if !reflect.DeepEqual(before.Seconds, after.Seconds) {
		t.Fatal("regional colour gain changed shares")
	}
}

func TestClipWithoutBursts(t *testing.T) {
	t.Parallel()
	for _, measured := range []bool{false, true} {
		c := madeClip("no-bursts", 180)
		for i := range c.Frames {
			f := &c.Frames[i]
			f.Match = number(0.2)
			f.BandChromaHF = float64(i % 17)
			f.BandRowJit = float64(i % 13)
			if measured {
				f.ChromaBurst = number(0)
			}
		}
		out := analyzeOne(t, c)
		if out.Baseline.ChromaBurst != (Spread{}) {
			t.Fatal(out.Baseline)
		}
		for _, s := range out.Seconds {
			wantCoverage := 0
			if measured {
				wantCoverage = s.PictureFrames
			}
			if s.State != "clean" || s.Regional != 0 || s.RegionalMeasuredFrames != wantCoverage {
				t.Fatal(s)
			}
		}
	}
}

func TestRegionalStateBarParam(t *testing.T) {
	t.Parallel()
	p := DefaultParams()
	if p.RegionalMinFrames != 1 || p.BreakupMinFrames != 3 {
		t.Fatal(p)
	}
	p.RegionalMinFrames = 2
	seconds := []Second{
		{Frames: 60, PictureFrames: 60, Breakup: 1, Regional: 1},
		{Frames: 60, PictureFrames: 60, Breakup: 2, Regional: 2},
		{Frames: 60, PictureFrames: 60, Breakup: 2},
		{Frames: 60, PictureFrames: 60, Breakup: 3},
		{Frames: 60, PictureFrames: 12, Breakup: 2, Regional: 2, NoPicture: 48},
	}
	finishSeconds(seconds, p)
	for i, want := range []string{"clean", "breakup", "clean", "breakup", "no-picture"} {
		if seconds[i].State != want {
			t.Fatalf("bin %d got %s want %s", i, seconds[i].State, want)
		}
	}
}

// A one-frame displacement is damage even when the intact picture has a high
// camera match. Equality, absent measures and sustained scenery cannot flag.
func TestRowShiftPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value *float64
		count int
		want  string
	}{
		{"high match single tear", number(2), 1, "breakup"},
		{"floor equality", number(1), 1, "clean"},
		{"missing", nil, 1, "clean"},
		{"sustained geometry", number(2), 180, "clean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := madeClip("shift", 180)
			for i := range c.Frames {
				c.Frames[i].RowShift = number(0)
				c.Frames[i].Match = number(.9)
			}
			for i := 60; i < min(180, 60+tc.count); i++ {
				c.Frames[i].RowShift = tc.value
			}
			s := analyzeOne(t, c).Seconds[1]
			if s.State != tc.want {
				t.Fatal(s)
			}
			if tc.want == "breakup" && (s.Tearing != 1.0/60 || s.RowShift != 1.0/60 || s.RowShiftMeasuredFrames != 60) {
				t.Fatal(s)
			}
		})
	}
}

func TestRowShiftReferenceEqualityAndCoverage(t *testing.T) {
	t.Parallel()
	p := DefaultParams()
	f := madeClip("c", 1).Frames[0]
	f.Match = nil
	b := &Baseline{RowShift: Spread{Median: 2, MAD: 1}}
	f.RowShift = number(8)
	if signatures(f, b, p).rowShift {
		t.Fatal("six MAD equality flagged")
	}
	f.RowShift = number(math.Nextafter(8, 9))
	if !signatures(f, b, p).rowShift {
		t.Fatal("displacement still requires camera match")
	}
	c := madeClip("c", 60)
	for i := range c.Frames {
		c.Frames[i].RowShift = number(0)
	}
	c.Frames[0].RowShift = nil
	s := analyzeOne(t, c).Seconds[0]
	if s.RowShiftMeasuredFrames != 59 || s.RowShift != 0 {
		t.Fatal(s)
	}
}
