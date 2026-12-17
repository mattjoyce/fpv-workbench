package quality

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"testing"

	picturestats "github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

type oracleCorrection struct {
	Label         string
	ExpectedState string `json:"expected_state"`
}

type oracleReview struct {
	Status string
}

type oracleLabel struct {
	FlaggedFrameReview *oracleReview `json:"flagged_frame_review"`
	Correction         *oracleCorrection
	File               string
	Second             int
	Label              string
	Severity           int
	FramesBad          int    `json:"frames_bad"`
	ExpectedState      string `json:"expected_state"`
}

type oracleBaseline struct {
	PictureVersion string `json:"picture_version"`
	Params         Params
	Clips          map[string]struct{ Baseline *Baseline }
}

func readOracleJSON(t *testing.T, path string, out any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
}

func oracleLogs(t *testing.T) []traces.Log {
	t.Helper()
	f, err := os.Open("testdata/labelled-frames-2026-12-12.traces.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	data, err := traces.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	return data.Logs
}

// The compact replay uses full-clip baseline summaries. Re-estimating a
// baseline from selected extreme seconds would leak the oracle's sampling.
func replayOracleLog(t *testing.T, l traces.Log, b *Baseline) Second {
	t.Helper()
	c, err := PictureClip(l.Info["file"], l, nil)
	if err != nil {
		t.Fatal(err)
	}
	match, ok := l.Column("incoming_match")
	if !ok {
		t.Fatal("fixture missing incoming match")
	}
	for i, v := range match.Data {
		if v != traces.Missing {
			c.Frames[i].Match = number(float64(v) / math.Pow10(match.Decimals))
		}
	}
	out := binBreakup(c, b, DefaultParams())
	target, err := strconv.Atoi(l.Info["target_bin"])
	if err != nil || target < 0 || target >= len(out) {
		t.Fatalf("fixture target %q outside %d bins", l.Info["target_bin"], len(out))
	}
	return out[target]
}

func TestLabelledSecondsOracle(t *testing.T) {
	t.Parallel()
	var oracle struct {
		Labels []oracleLabel
		Eye    struct {
			Labels []struct {
				Correction         *oracleCorrection
				FlaggedFrameReview *oracleReview `json:"flagged_frame_review"`
				File               string
				From, To           int
				Label              string
				ExpectedState      string `json:"expected_state"`
			}
		} `json:"eye_checked_by_claude"`
	}
	readOracleJSON(t, "testdata/labels-2026-12-12.json", &oracle)
	var references oracleBaseline
	readOracleJSON(t, "testdata/labelled-baselines-2026-12-12.json", &references)
	if references.PictureVersion != picturestats.Version {
		t.Fatal("picture version changed, regenerate the full-cache oracle")
	}
	if !reflect.DeepEqual(references.Params, DefaultParams()) {
		t.Fatal("changed params require a full-cache baseline replay and a new held-out evaluation")
	}
	for _, r := range oracle.Eye.Labels {
		for n := r.From; n <= r.To; n++ {
			oracle.Labels = append(oracle.Labels, oracleLabel{File: r.File, Second: n, Label: r.Label, ExpectedState: r.ExpectedState, Correction: r.Correction, FlaggedFrameReview: r.FlaggedFrameReview})
		}
	}
	labels := map[string]oracleLabel{}
	for _, l := range oracle.Labels {
		if l.Correction != nil {
			l.Label = l.Correction.Label
			l.ExpectedState = l.Correction.ExpectedState
		}
		labels[fmt.Sprintf("%s/%d", l.File, l.Second)] = l
	}
	// These are asserted failures, not skips. A resolved miss must be removed
	// explicitly. The existing whole-frame measures dilute narrow RF bands.
	misses := map[string]string{
		"VID00002.mov/77":  "clean scene has excess HF and low match, twelve snow flags; whole-frame texture ambiguity",
		"VID00004.mov/178": "no regional corroboration; narrow chroma bands, rowjit within 2.5 MAD and no excess-HF outlier",
		"VID00006.mov/140": "no regional corroboration; whole-frame match stayed at or above match_max while damaged",
		"VID00006.mov/287": "transition has two flagged picture frames out of thirteen, below the three-frame bar",
		"VID00002.mov/244": "no regional corroboration; eye-checked rainbow frame escapes whole-frame low-match gate",
	}
	seen := map[string]bool{}
	for _, l := range oracleLogs(t) {
		key := l.Info["file"] + "/" + l.Info["second"]
		label, ok := labels[key]
		if !ok || seen[key] {
			t.Fatalf("unknown or duplicate fixture %s", key)
		}
		seen[key] = true
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			reference, ok := references.Clips[label.File]
			if !ok || reference.Baseline == nil {
				t.Fatal("fixture baseline absent")
			}
			s := replayOracleLog(t, l, reference.Baseline)
			if label.Label == "borderline" || label.FlaggedFrameReview != nil && label.FlaggedFrameReview.Status == "disputed" {
				t.Logf("borderline or disputed eye check, no asserted state, breakup %.4f, state %s", s.Breakup, s.State)
				return
			}
			pass := s.State == "breakup"
			if label.Label == "clean" {
				pass = s.State == "clean"
			}
			if label.Severity == 3 && label.FramesBad == 4 {
				pass = s.State == "no-picture"
			}
			if label.ExpectedState != "" {
				pass = s.State == label.ExpectedState
			}
			t.Logf("label %s, breakup %.4f, state %s", label.Label, s.Breakup, s.State)
			reason, known := misses[key]
			if known {
				if pass {
					t.Fatalf("known miss resolved; remove exception (%s)", reason)
				}
				t.Logf("known miss, breakup %.4f, no-picture %.4f, state %s; %s", s.Breakup, s.NoPicture, s.State, reason)
			} else if !pass {
				t.Fatalf("unexpected oracle miss, %+v", s)
			}
			if label.File == "VID00002.mov" && label.Second == 101 {
				if s.ColourLoss != 4.0/60 || s.ColourNoise != 3.0/60 {
					t.Fatalf("separate measured colour shares changed, %+v", s)
				}
			}
		})
	}
	if len(seen) != len(labels) {
		t.Fatalf("fixture covers %d of %d labels", len(seen), len(labels))
	}
	for key := range misses {
		if !seen[key] {
			t.Fatalf("unexercised known miss %s", key)
		}
	}
}

func TestReceiverStaticExclusion(t *testing.T) {
	t.Parallel()
	c := madeClip("static", 120)
	for i := 60; i < 120; i++ {
		c.Frames[i].HF = 68
		c.Frames[i].HFExc = 40
		c.Frames[i].RowJit = 5
		c.Frames[i].Sat = 0
		c.Frames[i].DiffPrev = number(80)
	}
	out := analyzeOne(t, c)
	if out.Baseline.Sat.Median != 20 || out.Baseline.HFExc.Median != 3 {
		t.Fatal(out.Baseline)
	}
	s := out.Seconds[1]
	if s.State != "no-picture" || s.NoPicture != 1 || s.Breakup != 0 || s.ColourLoss != 0 || s.Tearing != 0 || s.Snow != nil {
		t.Fatal(s)
	}
	lanes := BreakupLanes(out)
	if lanes[len(lanes)-1].Key != "no_picture" || *lanes[len(lanes)-1].V[1] != 1 {
		t.Fatal(lanes)
	}
	// A still monochrome picture and saturated foliage are not receiver static.
	for _, change := range []func(*Frame){func(f *Frame) { f.DiffPrev = number(2) }, func(f *Frame) { f.Sat = 20 }} {
		f := c.Frames[60]
		change(&f)
		if noPicture(f, DefaultParams()) {
			t.Fatal("picture classified as static")
		}
	}
}

func TestNoPictureAndBreakupBars(t *testing.T) {
	t.Parallel()
	for _, n := range []int{47, 48, 60} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			c := madeClip("c", 60)
			for i := 0; i < n; i++ {
				c.Frames[i].LumaMean = 0
			}
			s := analyzeOne(t, c).Seconds[0]
			if (s.State == "no-picture") != (n >= 48) || s.Breakup != 0 || s.Black != float64(n)/60 {
				t.Fatal(s)
			}
		})
	}
}

func TestBreakupShareBoundary(t *testing.T) {
	t.Parallel()
	for _, n := range []int{2, 3, 4} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			c := madeClip("c", 60)
			for i := 0; i < n; i++ {
				c.Frames[i].Sat = 1
			}
			s := analyzeOne(t, c).Seconds[0]
			if (s.State == "breakup") != (n >= 3) || s.Breakup != float64(n)/60 {
				t.Fatal(s)
			}
		})
	}
}
