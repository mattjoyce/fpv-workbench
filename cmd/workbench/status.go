package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/status"
)

// statusCommand says, per evidence file of one session, what is extracted,
// aligned, proposed and on Anam, as text or as the workbench.status/1 document.
func statusCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	jsonOutput := fs.Bool("json", false, "write the report as JSON")
	// The flags may follow the session, as in `status <session> --json`.
	var name string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if name != "" {
			return errors.New("status takes one session")
		}
		name, rest = fs.Arg(0), fs.Args()[1:]
	}
	if name == "" {
		return errors.New("usage: workbench status <session> [--json] [--config file]")
	}
	report := statusReport(ctx, *path, name)
	var err error
	if *jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	} else {
		err = report.WriteText(stdout)
	}
	if err != nil {
		return err
	}
	if code := report.ExitCode(); code != 0 {
		return exitError{code, errors.New(statusSummary(report))}
	}
	return nil
}

// statusReport loads the config and builds the report. A config that does not
// load is a report with the error, exit 2, or 3 when the data root is silent.
func statusReport(ctx context.Context, path, name string) status.Report {
	cfg, err := config.Load(path, nil)
	if err != nil {
		code := exitUsage
		if errors.Is(err, config.ErrNotAnswering) || errors.Is(err, config.ErrCacheUnproven) {
			code = exitDependency
		}
		return status.ErrorReport(resolveVersion(), extract.SessionName(name), err, code)
	}
	opt := status.Options{Version: resolveVersion()}
	// A client that cannot be made, for an invalid URL, leaves the Anam column
	// unknown with the reason.
	if c, err := anam.New(cfg.AnamURL, cfg.TokenFile, 0); err != nil {
		opt.Anam = unreachable{err}
	} else {
		defer c.Close()
		opt.Anam = anam.NewReader(c)
	}
	return status.Run(ctx, cfg, name, opt)
}

// unreachable is an Anam that cannot be asked, and says why.
type unreachable struct{ err error }

func (u unreachable) Holdings(context.Context, string) (anam.Holdings, error) {
	return anam.Holdings{}, u.err
}

func statusSummary(r status.Report) string {
	if r.Error != "" {
		return "status: " + r.Error
	}
	return fmt.Sprintf("status: a dependency did not answer (anam %s)", r.Anam.State)
}
