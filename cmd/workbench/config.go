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
	return config.Check(*path, flags, *jsonOutput, stdout)
}

func configPath() string {
	if path := os.Getenv("FPV_WORKBENCH_CONFIG"); path != "" {
		return path
	}
	return "./config.yaml"
}
