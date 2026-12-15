package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/serve"
)

func serveCommand(ctx context.Context, args []string, stderr io.Writer) error {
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
	return serve.Run(ctx, cfg, serve.Options{Log: slog.New(slog.NewTextHandler(stderr, nil))})
}
