package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

func cacheCommand(args []string, out, stderr io.Writer) (err error) {
	if len(args) == 0 {
		return errors.New("expected cache show or cache prune")
	}
	fs := flag.NewFlagSet("cache "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	var jsonOutput, all bool
	var age time.Duration
	switch args[0] {
	case "show":
		fs.BoolVar(&jsonOutput, "json", false, "write JSON")
	case "prune":
		fs.BoolVar(&all, "all", false, "remove all entries")
		fs.DurationVar(&age, "older-than", 0, "remove entries older than this duration")
	default:
		return errors.New("expected cache show or cache prune")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected cache arguments")
	}
	if args[0] == "prune" && (age < 0 || (all == (age > 0))) {
		return errors.New("choose --all or a positive --older-than duration")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		return err
	}
	s, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	if args[0] == "prune" {
		var cutoff time.Time
		if !all {
			cutoff = time.Now().Add(-age)
		}
		return s.Prune(cutoff)
	}
	summary, err := s.Show()
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(summary)
	}
	_, err = fmt.Fprintf(out, "%d bytes, %d entries, %d failures, on %s\n", summary.Bytes, summary.Entries, summary.Failures, summary.Filesystem)
	if err == nil && summary.Wedged != "" {
		_, err = fmt.Fprintf(out, "heavy slot wedged: %s\n", summary.Wedged)
	}
	return err
}
