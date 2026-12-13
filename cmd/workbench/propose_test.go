package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/propose"
)

func TestProposeNeedsASession(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"propose"}, &out, &errOut)
	if code := exitCode(err); code != 2 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q: %v", code, out.String(), err)
	}
	if code := exitCode(run([]string{"propose", "a", "b"}, &out, &errOut)); code != 2 {
		t.Fatalf("two sessions exited %d", code)
	}
}

func TestProposeReportsABadConfigAsJSON(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"propose", "2026-01-02-site", "--config", filepath.Join(t.TempDir(), "no-such.yaml")}, &out, &errOut)
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit %d: %v", code, err)
	}
	var report struct {
		Schema, Session, Error string
		OK                     bool
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if report.Schema != "workbench.propose/1" || report.Session != "2026-01-02-site" || report.Error == "" || report.OK {
		t.Fatalf("%+v", report)
	}
}

// With Anam down, propose writes nothing and exits 3 (review 3.3 A3, pending
// Matt): there is no live definition to check against and no diff to make.
func TestProposeWithAnamDownWritesNothingAndExits3(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := filepath.Join(dir, "reader.token")
	if err := os.WriteFile(token, []byte("invented-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights", "2026-01-02-site"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ntoken_file: " + token + "\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(dir, "scratch")
	if err := os.Mkdir(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--out", scratch}, {"--dry-run"}} {
		var out, errOut bytes.Buffer
		err := run(append([]string{"propose", "2026-01-02-site", "--config", cfg}, extra...), &out, &errOut)
		if code := exitCode(err); code != 3 {
			t.Fatalf("%v: exit %d: %v\n%s", extra, code, err, errOut.String())
		}
		var report struct {
			Error string
			OK    bool
			Files []any
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.OK || report.Error == "" || len(report.Files) != 0 {
			t.Fatalf("%v: %s", err, out.String())
		}
		if bytes.Contains(out.Bytes(), []byte("invented-token")) || bytes.Contains(errOut.Bytes(), []byte("invented-token")) {
			t.Fatal("the token was printed")
		}
	}
	if entries, _ := os.ReadDir(scratch); len(entries) != 0 {
		t.Fatalf("Anam was down and %v was written", entries)
	}
	if _, err := os.Stat(filepath.Join(data, "anam")); err == nil {
		t.Fatal("a folder was made in the data root")
	}
}

func TestProposeRefusesATargetUnderEvidence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	evidence := filepath.Join(dir, "evidence")
	if err := os.Mkdir(evidence, 0o755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights", "2026-01-02-site"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := run([]string{"propose", "2026-01-02-site", "--config", cfg, "--out", evidence}, &out, &errOut)
	if code := exitCode(err); code != 2 || !strings.Contains(err.Error(), "under evidence") {
		t.Fatalf("a target under evidence exited %d: %v", code, err)
	}
}

// A target folder that is not there is the machine's failure and exits 3, a
// payload that is not a fact is the data's and exits 1, and 2 is left for the
// command line and the config (review 3.3 S4).
func TestProposeExitsByWhatStoppedIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights", "2026-01-02-site"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := run([]string{"propose", "2026-01-02-site", "--config", cfg, "--out", filepath.Join(dir, "none")}, &out, &errOut)
	if code := exitCode(err); code != 3 || !strings.Contains(out.String(), `"ok": false`) {
		t.Fatalf("a missing target exited %d: %v\n%s", code, err, out.String())
	}
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"a number with no spelling": {fmt.Errorf("%w: wire: an absent number was written", propose.ErrInvalid), 1},
		"a file that failed":        {fmt.Errorf("%w: btfl_003.bbl", propose.ErrIncomplete), 1},
		"a write that failed":       {fmt.Errorf("%w: disk full", propose.ErrIO), 3},
		"a hung data root":          {fmt.Errorf("stat: %w", config.ErrNotAnswering), 3},
		"a cancelled run":           {fmt.Errorf("propose: %w", context.Canceled), 3},
		"a run that timed out":      {fmt.Errorf("propose: %w", context.DeadlineExceeded), 3},
		"a retryable file":          {fmt.Errorf("%w: %w", propose.ErrRetryable, propose.ErrIncomplete), 3},
		"a step the caller missed":  {propose.ErrNeedsExtract, 2},
		"a bad option":              {propose.ErrUsage, 2},
		"something unnamed":         {errors.New("surprise"), 1},
	} {
		if got := exitCode(proposeExit(c.err)); got != c.want {
			t.Errorf("%s exited %d, want %d", name, got, c.want)
		}
	}
}

// A session that is not in the data root, or a name that does not begin with a
// date, is the caller's, and exits 2 whether or not Anam answers (second round,
// item 4). The name is judged before any read.
func TestProposeAMissingSessionOrABadNameExits2(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-01-02-site", "tomorrow", "2026-13-45-x", "2026-01-02"} {
		var out, errOut bytes.Buffer
		err := run([]string{"propose", name, "--config", cfg, "--dry-run"}, &out, &errOut)
		if code := exitCode(err); code != 2 || !strings.Contains(out.String(), `"ok": false`) {
			t.Errorf("%s exited %d: %v", name, code, err)
		}
	}
}
