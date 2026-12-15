package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/propose"
)

// explainCommand prints the evidence behind one event, flight or placement: what
// the workbench would propose for it now, why, what Anam holds and the
// measurements it rests on. It reads what propose reads, so it needs Anam, and it
// writes nothing and posts nothing. The report is one JSON document on stdout.
// Exit codes are propose's: 3 when Anam or the data root does not answer, 2 for
// usage or a config that will not load, and 1 for an id that nothing holds.
func explainCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench explain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	sess := fs.String("session", "", "the session the id is of (default: found from Anam, or from the id's date)")
	var id string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if id != "" {
			return errors.New("explain takes one id")
		}
		id, rest = fs.Arg(0), fs.Args()[1:]
	}
	if id == "" {
		return errors.New("usage: workbench explain <event:... | flight:... | placement:...> [--session name] [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		return errors.Join(writeReport(stdout, &propose.ExplainReport{Schema: propose.ExplainSchema, Version: resolveVersion(), ID: id, Error: err.Error(), Why: []string{}}),
			exitError{exitCode(err), err})
	}
	rep, err := propose.Explain(ctx, cfg, id, *sess, propose.Options{Version: resolveVersion(), DryRun: true, Log: slog.New(slog.NewTextHandler(stderr, nil))})
	if werr := writeReport(stdout, rep); werr != nil {
		return werr
	}
	return proposeExit(err)
}
