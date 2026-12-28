package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/remote"
	"github.com/mattjoyce/fpv-workbench/internal/serve"
)

func serveCommand(ctx context.Context, args []string, stderr io.Writer) error {
	return serveWith(ctx, args, stderr, serve.Options{})
}

// serveWith is serveCommand with the server's options, so a test can stand in
// for the machine's interfaces.
func serveWith(ctx context.Context, args []string, stderr io.Writer, opts serve.Options) error {
	fs := flag.NewFlagSet("workbench serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: workbench serve [--config file]")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		return err
	}
	if opts.ConfigPath == "" {
		if expanded, expErr := remote.ExpandPath(*path); expErr == nil {
			if abs, absErr := filepath.Abs(expanded); absErr == nil {
				opts.ConfigPath = abs
			} else {
				opts.ConfigPath = expanded
			}
		}
	}
	opts.Log = slog.New(slog.NewTextHandler(stderr, nil))
	return serve.Run(ctx, cfg, opts)
}
