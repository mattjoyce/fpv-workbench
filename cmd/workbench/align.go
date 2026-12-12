package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

// alignCommand places the session's blackbox logs on the radio clock. It reads
// the traces extract left, so it needs no Anam and no heavy slot. The report is
// one JSON document on stdout, and progress goes to stderr.
func alignCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench align", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	// The flags may follow the session, as in `align <session> --config file`.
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
			return errors.New("align takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	if session == "" {
		return errors.New("usage: workbench align <session> [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		report := align.Report{Schema: align.ReportSchema, Version: resolveVersion(), Session: extract.SessionName(session), Error: err.Error(), Results: []align.Result{}}
		// A config that will not load is a usage error; one whose data root or
		// file did not answer, or whose cache was not proved outside the data
		// root, is a dependency down.
		return errors.Join(writeReport(stdout, report), exitError{exitCode(err), err})
	}
	report := align.Run(ctx, cfg, session, align.Options{
		Version: resolveVersion(),
		Log:     slog.New(slog.NewTextHandler(stderr, nil)),
	})
	if err := writeReport(stdout, report); err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New(alignFailureSummary(report))}
	}
	return nil
}

func alignFailureSummary(r align.Report) string {
	if r.Error != "" {
		return "align: " + r.Error
	}
	return fmt.Sprintf("align: %d failed, %d skipped, %d ok", r.Summary.Failed, r.Summary.Skipped, r.Summary.OK)
}
