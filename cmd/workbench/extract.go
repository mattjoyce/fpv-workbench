package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

// extractCommand decodes the session's blackbox logs and parses its radio logs.
// The report is one JSON document on stdout, and progress goes to stderr.
func extractCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench extract", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	noVideo := fs.Bool("no-video", false, "extract logs without measuring video")
	noAudio := fs.Bool("no-audio", false, "extract logs without measuring recordings")
	retry := fs.Bool("retry", false, "run again the jobs whose failure is cached")
	// The flags may follow the session, as in `extract <session> --retry`.
	var session string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if session != "" {
			return errors.New("extract takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	if session == "" {
		return errors.New("usage: workbench extract <session> [--retry] [--no-video] [--no-audio] [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		report := extract.Report{Schema: extract.ReportSchema, Version: resolveVersion(), Session: extract.SessionName(session), Error: err.Error(), Results: []extract.Result{}}
		// A config that will not load is a usage error; one whose data root or
		// file did not answer, or whose cache was not proved outside the data
		// root, is a dependency down.
		return errors.Join(writeReport(stdout, report), exitError{exitCode(err), err})
	}
	report := extract.Run(ctx, cfg, session, extract.Options{
		Retry:        *retry,
		WithoutVideo: *noVideo,
		WithoutAudio: *noAudio,
		Version:      resolveVersion(),
		Log:          slog.New(slog.NewTextHandler(stderr, nil)),
	})
	if err := writeReport(stdout, report); err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New(failureSummary(report))}
	}
	return nil
}

func writeReport(w io.Writer, r any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func failureSummary(r extract.Report) string {
	if r.Error != "" {
		return "extract: " + r.Error
	}
	return fmt.Sprintf("extract: %d failed, %d skipped, %d ok", r.Summary.Failed, r.Summary.Skipped, r.Summary.OK)
}
