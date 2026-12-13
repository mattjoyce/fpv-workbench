//go:build darwin || linux

package align

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

const clipOracle = "testdata/clips-2026-12-12.json"

// landingMs is the bound of card 3.2: a clip lands within 0.2 s of its by-eye
// start. spreadMs is how far apart the logs of one clip may put its start.
const (
	landingMs = 200
	spreadMs  = 20
)

// armMs is the arm of a blackbox log on the radio clock. The log's first frame is
// on the radio clock by its placement, and Betaflight writes the first frame about
// 160 ms after the arm, which the log's Sync beep event marks, so the arm is that
// much earlier. The OSD flight timer counts from the arm and not from the first
// frame.
func armMs(t *testing.T, tr *extract.Traces, folder session.Folder, file string, firstFrameMs int64) int64 {
	t.Helper()
	for _, ev := range folder.Evidence() {
		if path.Base(ev.Path) != file {
			continue
		}
		f, err := tr.Read(t.Context(), ev)
		if err != nil {
			t.Fatal(err)
		}
		l := f.Logs[0]
		beep, err := strconv.ParseInt(l.Info[blackbox.SyncBeepKey], 10, 64)
		if err != nil {
			t.Fatalf("%s has no sync beep: %v", file, err)
		}
		tc, _ := l.Column("time_us")
		gap := (tc.Data[0] - beep) / 1000
		if gap < 100 || gap > 250 {
			t.Fatalf("%s: the first frame is %d ms after the sync beep", file, gap)
		}
		return firstFrameMs - gap
	}
	t.Fatalf("no %s", file)
	return 0
}

// TestClipParityWithThe1212ByEyeStarts aligns the 12-12 clips to the blackbox
// logs and compares each clip's start on the radio clock with the by-eye start
// the oracle has. It needs the data root, a decoder and ffmpeg in the machine
// config, and the clips extracted on this machine (`workbench extract
// 2026-12-12-peace-park`, about nine minutes over the share and not repeated),
// and skips without them. It reads the machine's own cache and writes nothing.
func TestClipParityWithThe1212ByEyeStarts(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t, paritySession)
	raw, err := os.ReadFile(clipOracle)
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Clips []struct {
			File   string  `json:"file"`
			At     string  `json:"at"`
			ArmLog string  `json:"arm_log"`
			TickS  float64 `json:"tick_s"`
		} `json:"clips"`
	}
	if err := json.Unmarshal(raw, &oracle); err != nil {
		t.Fatal(err)
	}
	report := Run(context.Background(), cfg, paritySession, Options{Version: "test"})
	for _, r := range report.Results {
		if r.Job == VideoJob && r.Status == StatusSkipped {
			t.Skipf("%s is not extracted on this machine: %s", r.File, r.Reason)
		}
	}
	if report.ExitCode() != 0 {
		t.Fatalf("exit %d: %s", report.ExitCode(), report.Error)
	}
	clips := map[string]Result{}
	starts := map[boxKey]int64{} // the radio clock's start of each log, from its own placement
	for _, r := range report.Results {
		if r.Job == VideoJob {
			clips[path.Base(r.File)] = r
		}
		for _, p := range r.Placements {
			starts[boxKey{p.File, p.Log}] = p.StartMs
		}
	}
	if len(clips) != 6 || len(oracle.Clips) != 6 || report.Summary.ClipsPlaced != 5 || report.Summary.ClipsUnplaced != 1 {
		t.Fatalf("%d clips, %d in the oracle, %+v", len(clips), len(oracle.Clips), report.Summary)
	}

	var table strings.Builder
	fmt.Fprintf(&table, "\n| clip | ours | by eye (from the arm) | delta ms | within 0.2 s | logs | spread ms | clock | uncertainty ms (chain) |\n|---|---|---|---|---|---|---|---|---|\n")
	folder, _, err := extract.ReadFolder(cfg.DataRoot, paritySession, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := extract.OpenTraces(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	var deltas []int64
	eyeStart := map[string]int64{}
	for _, o := range oracle.Clips {
		r := clips[o.File]
		if o.At == "" {
			// No placement by eye: the goggles recorded with no pack connected.
			if r.Status != StatusOK || r.Clip == nil || r.Clip.Outcome != "unplaced" || r.Clip.Reason != ReasonNoPack || len(r.ClipPlacements) != 0 {
				t.Errorf("%s: %+v", o.File, r)
			}
			fmt.Fprintf(&table, "| %s | no pack connected | none | | | | | | |\n", o.File)
			continue
		}
		// The by-eye start, from the arm of the log the clip was armed with, one
		// second before the timer's first tick: the radio clock at the clip's start.
		want := armMs(t, tr, folder, o.ArmLog, starts[boxKey{"flights/" + paritySession + "/evidence/blackbox/" + o.ArmLog, 1}]) + 1000 - int64(math.Round(o.TickS*1000))
		eyeStart[o.File] = want
		if r.Status != StatusOK || r.Clip == nil || r.Clip.Outcome != "placed" || len(r.ClipPlacements) == 0 {
			t.Errorf("%s: not placed: %+v", o.File, r.Clip)
			continue
		}
		delta := r.Clip.StartMs - want
		deltas = append(deltas, delta)
		within := "no"
		if math.Abs(float64(delta)) <= landingMs {
			within = "yes"
		}
		spread := int64(0)
		if r.Clip.SpreadMs != nil {
			spread = *r.Clip.SpreadMs
		}
		best := slices.MinFunc(r.ClipPlacements, func(a, b ClipPlacement) int { return cmp.Compare(chainBound(a), chainBound(b)) })
		fmt.Fprintf(&table, "| %s | %s | %s | %+d | %s | %d | %d | %.6f by %s | %d (%d) |\n", o.File, r.Clip.Start[11:], clock(want, "")[11:23], delta, within, len(r.ClipPlacements), spread, r.Clip.Rate, r.Clip.RateBasis, best.UncertaintyMs, *best.ChainUncertaintyMs)
		if spread > spreadMs {
			t.Errorf("%s: its logs put its start %d ms apart, over %d", o.File, spread, spreadMs)
		}
		// Each log's own uncertainty holds the clip's start it gave to the rest.
		for _, p := range r.ClipPlacements {
			if d := abs(p.StartMs - r.Clip.StartMs); d > chainBound(p) {
				t.Errorf("%s from %s: %d ms from the clip's start, outside its chain uncertainty of %d", o.File, path.Base(p.ReferenceFile), d, chainBound(p))
			}
		}
	}
	t.Log(table.String())
	if len(deltas) != 5 {
		return
	}
	t.Logf("deltas %v ms", deltas)
	for i, d := range deltas {
		if abs(d) > landingMs {
			t.Errorf("clip %d landed %+d ms from its by-eye start, over the card's %d", i+1, d, landingMs)
		}
	}

	t.Run("negative control", func(t *testing.T) {
		// Every fit the run made, of each clip against each log it was tried on. A
		// pair is right when it puts the clip's start within a second of the by-eye
		// start, and wrong otherwise.
		var wrongBest, wrongMargin, trueLeast, trueMarginLeast = math.Inf(-1), math.Inf(-1), math.Inf(1), math.Inf(1)
		var wrongN, trueN int
		var wrongName string
		for name, r := range clips {
			want, ok := eyeStart[name]
			if !ok {
				continue
			}
			for _, f := range r.Clip.Fits {
				if !f.Tried {
					continue
				}
				start := starts[boxKey{f.File, f.Log}] + f.OffsetMs
				if abs(start-want) <= 1000 {
					trueN++
					trueLeast, trueMarginLeast = math.Min(trueLeast, f.Correlation), math.Min(trueMarginLeast, f.margin())
					continue
				}
				wrongN++
				if f.Placed {
					t.Errorf("a wrong pair placed %s: %s log %d, %+v", name, path.Base(f.File), f.Log, f)
				}
				if f.Correlation > wrongBest {
					wrongBest, wrongName = f.Correlation, fmt.Sprintf("%s with %s", name, path.Base(f.File))
				}
				wrongMargin = math.Max(wrongMargin, f.margin())
				// The margin bar is guarded too: no wrong pair may be within 0.05 of both bars.
				if f.Correlation > minFitCorr-0.05 && f.margin() > minFitMargin-0.05 {
					t.Errorf("a wrong pair is within 0.05 of both bars: %s with %s, %.3f over %.3f", name, path.Base(f.File), f.Correlation, f.margin())
				}
			}
		}
		t.Logf("%d wrong pairs and %d right ones, the logs under %.0f s not tried", wrongN, trueN, minLogS)
		t.Logf("best wrong correlation %.3f (%s), %.3f under the %.2f bar; largest wrong margin %.3f against the %.2f bar", wrongBest, wrongName, minFitCorr-wrongBest, minFitCorr, wrongMargin, minFitMargin)
		t.Logf("weakest right correlation %.3f and weakest right margin %.3f", trueLeast, trueMarginLeast)
		if wrongN < 20 || trueN < 10 {
			t.Fatalf("too few pairs to say anything: %d wrong, %d right", wrongN, trueN)
		}
		// The bar must stay clear of the wrong fits by a margin, and not touch them.
		if wrongBest > minFitCorr-0.05 {
			t.Errorf("a wrong pair correlates at %.3f (%s), within 0.05 of the %.2f bar", wrongBest, wrongName, minFitCorr)
		}
	})
}
