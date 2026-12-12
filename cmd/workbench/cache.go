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

// pruneSchema names the cache prune report in the CLI contract.
const pruneSchema = "workbench.cache.prune/1"

// pruneReport is what cache prune writes to stdout, on success and on failure.
type pruneReport struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	// Removed counts the entries deleted, also when the prune stopped part way.
	Removed int `json:"removed"`
}

func cacheCommand(args []string, out, stderr io.Writer) error {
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
	if args[0] == "prune" {
		if age < 0 || (all == (age > 0)) {
			return errors.New("choose --all or a positive --older-than duration")
		}
		return cachePrune(out, *path, all, age)
	}
	return cacheShow(out, *path, jsonOutput)
}

// openCache loads the config and opens the cache it names.
func openCache(path string) (*jobs.Store, error) {
	cfg, err := config.Load(path, nil)
	if err != nil {
		return nil, err
	}
	return jobs.Open(cfg.CacheDir)
}

// cachePrune writes one JSON report whether or not the prune worked. The exit
// code follows the contract: 2 for config, 3 when the slot is busy or wedged.
func cachePrune(out io.Writer, path string, all bool, age time.Duration) error {
	report := pruneReport{Schema: pruneSchema, Version: resolveVersion()}
	var err error
	report.Removed, err = func() (removed int, err error) {
		s, err := openCache(path)
		if err != nil {
			return 0, err
		}
		defer func() { err = errors.Join(err, s.Close()) }()
		var cutoff time.Time
		if !all {
			cutoff = time.Now().Add(-age)
		}
		return s.Prune(cutoff)
	}()
	report.OK = err == nil
	if err != nil {
		report.Error = err.Error()
	}
	if werr := writeJSON(out, report); werr != nil {
		return errors.Join(werr, err)
	}
	return reportFailure(err)
}

// cacheShow writes the summary as text, or as JSON, which carries the error
// when the cache cannot be read.
func cacheShow(out io.Writer, path string, jsonOutput bool) error {
	// Showing the cache changes nothing in it, so it never claims a directory.
	summary, err := func() (jobs.Summary, error) {
		cfg, err := config.Load(path, nil)
		if err != nil {
			return jobs.Summary{Schema: jobs.ShowSchema}, err
		}
		return jobs.ShowAt(cfg.CacheDir)
	}()
	summary.Version = resolveVersion()
	summary.OK = err == nil
	if err != nil {
		summary.Error = err.Error()
	}
	if jsonOutput {
		if werr := writeJSON(out, summary); werr != nil {
			return errors.Join(werr, err)
		}
		return reportFailure(err)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%d bytes, %d entries, %d failures, on %s\n", summary.Bytes, summary.Entries, summary.Failures, summary.Filesystem)
	if err == nil && summary.Wedged != "" {
		_, err = fmt.Fprintf(out, "heavy slot wedged: %s\n", summary.Wedged)
	}
	return err
}

// reportFailure returns nil for no error, and otherwise an error that carries
// the exit code, since the report is already on stdout.
func reportFailure(err error) error {
	if err == nil {
		return nil
	}
	return exitError{exitCode(err), err}
}

func writeJSON(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }
