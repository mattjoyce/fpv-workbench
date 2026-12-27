package clean

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// DefaultConfig returns the prototype's settled cleaning policy.
func DefaultConfig() Config {
	return Config{Mode: "full", TiltDeg: 25, FocalPx: 170,
		Workers: runtime.NumCPU(), Encoder: "x264", Timeout: 30 * time.Minute,
		Grid: 64, LumaLo: 2.5, LumaHi: 10, Grade: "none", OSDRestore: true}
}

// Run cleans one clip into an atomic MP4 and returns its processing report.
// Output and cache must be outside the configured data root. Blackbox spans
// are optional decoded CSV paths followed by a colon and clip offset in seconds.
// All tools, including OSD sampling, run under the machine's heavy slot.
func Run(ctx context.Context, machine config.Config, input, output string, spans []string, cfg Config) (report Report, err error) {
	if input == "" || output == "" {
		return Report{}, errors.New("clean requires -in and -out")
	}
	if err := cfg.Validate(); err != nil {
		return Report{}, err
	}
	if output, err = safeOutput(machine.DataRoot, input, output); err != nil {
		return Report{}, err
	}
	if _, err := outsideData(machine.DataRoot, machine.CacheDir); err != nil {
		return Report{}, fmt.Errorf("clean cache: %w", err)
	}
	input, err = filepath.Abs(input)
	if err != nil {
		return Report{}, err
	}
	gt, err := parseGyroSpecs(spans)
	if err != nil {
		return Report{}, err
	}
	store, err := jobs.Open(machine.CacheDir)
	if err != nil {
		return Report{}, err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	err = store.WithHeavySlot(ctx, func(ctx context.Context) error {
		var runErr error
		report, runErr = runPipeline(ctx, video.Tools{FFmpeg: machine.FFmpeg, FFprobe: machine.FFprobe}, input, output, gt, cfg)
		return runErr
	})
	return report, err
}

// File cleans one clip into output using already-parsed gyro spans.
// The caller owns the heavy slot and output-path confinement (used by cached clip jobs).
func File(ctx context.Context, tools video.Tools, input, output string, gyro []GyroSpan, cfg Config) (Report, error) {
	if input == "" || output == "" {
		return Report{}, errors.New("clean requires input and output paths")
	}
	if err := cfg.Validate(); err != nil {
		return Report{}, err
	}
	gt := gyroTimeline{Spans: make([]gyroSpan, len(gyro))}
	for i, sp := range gyro {
		gt.Spans[i] = sp.inner
	}
	return runPipeline(ctx, tools, input, output, gt, cfg)
}
