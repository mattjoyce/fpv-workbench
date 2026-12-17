package quality

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"testing"

	picturestats "github.com/mattjoyce/fpv-workbench/internal/picture"
)

func TestSummaryFrameRunsAndPictureDenominators(t *testing.T) {
	t.Parallel()
	c := madeClip("clip", 1901)
	for _, span := range [][2]int{{10, 20}, {38, 42}, {61, 65}, {1800, 1804}} {
		for i := span[0]; i < span[1]; i++ {
			c.Frames[i].Sat = 1
		}
	}
	for i := 1860; i < len(c.Frames); i++ {
		c.Frames[i].LumaSD = 0
	}
	q := analyzeOne(t, c)
	s, err := Summarize(c, q.Baseline, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	// The 18-frame gap is exactly 0.3 s and merges. The 19-frame gap
	// does not. Every run ends at the end of its final flagged frame.
	if s.Events != 3 || s.Fraction != 22.0/1860 || s.NoPictureSeconds != 41.0/60 ||
		s.TotalSeconds != 40.0/60 || s.LongestSeconds != 32.0/60 || s.MedianSeconds != 4.0/60 ||
		s.Frames != 1860 || s.DurationSeconds != 1901.0/60 {
		t.Fatalf("summary %+v", s)
	}
	want := []SummaryBin{{0, 30, 18.0 / 1800}, {30, 1901.0 / 60, 4.0 / 60}}
	if !reflect.DeepEqual(s.Bins, want) {
		t.Fatalf("bins %+v want %+v", s.Bins, want)
	}
}

func TestSummaryNTSCClockAndEndOfClip(t *testing.T) {
	t.Parallel()
	c := madeClip("clip", 1800)
	c.FPSNum, c.FPSDen = 30000, 1001
	for _, i := range []int{10, 19, 29, 1799} {
		c.Frames[i].Sat = 1
	}
	q := analyzeOne(t, c)
	s, err := Summarize(c, q.Baseline, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	// Eight clean frames take 0.2669 s, nine take 0.3003 s.
	if s.Events != 3 || s.LongestSeconds != 10010.0/30000 || s.DurationSeconds != 60.06 ||
		len(s.Bins) != 3 || s.Bins[2].To != 60.06 || s.Bins[2].Fraction != 1 {
		t.Fatalf("NTSC summary %+v", s)
	}
}

func TestSummaryCleanAbsentPictureAndNoFrames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		n      int
		absent bool
	}{
		{"clean", 60, false}, {"no picture", 60, true}, {"empty", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := madeClip("clip", tc.n)
			if tc.absent {
				for i := range c.Frames {
					c.Frames[i].LumaSD = 0
				}
			}
			q := analyzeOne(t, c)
			s, err := Summarize(c, q.Baseline, DefaultParams())
			if err != nil {
				t.Fatal(err)
			}
			if s.Events != 0 || s.Fraction != 0 || s.TotalSeconds != 0 || s.MedianSeconds != 0 || s.LongestSeconds != 0 || math.IsNaN(s.Fraction) {
				t.Fatalf("summary %+v", s)
			}
			if tc.absent && s.NoPictureSeconds != 1 {
				t.Fatalf("absent %+v", s)
			}
		})
	}
}

func TestSummaryRejectsBadInput(t *testing.T) {
	t.Parallel()
	c, p := madeClip("clip", 1), DefaultParams()
	c.FPSNum = 0
	if _, err := Summarize(c, nil, p); err == nil {
		t.Fatal("bad clock accepted")
	}
	c.FPSNum, p.BreakupMinFrames = 60, 0
	if _, err := Summarize(c, nil, p); err == nil {
		t.Fatal("bad Params accepted")
	}
}

func TestSummaryOmitsBinsWithoutPicture(t *testing.T) {
	t.Parallel()
	c := madeClip("clip", 5400)
	for i := 1800; i < 3600; i++ {
		c.Frames[i].LumaSD = 0
	}
	q := analyzeOne(t, c)
	s, err := Summarize(c, q.Baseline, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	want := []SummaryBin{{0, 30, 0}, {60, 90, 0}}
	if !reflect.DeepEqual(s.Bins, want) {
		t.Fatalf("%+v want %+v", s.Bins, want)
	}
}

func TestSummaryAgreesWithAnalyzeFrameCounts(t *testing.T) {
	t.Parallel()
	for _, rate := range [][2]int{{60, 1}, {30000, 1001}} {
		c := madeClip("clip", 1901)
		c.FPSNum, c.FPSDen = rate[0], rate[1]
		for i := range c.Frames {
			if i%7 == 0 {
				c.Frames[i].Sat = 1
			}
			if i%11 == 0 {
				c.Frames[i].LumaSD = 0
			}
		}
		q := analyzeOne(t, c)
		s, err := Summarize(c, q.Baseline, DefaultParams())
		if err != nil {
			t.Fatal(err)
		}
		picture, affected, absent := 0, 0, 0
		for _, sec := range q.Seconds {
			picture += sec.PictureFrames
			affected += int(math.Round(sec.Breakup * float64(sec.PictureFrames)))
			absent += int(math.Round(sec.NoPicture * float64(sec.Frames)))
		}
		if s.Frames != picture || s.Fraction != float64(affected)/float64(picture) || s.NoPictureSeconds != float64(absent*rate[1])/float64(rate[0]) {
			t.Fatalf("rate %v summary %+v counts %d %d %d", rate, s, picture, affected, absent)
		}
	}
}

func TestSummaryMethodPinsDefaultsAndAlgorithm(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != summaryParamsSHA256 {
		t.Fatalf("DefaultParams hash %s differs from %s, bump SummaryMethod", got, summaryParamsSHA256)
	}
	if picturestats.Version != "3" || SummaryMethod != "workbench-breakup-2" || summaryAlgorithm != "picture-signatures-2/30s-picture-bins/merge-0.3s" ||
		summaryAlgorithm != fmt.Sprintf("picture-signatures-2/%ds-picture-bins/merge-%gs", SummaryBinSeconds, SummaryMergeGapSeconds) {
		t.Fatal("algorithm identity changed, bump SummaryMethod and its pinned contract")
	}
}
