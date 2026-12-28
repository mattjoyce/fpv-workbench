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
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

const cleanUsage = "usage: workbench clean <session> [--profile id|@file.json] [--clip rec:<id>] [--config file]\n" +
	"       workbench clean -in clip -out output.mp4 [-profile id|@file.json] [--config file]\n" +
	"       workbench clean --list-profiles [--config file]"

func cleanCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return cleanWith(ctx, args, stdout, stderr, nil)
}

func cleanWith(ctx context.Context, args []string, stdout, stderr io.Writer, reader session.Reader) error {
	fs := flag.NewFlagSet("workbench clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	listProfiles := fs.Bool("list-profiles", false, "list available cleaner profiles as JSON")
	profileSpec := fs.String("profile", "", "cleaner profile id or @file.json (session mode default: none)")
	only := fs.String("clip", "", "session mode: clean only this recording, as rec:<12 hex digits>")
	input := fs.String("in", "", "single-file mode: input clip")
	output := fs.String("out", "", "single-file mode: output MP4 outside the configured data root")
	cfg := clean.DefaultConfig()
	var spans gyroFlags
	fs.Var(&spans, "bbl", "single-file mode: repeatable decoded CSV path:clipOffsetSeconds")
	cleanFlags(fs, &cfg)

	sessionName, setFlags, err := parseCleanArgs(fs, args)
	if err != nil {
		return err
	}
	if *listProfiles {
		return cleanListProfiles(*path, sessionName, *input, *output, stdout)
	}
	if *input != "" || *output != "" {
		if sessionName != "" || *input == "" || *output == "" || *only != "" {
			return errors.New(cleanUsage)
		}
		return cleanSingleFile(ctx, *path, *input, *output, *profileSpec, spans, cfg, setFlags, stdout)
	}
	if sessionName == "" {
		return errors.New(cleanUsage)
	}
	if len(spans) > 0 || setFlags["ss"] || setFlags["t"] {
		return errors.New("clean session mode does not accept -bbl, -ss or -t")
	}
	return cleanSession(ctx, *path, sessionName, *profileSpec, *only, cfg, setFlags, reader, stdout, stderr)
}

// parseCleanArgs allows flags after the positional session name, matching remux.
func parseCleanArgs(fs *flag.FlagSet, args []string) (string, map[string]bool, error) {
	var pos string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return "", nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		if pos != "" {
			return "", nil, errors.New(cleanUsage)
		}
		pos, rest = fs.Arg(0), fs.Args()[1:]
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	return pos, setFlags, nil
}

func cleanListProfiles(cfgPath, sessionName, input, output string, stdout io.Writer) error {
	if sessionName != "" || input != "" || output != "" {
		return errors.New(cleanUsage)
	}
	machine, err := config.Load(cfgPath, nil)
	if err != nil {
		return err
	}
	profiles, err := clean.LoadProfiles(machine.ProfilesDir)
	if err != nil {
		return err
	}
	type row struct {
		clean.Profile
		SettingsDigest string `json:"settings_digest"`
	}
	rows := make([]row, len(profiles))
	for i, p := range profiles {
		rows[i] = row{Profile: p, SettingsDigest: p.SettingsDigest()}
	}
	return writeReport(stdout, map[string]any{
		"schema":       "workbench.clean.profiles/1",
		"profiles_dir": machine.ProfilesDir,
		"profiles":     rows,
	})
}

func cleanSingleFile(ctx context.Context, cfgPath, input, output, profileSpec string, spans []string, cfg clean.Config, setFlags map[string]bool, stdout io.Writer) error {
	machine, err := config.Load(cfgPath, nil)
	if err != nil {
		return err
	}
	if !setFlags["encoder"] && machine.CleanEncoder != "" {
		cfg.Encoder = machine.CleanEncoder
	}
	if profileSpec != "" {
		p, err := clean.ResolveProfile(profileSpec, machine.ProfilesDir)
		if err != nil {
			return err
		}
		cfg, err = applyProfileToConfig(p, cfg, setFlags)
		if err != nil {
			return err
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	report, err := clean.Run(ctx, machine, input, output, spans, cfg)
	if err != nil {
		if errors.Is(err, clean.ErrOutputRefused) {
			return err
		}
		return exitError{exitDependency, err}
	}
	return writeReport(stdout, report)
}

// applyProfileToConfig starts from p's settings and re-applies any flags explicitly set on the CLI.
func applyProfileToConfig(p clean.Profile, cli clean.Config, setFlags map[string]bool) (clean.Config, error) {
	base, err := p.ToConfig(cli.Encoder, cli.Workers, cli.Timeout)
	if err != nil {
		return clean.Config{}, err
	}
	base.StartS = cli.StartS
	base.DurationS = cli.DurationS
	if setFlags["mode"] {
		base.Mode = cli.Mode
	}
	if setFlags["grid"] {
		base.Grid = cli.Grid
	}
	if setFlags["luma-lo"] {
		base.LumaLo = cli.LumaLo
	}
	if setFlags["luma-hi"] {
		base.LumaHi = cli.LumaHi
	}
	if setFlags["grade"] {
		base.Grade = cli.Grade
	}
	if setFlags["osd-restore"] {
		base.OSDRestore = cli.OSDRestore
	}
	if setFlags["tilt"] {
		base.TiltDeg = cli.TiltDeg
	}
	if setFlags["focal"] {
		base.FocalPx = cli.FocalPx
	}
	return base, nil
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
