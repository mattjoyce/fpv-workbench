package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/grade"
)

func cleanCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	input := fs.String("in", "", "input clip")
	output := fs.String("out", "", "output MP4 outside the configured data root")
	cfg := clean.DefaultConfig()
	var spans gyroFlags
	fs.Var(&spans, "bbl", "repeatable decoded CSV path:clipOffsetSeconds")
	cleanFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *input == "" || *output == "" {
		return errors.New("usage: workbench clean -in clip -out output.mp4 [--config file]")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	machine, err := config.Load(*path, nil)
	if err != nil {
		return err
	}
	report, err := clean.Run(ctx, machine, *input, *output, spans, cfg)
	if err != nil {
		if errors.Is(err, clean.ErrOutputRefused) {
			return err
		}
		return exitError{exitDependency, err}
	}
	return writeReport(stdout, report)
}

func cleanFlags(fs *flag.FlagSet, cfg *clean.Config) {
	fs.StringVar(&cfg.Mode, "mode", cfg.Mode, "stageA or full")
	fs.IntVar(&cfg.Grid, "grid", cfg.Grid, "adaptive grid size (0 disables adaptive blending)")
	fs.Var(float32Flag{&cfg.LumaLo}, "luma-lo", "cell horizontal excess HF where luma cleaning starts")
	fs.Var(float32Flag{&cfg.LumaHi}, "luma-hi", "cell horizontal excess HF where luma cleaning reaches 100 percent")
	fs.StringVar(&cfg.Grade, "grade", cfg.Grade, "preset ("+strings.Join(grade.IDs(), ", ")+"), inline JSON or @file.json")
	fs.BoolVar(&cfg.OSDRestore, "osd-restore", cfg.OSDRestore, "sample stationary OSD and restore damaged glyphs")
	fs.Float64Var(&cfg.StartS, "ss", cfg.StartS, "start in seconds on the full clip clock")
	fs.Float64Var(&cfg.DurationS, "t", cfg.DurationS, "duration in seconds (0 means to end)")
	fs.Float64Var(&cfg.TiltDeg, "tilt", cfg.TiltDeg, "camera uptilt in degrees")
	fs.Float64Var(&cfg.FocalPx, "focal", cfg.FocalPx, "camera focal length at width 720")
	fs.IntVar(&cfg.Workers, "workers", cfg.Workers, "worker goroutines")
	fs.StringVar(&cfg.Encoder, "encoder", cfg.Encoder, "x264 or nvenc")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "processing timeout")
}

type gyroFlags []string

func (g *gyroFlags) String() string { return strings.Join(*g, ",") }
func (g *gyroFlags) Set(value string) error {
	*g = append(*g, value)
	return nil
}

// float32Flag keeps parsing and range errors in the flag boundary.
type float32Flag struct{ value *float32 }

func (f float32Flag) String() string { return strconv.FormatFloat(float64(*f.value), 'g', -1, 32) }
func (f float32Flag) Set(s string) error {
	n, err := strconv.ParseFloat(s, 32)
	if err != nil {
		return err
	}
	*f.value = float32(n)
	return nil
}
