package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/propose"
)

// proposeCommand writes the facts of a session as a proposal file for
// anam_submit.py and says what each fact would do to Anam. It posts nothing. It
// needs Anam, for the live definitions and the diff, and writes nothing and
// exits 3 without it. The report is one JSON document on stdout.
func proposeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench propose", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	out := fs.String("out", "", "root folder to write <date>/workbench-<session>-<source>.jsonl under (default: the data root's anam/out)")
	dry := fs.Bool("dry-run", false, "report what would be written and write nothing")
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
			return errors.New("propose takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	if session == "" {
		return errors.New("usage: workbench propose <session> [--out folder] [--dry-run] [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		report := propose.Report{Schema: propose.ReportSchema, Version: resolveVersion(), Session: extract.SessionName(session), Error: err.Error(),
			Definitions: map[string]int{}, Assumptions: []string{}, Files: []propose.FileReport{}, Facts: []propose.FactReport{}, Held: []propose.Held{},
			ClipPlacements: []propose.ClipReport{}, ToResend: []propose.Resend{}, Summary: map[string]propose.Counts{}}
		return errors.Join(writeReport(stdout, report), exitError{exitCode(err), err})
	}
	p, err := propose.Run(ctx, cfg, session, propose.Options{Version: resolveVersion(), Out: *out, DryRun: *dry, Log: slog.New(slog.NewTextHandler(stderr, nil))})
	if werr := writeReport(stdout, p.Report); werr != nil {
		return werr
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, propose.ErrNotAnswering), errors.Is(err, config.ErrNotAnswering):
		return exitError{exitDependency, err}
	case errors.Is(err, propose.ErrNeedsExtract):
		return exitError{exitUsage, err}
	case errors.Is(err, propose.ErrInvalid):
		return exitError{1, err}
	}
	return exitError{exitCode(err), fmt.Errorf("propose: %w", err)}
}
