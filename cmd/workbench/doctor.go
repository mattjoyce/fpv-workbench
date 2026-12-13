package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/doctor"
)

// doctorCommand probes every dependency and writes one row per check, as text
// or as the workbench.doctor/1 document.
func doctorCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench doctor", flag.ContinueOnError)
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
		return errors.New("unexpected arguments to doctor")
	}
	flags := make(map[string]string)
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "config" && f.Name != "json" {
			flags[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	report := doctor.Run(ctx, *path, flags, doctor.Options{Version: resolveVersion()})
	if err := report.Write(stdout, *jsonOutput); err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New("doctor found a problem")}
	}
	return nil
}
