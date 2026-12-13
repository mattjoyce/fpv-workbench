//go:build darwin || linux

package blackbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

func workDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log.bbl"), []byte("not a real log"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func okLog(n int) fakedecoder.Log {
	return fakedecoder.Log{
		CSV:     fakedecoder.CSV(n, func(int) string { return "ANGLE_MODE" }),
		Headers: fakedecoder.Headers(alpha),
		Events:  `{"name":"Log clean end", "time":1}` + "\n",
	}
}

func TestVersionNamesTheBuild(t *testing.T) {
	t.Parallel()
	tool := fakedecoder.New(t, fakedecoder.Options{})
	path, v, err := Version(t.Context(), tool)
	if err != nil {
		t.Fatal(err)
	}
	if path != tool || !strings.HasPrefix(v, "built Jan  1 2026 00:00:00, sha256:") {
		t.Fatalf("%s %q", path, v)
	}
	other := fakedecoder.New(t, fakedecoder.Options{Mode: "fail"})
	if _, v2, err := Version(t.Context(), other); err != nil || v2 == v {
		t.Fatalf("two different binaries share a version: %q %q %v", v, v2, err)
	}
}

func TestVersionRefusesOtherPrograms(t *testing.T) {
	t.Parallel()
	if _, _, err := Version(t.Context(), "/nonexistent/blackbox_decode"); err == nil {
		t.Error("a missing tool has a version")
	}
	notIt := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(notIt, []byte("#!/bin/sh\necho hello\n"), 0o700); err != nil { //nolint:gosec,nolintlint // A test script must be executable.
		t.Fatal(err)
	}
	if err := fakedecoder.Warm(notIt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Version(t.Context(), notIt); err == nil || !strings.Contains(err.Error(), "is not blackbox_decode") {
		t.Errorf("another program passed: %v", err)
	}
}

func TestDecodeReadsEveryLogInTheFile(t *testing.T) {
	t.Parallel()
	tool := fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(5), okLog(3)}})
	dir := workDir(t)
	f, err := Decode(t.Context(), tool, dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != "blackbox" || len(f.Logs) != 2 || f.Logs[0].Index != 1 || f.Logs[0].Rows != 5 || f.Logs[1].Index != 2 || f.Logs[1].Rows != 3 {
		t.Fatalf("%+v", f)
	}
	if f.Logs[0].Info["clean_end"] != "true" || f.Logs[1].Info["firmware"] != "Betaflight 2026.6.0-alpha" {
		t.Fatalf("info %v", f.Logs[0].Info)
	}
	// The decoder wrote beside nothing but its own output directory.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("work directory has %v", entries)
	}
}

func TestDecodeFailuresSayWhy(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{"fail": "Failed to parse the log: boom", "empty": "wrote no logs"} {
		tool := fakedecoder.New(t, fakedecoder.Options{Mode: mode})
		_, err := Decode(t.Context(), tool, workDir(t))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestDecodeComparesRowsWithTheDecodersFrameCount(t *testing.T) {
	t.Parallel()
	good := okLog(5)
	short := okLog(5)
	short.Frames = 6
	noCount := okLog(3)
	noCount.NoSummary = true
	// Only the log with a count that differs fails the file, and the message names it.
	tool := fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{good, short, noCount}})
	_, err := Decode(t.Context(), tool, workDir(t))
	if err == nil || !strings.Contains(err.Error(), "log 2 has 5 rows and the decoder counted 6 frames") || strings.Contains(err.Error(), "log 1") || strings.Contains(err.Error(), "log 3") {
		t.Fatalf("%v", err)
	}
	// A log the decoder printed no count for is kept, with a note.
	tool = fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{good, noCount}})
	f, err := Decode(t.Context(), tool, workDir(t))
	if err != nil || len(f.Logs) != 2 || len(f.Logs[0].Notes) != 0 || len(f.Logs[1].Notes) != 1 || !strings.Contains(f.Logs[1].Notes[0], "no frame count") {
		t.Fatalf("%v %+v", err, f.Logs)
	}
}

func TestASkippedRowStillCountsAsAFrameTheDecoderWrote(t *testing.T) {
	t.Parallel()
	// The decoder counts 5 frames and writes 5 rows, one of them with a time the
	// parser cannot read, so 4 are kept and the file is whole.
	bad := okLog(5)
	bad.CSV = strings.Replace(bad.CSV, "1010000", "10x0000", 1)
	if bad.CSV == okLog(5).CSV {
		t.Fatal("the time cell was not spoiled")
	}
	tool := fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{bad}})
	f, err := Decode(t.Context(), tool, workDir(t))
	if err != nil {
		t.Fatalf("one bad time cell failed the file: %v", err)
	}
	if l := f.Logs[0]; l.Rows != 4 || !slices.Contains(l.Notes, "1 rows skipped because their time could not be read") {
		t.Fatalf("rows %d, notes %v", l.Rows, l.Notes)
	}
	// A real shortfall is still caught when a row is skipped too: the decoder
	// counted 6 frames and wrote 5 rows.
	bad.Frames = 6
	tool = fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{bad}})
	if _, err := Decode(t.Context(), tool, workDir(t)); err == nil || !strings.Contains(err.Error(), "log 1 has 5 rows and the decoder counted 6 frames") {
		t.Fatalf("a short CSV passed: %v", err)
	}
}

func TestALogTheDecoderCountedButDidNotWriteFailsTheFile(t *testing.T) {
	t.Parallel()
	gone := okLog(4)
	gone.NoFiles = true
	for name, logs := range map[string][]fakedecoder.Log{
		"beside a good one": {okLog(5), gone},
		"the only one":      {gone},
	} {
		tool := fakedecoder.New(t, fakedecoder.Options{Logs: logs})
		_, err := Decode(t.Context(), tool, workDir(t))
		if err == nil || !jobs.IsTransient(err) || !strings.Contains(err.Error(), "has no CSV and the decoder counted 4 frames") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOneUnreadableLogDoesNotCostTheOthers(t *testing.T) {
	t.Parallel()
	cutHeader := fakedecoder.Log{NoSummary: true, Headers: fakedecoder.Headers(alpha)}
	noClock := fakedecoder.Log{CSV: "loopIteration, rcCommand[0]\n1, 2\n", NoSummary: true}
	tool := fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(5), cutHeader, noClock, okLog(3)}})
	f, err := Decode(t.Context(), tool, workDir(t))
	if err != nil || len(f.Logs) != 4 {
		t.Fatalf("%v %+v", err, f.Logs)
	}
	for i, rows := range []int{5, 0, 0, 3} {
		if f.Logs[i].Index != i+1 || f.Logs[i].Rows != rows {
			t.Errorf("log %d: %+v", i+1, f.Logs[i])
		}
	}
	for _, i := range []int{1, 2} {
		l := f.Logs[i]
		if l.Info[UnreadableKey] != "true" || len(l.Notes) != 1 {
			t.Errorf("log %d: %+v", i+1, l)
		}
	}
	if f.Logs[1].Info["firmware"] == "" {
		t.Error("the headers of the cut log were dropped")
	}
	if f.Logs[0].Info[UnreadableKey] != "" || len(f.Logs[0].Notes) != 0 {
		t.Errorf("a good log was marked: %+v", f.Logs[0])
	}
}

func TestDecodeRefusesACSVThatStopsInARow(t *testing.T) {
	t.Parallel()
	// The last row has all its fields but no newline, so the count cannot tell.
	cut := okLog(5)
	cut.CSV = strings.TrimSuffix(cut.CSV, "\n")
	tool := fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{cut}})
	_, err := Decode(t.Context(), tool, workDir(t))
	if err == nil || !strings.Contains(err.Error(), "stops in the middle of a row") {
		t.Fatalf("%v", err)
	}
}

func TestDecodeTimeoutKillsTheGroup(t *testing.T) {
	t.Parallel()
	tool := fakedecoder.New(t, fakedecoder.Options{Mode: "hang"})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Decode(ctx, tool, workDir(t))
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("hung decoder: %v after %s", err, time.Since(start))
	}
}
