package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func configCheck(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench config check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	jsonOutput := fs.Bool("json", false, "write the report as JSON")
	for _, key := range config.Keys() {
		fs.String(strings.ReplaceAll(key, "_", "-"), "", "override "+key)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected arguments to config check")
	}
	flags := make(map[string]string)
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "config" && f.Name != "json" {
			flags[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	report := config.Check(*path, flags, resolveVersion())
	if err := report.Write(stdout, *jsonOutput); err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New("config check failed")}
	}
	return nil
}

func configPath() string {
	if path := os.Getenv("FPV_WORKBENCH_CONFIG"); path != "" {
		return path
	}
	return "./config.yaml"
}
