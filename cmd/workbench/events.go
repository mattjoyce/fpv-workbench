package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

// eventsCommand finds a session's flight events in the cache and Anam's
// definition of the event type. It posts nothing and writes nothing but its
// report, which is one JSON document on stdout; progress goes to stderr. It needs
// Anam for the live definition the kinds are checked against, and exits 3 without
// it. The exit codes are the contract's: 1 for data that did not read or a table
// that does not match the definition, 2 for usage, config or an extract not yet
// run, and 3 for a dependency that did not answer.
func eventsCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench events", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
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
			return errors.New("events takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	if session == "" {
		return errors.New("usage: workbench events <session> [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		report := events.Report{Schema: events.ReportSchema, Version: resolveVersion(), Session: extract.SessionName(session), Error: err.Error(),
			Events: []events.Event{}}
		return errors.Join(writeReport(stdout, report), exitError{exitCode(err), err})
	}
	report := events.Run(ctx, cfg, session, events.Options{Version: resolveVersion(), Log: slog.New(slog.NewTextHandler(stderr, nil))})
	if err := writeReport(stdout, report); err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New(eventsFailureSummary(report))}
	}
	return nil
}

func eventsFailureSummary(r events.Report) string {
	if r.Error != "" {
		return "events: " + r.Error
	}
	return "events: some inputs were left out; see skipped in the report"
}
