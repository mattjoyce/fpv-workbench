//go:build darwin || linux

package extract

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
)

const (
	paritySession = "2026-12-12-peace-park"
	parityOracle  = "anam/out/2026-12-12/analysis.jsonl"
)

type oracleFact struct {
	Type    string `json:"type"`
	Payload struct {
		File struct {
			SHA256 string `json:"sha256"`
		} `json:"file"`
		Frames      int      `json:"frames"`
		Rows        int      `json:"rows"`
		DurationS   float64  `json:"duration_s"`
		FlightModes []string `json:"flight_modes"`
	} `json:"payload"`
}

// TestParityWithTheMeasuredAnalysis runs extract on the 12-12 session and checks
// every log against the facts the Python measuring script produced. It needs the
// data root and a decoder in the machine config, and skips without them.
func TestParityWithTheMeasuredAnalysis(t *testing.T) {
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
	oracle, err := os.Open(filepath.Join(cfg.DataRoot, filepath.FromSlash(parityOracle))) //nolint:gosec,nolintlint // The configured data root.
	if err != nil {
		t.Skipf("no oracle: %v", err)
	}
	defer func() { _ = oracle.Close() }()
	cfg.CacheDir = t.TempDir()

	report := Run(context.Background(), cfg, paritySession, Options{Version: "test", WithoutVideo: true})
	if report.ExitCode() != 0 {
		t.Fatalf("exit %d: %s", report.ExitCode(), mustJSON(t, report))
	}
	bySHA := map[string]Result{}
	for _, r := range report.Results {
		bySHA[r.SHA256] = r
	}
	var blackbox, radio int
	sc := bufio.NewScanner(oracle)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
	for sc.Scan() {
		var f oracleFact
		if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		if f.Type != "activity.flight.betaflight" && f.Type != "activity.flight.edgetx" {
			continue
		}
		res, ok := bySHA[f.Payload.File.SHA256]
		if !ok || res.Status != StatusOK || len(res.Logs) == 0 {
			t.Errorf("%s %s: no ok result (%+v)", f.Type, f.Payload.File.SHA256[:12], res)
			continue
		}
		l := res.Logs[0]
		got, want := l.Frames, f.Payload.Frames
		if f.Type == "activity.flight.edgetx" {
			got, want = l.Rows, f.Payload.Rows
			radio++
		} else {
			blackbox++
			if len(res.Logs) != 1 {
				t.Errorf("%s: %d logs, want 1", res.File, len(res.Logs))
			}
		}
		if got != want {
			t.Errorf("%s: %d frames or rows, oracle %d", res.File, got, want)
		}
		if math.Abs(math.Round(l.DurationS*10)/10-f.Payload.DurationS) > 1e-9 {
			t.Errorf("%s: %.3f s, oracle %.1f s", res.File, l.DurationS, f.Payload.DurationS)
		}
		a, b := slices.Clone(l.FlightModes), slices.Clone(f.Payload.FlightModes)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("%s: modes %v, oracle %v", res.File, l.FlightModes, f.Payload.FlightModes)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if blackbox != 20 || radio != 22 {
		t.Fatalf("compared %d blackbox and %d radio logs, want 20 and 22", blackbox, radio)
	}
}
