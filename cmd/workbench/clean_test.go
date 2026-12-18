package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
)

func TestCleanRefusesOutputUnderDataRoot(t *testing.T) {
	// commandMachine changes the process environment.
	path := commandMachine(t)
	data := filepath.Join(filepath.Dir(path), "data")
	input := filepath.Join(data, "flights", "2026-01-02-site", "evidence", "clip.mov")
	writeFixture(t, input, "invented clip")
	for _, out := range []string{
		filepath.Join(data, "cleaned.mp4"),
		filepath.Join(data, "new-dir", "cleaned.mp4"),
		input,
	} {
		var stdout bytes.Buffer
		err := run([]string{"clean", "-in", input, "-out", out, "--config", path}, &stdout, io.Discard)
		if !errors.Is(err, clean.ErrOutputRefused) {
			t.Fatalf("out %s: %v", out, err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("refused output printed %q", stdout.String())
		}
	}
	if _, err := os.Stat(filepath.Join(data, "new-dir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused output created a directory: %v", err)
	}
	if body, err := os.ReadFile(input); err != nil || string(body) != "invented clip" {
		t.Fatalf("source changed: %q %v", body, err)
	}
}

func TestCleanRequiresInputAndOutput(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"clean"}, {"clean", "-in", "a.mov"}, {"clean", "-out", "b.mp4"}, {"clean", "-in", "a", "-out", "b", "extra"}} {
		if err := run(args, io.Discard, io.Discard); exitCode(err) != 2 {
			t.Fatalf("%v: exit %d: %v", args, exitCode(err), err)
		}
	}
}
