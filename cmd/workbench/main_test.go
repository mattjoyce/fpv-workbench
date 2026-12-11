package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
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
