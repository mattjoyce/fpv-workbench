package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/sha256sidecar"
)

const hashUsage = "usage: workbench hash <session> [--verify] [--config file]"

// hashCommand computes or verifies SHA-256 sidecars for a session's evidence
// files outside data_root, writing a JSON report to stdout.
func hashCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench hash", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	verify := fs.Bool("verify", false, "re-read bytes and verify against existing sidecars and manifests")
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
			return errors.New("hash takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	session = extract.SessionName(session)
	if session == "" || strings.Contains(session, "/") || !resolver.ValidEvidencePath(session) {
		return errors.New(hashUsage)
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		return err
	}
	rep, err := sha256sidecar.HashSession(ctx, cfg, session, *verify)
	if err != nil {
		return err
	}
	if err := writeReport(stdout, rep); err != nil {
		return err
	}
	if rep.Summary.Mismatch > 0 || rep.Summary.Errors > 0 {
		return exitError{1, fmt.Errorf("hash: %d mismatch, %d errors", rep.Summary.Mismatch, rep.Summary.Errors)}
	}
	return nil
}
