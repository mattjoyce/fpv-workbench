//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/doctor"
	"github.com/mattjoyce/fpv-workbench/internal/status"
)

// commandMachine writes a config for a data root with one empty session and an
// Anam that is not there. It changes the environment, so its tests are not
// parallel.
func commandMachine(t *testing.T) string {
	t.Helper()
	clearMachineEnv(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data", "flights", "2026-01-02-site", "evidence"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	writeFixture(t, path, fmt.Sprintf("data_root: data\nanam_url: http://127.0.0.1:1\ntoken_file: %s\nlisten_address: localhost:8810\ncache_dir: %s\nffmpeg: %s\nffprobe: %s\nblackbox_decode: %s\n",
		filepath.Join(dir, "absent.token"), filepath.Join(dir, "cache"), filepath.Join(dir, "no-ffmpeg"), filepath.Join(dir, "no-ffprobe"), filepath.Join(dir, "no-decoder")))
	return path
}

func TestDoctorCommand(t *testing.T) {
	path := commandMachine(t)
	var out bytes.Buffer
	err := run([]string{"doctor", "--json", "--config", path}, &out, io.Discard)
	if exitCode(err) != 3 {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	var r doctor.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != doctor.ReportSchema || r.OK || len(r.Checks) != 10 {
		t.Fatalf("%v\n%s", err, &out)
	}
	out.Reset()
	// A flag overrides the file, as in config check.
	err = run([]string{"doctor", "--config", path, "--anam-url", "not a url"}, &out, io.Discard)
	if exitCode(err) != 2 || !strings.HasPrefix(out.String(), "error: ") {
		t.Fatalf("exit %d: %s", exitCode(err), &out)
	}
	if err := run([]string{"doctor", "extra"}, io.Discard, io.Discard); exitCode(err) != 2 {
		t.Fatal(err)
	}
}

func TestStatusCommand(t *testing.T) {
	path := commandMachine(t)
	var out bytes.Buffer
	// The flags may follow the session. Anam is down, so the exit code is 3.
	err := run([]string{"status", "2026-01-02-site", "--json", "--config", path}, &out, io.Discard)
	if exitCode(err) != 3 {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	var r status.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != status.ReportSchema || r.Session != "2026-01-02-site" || r.Anam.State != status.Unknown {
		t.Fatalf("%v\n%s", err, &out)
	}
	out.Reset()
	err = run([]string{"status", "--config", path, "flights/2026-01-09-nowhere"}, &out, io.Discard)
	if exitCode(err) != 2 || !strings.HasPrefix(out.String(), "session 2026-01-09-nowhere\nerror: ") {
		t.Fatalf("exit %d: %s", exitCode(err), &out)
	}
	out.Reset()
	writeFixture(t, path, "data_root: [\n")
	err = run([]string{"status", "2026-01-02-site", "--config", path, "--json"}, &out, io.Discard)
	if exitCode(err) != 2 || !strings.Contains(out.String(), `"error"`) {
		t.Fatalf("exit %d: %s", exitCode(err), &out)
	}
	for _, args := range [][]string{{"status"}, {"status", "a", "b"}} {
		if err := run(args, io.Discard, io.Discard); exitCode(err) != 2 {
			t.Fatal(args, err)
		}
	}
}
