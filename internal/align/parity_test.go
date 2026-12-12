//go:build darwin || linux

package align

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

const (
	paritySession = "2026-12-12-peace-park"
	// parityOracle is the 12-12 placements, trimmed to file and time, with where
	// they came from.
	parityOracle = "testdata/placements-2026-12-12.json"
)

// TestParityWithThe1212Placements aligns the 12-12 session and checks every
// blackbox log against the placements made by hand with the legacy matcher. It
// extracts into a cache of its own first, and needs the data root and a decoder
// in the machine config, and skips without them.
func TestParityWithThe1212Placements(t *testing.T) {
	cfgPath := os.Getenv("FPV_WORKBENCH_CONFIG")
	if cfgPath == "" {
		cfgPath = "../../config.yaml"
	}
	cfg, err := config.Load(cfgPath, nil)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no machine config")
	}
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	go func() { _, err := os.Stat(filepath.Join(cfg.DataRoot, "flights", paritySession)); ready <- err }()
	select {
	case err := <-ready:
		if err != nil {
			t.Skipf("session unavailable: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Skip("data root not answering")
	}
	if _, _, err := blackbox.Version(t.Context(), cfg.BlackboxDecode); err != nil {
		t.Skipf("no decoder: %v", err)
	}
	raw, err := os.ReadFile(parityOracle)
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Placements []struct {
			File string `json:"file"`
			At   string `json:"at"`
		} `json:"placements"`
	}
	if err := json.Unmarshal(raw, &oracle); err != nil {
		t.Fatal(err)
	}
	cfg.CacheDir = t.TempDir()
	if r := extract.Run(context.Background(), cfg, paritySession, extract.Options{Version: "test"}); r.ExitCode() != 0 {
		t.Fatalf("extract: exit %d: %s", r.ExitCode(), r.Error)
	}
	report := Run(context.Background(), cfg, paritySession, Options{Version: "test"})
	if report.ExitCode() != 0 {
		t.Fatalf("exit %d: %s", report.ExitCode(), report.Error)
	}

	ours := map[string]Placement{}
	dups := 0
	for _, r := range report.Results {
		for _, p := range r.Placements {
			ours[path.Base(r.File)] = p
		}
		dups += len(r.Duplicates)
	}
	if len(ours) != 20 || len(oracle.Placements) != 20 || dups != 20 {
		t.Fatalf("%d placements, %d in the oracle, %d duplicates", len(ours), len(oracle.Placements), dups)
	}
	var table strings.Builder
	fmt.Fprintf(&table, "\n| log | ours | oracle | delta ms | at the oracle's 10 ms | method | confidence |\n|---|---|---|---|---|---|---|\n")
	for _, o := range oracle.Placements {
		name := o.File
		p, ok := ours[name]
		if !ok {
			t.Errorf("%s: not placed", name)
			continue
		}
		want := oracleMs(t, o.At)
		delta := p.StartMs - want
		// The oracle was printed cut to 10 ms, so ours is cut the same way to
		// compare like with like.
		cut := p.StartMs - p.StartMs%10 - want
		if math.Abs(float64(cut)) > 10 {
			t.Errorf("%s: %s, oracle %s, %d ms apart (%d at 10 ms)", name, p.Start, o.At, delta, cut)
		}
		fmt.Fprintf(&table, "| %s | %s | %s | %+d | %+d | %s | %s |\n", name, p.Start[11:], o.At[11:22], delta, cut, p.Method, p.Confidence)
	}
	t.Log(table.String())
	counts := []int{}
	for _, p := range report.Packs.List {
		counts = append(counts, len(p.Arms))
	}
	if report.Packs.Status != "unnamed" || fmt.Sprint(counts) != "[3 8 5 1 3]" {
		t.Errorf("packs %s %v", report.Packs.Status, counts)
	}
	for _, r := range report.Radio {
		if r.Status == "no blackbox log" {
			t.Errorf("%+v", r)
		}
	}
}

// oracleMs reads an oracle time such as 2026-12-12T05:37:33.43+11:00 as the
// radio's clock reading, which is how the radio traces count.
func oracleMs(t *testing.T, at string) int64 {
	t.Helper()
	wall, _, ok := strings.Cut(at, "+")
	if !ok {
		t.Fatalf("oracle time %q", at)
	}
	v, err := time.Parse("2006-01-02T15:04:05.999", wall)
	if err != nil {
		t.Fatal(err)
	}
	return v.UnixMilli()
}
