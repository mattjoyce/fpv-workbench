package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/serve"
)

func TestRunPrintsVersion(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"version"}, {"--version"}} {
		var out bytes.Buffer
		if err := run(args, &out, io.Discard); err != nil {
			t.Fatalf("run(%q): %v", args, err)
		}
		if !strings.HasPrefix(out.String(), "workbench ") {
			t.Errorf("run(%q) printed %q, want a line starting with \"workbench \"", args, out.String())
		}
	}
}

func TestRunRejectsUnknownCommand(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := run([]string{"fly"}, &out, io.Discard); err == nil {
		t.Fatal("run(fly) returned nil, want an error")
	}
	if out.Len() != 0 {
		t.Errorf("run(fly) printed %q, want nothing on stdout", out.String())
	}
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	wrapped := fmt.Errorf("open: %w", config.ErrNotAnswering)
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, 0},
		{flag.ErrHelp, 0},
		{fmt.Errorf("wrapped: %w", flag.ErrHelp), 0},
		{context.Canceled, 0},
		{fmt.Errorf("serve: %w", context.Canceled), 0},
		{http.ErrServerClosed, 0},
		{fmt.Errorf("serve: %w", http.ErrServerClosed), 0},
		{errors.New("usage"), 2},
		{exitError{3, errors.New("a dependency")}, 3},
		{wrapped, 3},
		{jobs.ErrBusy, 3},
		{jobs.ErrWedged, 3},
		{jobs.ErrDown, 3},
		{fmt.Errorf("extract: %w", jobs.ErrDown), 3},
		{fmt.Errorf("serve: %w", serve.ErrTailnet), 3},
		{fmt.Errorf("serve: %w: address in use", serve.ErrListen), 3},
		{fmt.Errorf("serve: %w: context deadline exceeded", serve.ErrShutdown), 3},
		{errors.Join(serve.ErrListen, http.ErrServerClosed), 3},
		{errors.Join(serve.ErrShutdown, context.Canceled), 3},
		{exitError{3, context.Canceled}, 3},
	} {
		if got := exitCode(tc.err); got != tc.want {
			t.Errorf("exitCode(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
}

func TestHelpIsNotAFailure(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}, {"config", "check", "-h"}, {"cache", "show", "-h"}, {"doctor", "-h"}, {"status", "-h"}} {
		var out, errOut bytes.Buffer
		err := run(args, &out, &errOut)
		if code := exitCode(err); code != 0 {
			t.Errorf("%v exited %d: %v", args, code, err)
		}
		if out.Len()+errOut.Len() == 0 {
			t.Errorf("%v printed no usage", args)
		}
	}
	if code := exitCode(run([]string{"fly"}, io.Discard, io.Discard)); code != 2 {
		t.Errorf("unknown command exited %d", code)
	}
}
