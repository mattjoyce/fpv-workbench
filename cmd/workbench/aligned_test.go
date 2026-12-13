//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/status"
)

func TestMarksOfAVerdict(t *testing.T) {
	t.Parallel()
	got := marksOf(map[string]align.Verdict{
		"a.bbl": {Placed: true, Reason: "throttle-fit, high confidence"},
		"b.bbl": {Reason: "log 1: no armed radio log pairs with it"},
		"c.bbl": {Reason: "no cached traces; run `workbench extract` on the session first", RetryMayHelp: true},
		"d.bbl": {Down: true, Reason: "blackbox_decode is not available", RetryMayHelp: true},
	})
	want := map[string]status.Mark{
		"a.bbl": {State: status.Yes, Reason: "throttle-fit, high confidence"},
		"b.bbl": {State: status.No, Reason: "log 1: no armed radio log pairs with it"},
		"c.bbl": {State: status.No, Reason: "no cached traces; run `workbench extract` on the session first", RetryMayHelp: true},
		"d.bbl": {State: status.Unknown, Reason: "blackbox_decode is not available", RetryMayHelp: true},
	}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: %+v, want %+v", k, got[k], w)
		}
	}
}

// Status reads align's answer for a blackbox file the cache has no traces for:
// no, with the step to take, and the cache is neither made nor claimed. Before
// align was wired in, this column was unknown for every blackbox log.
func TestStatusFillsTheAlignedColumnWithoutTouchingTheCache(t *testing.T) {
	path := commandMachine(t)
	dir := filepath.Dir(path)
	ev := filepath.Join(dir, "data", "flights", "2026-01-02-site", "evidence")
	for rel, body := range map[string]string{"blackbox/btfl_001.bbl": "a log", "RadioLogs/Model-2026-01-02-100000.csv": "a radio log", "video/VID00001.mov": "a video"} {
		file := filepath.Join(ev, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, file, body)
	}
	var out bytes.Buffer
	err := run([]string{"status", "2026-01-02-site", "--json", "--config", path}, &out, io.Discard)
	if exitCode(err) != 3 { // Anam is not there
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	var r status.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	aligned := map[string]status.Mark{}
	for _, f := range r.Files {
		aligned[filepath.Base(f.Path)] = f.Aligned
	}
	if m := aligned["btfl_001.bbl"]; m.State != status.No || !strings.Contains(m.Reason, "extract") || !m.RetryMayHelp {
		t.Errorf("blackbox: %+v", m)
	}
	for _, name := range []string{"Model-2026-01-02-100000.csv", "VID00001.mov"} {
		if m := aligned[name]; m.State != status.NotApplicable || m.Reason == "" {
			t.Errorf("%s: %+v", name, m)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "cache")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("status made the cache: %v", err)
	}
}
