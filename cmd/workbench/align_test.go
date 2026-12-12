package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAlignNeedsASession(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"align"}, &out, &errOut)
	if code := exitCode(err); code != 2 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q: %v", code, out.String(), err)
	}
	if code := exitCode(run([]string{"align", "a", "b"}, &out, &errOut)); code != 2 {
		t.Fatalf("two sessions exited %d", code)
	}
}

func TestAlignReportsABadConfigAsJSON(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"align", "2026-01-02-site", "--config", filepath.Join(t.TempDir(), "no-such.yaml")}, &out, &errOut)
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit %d: %v", code, err)
	}
	var report struct {
		Schema  string `json:"schema"`
		Session string `json:"session"`
		Error   string `json:"error"`
		OK      bool   `json:"ok"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if report.Schema != "workbench.align/1" || report.Session != "2026-01-02-site" || report.Error == "" || report.OK {
		t.Fatalf("%+v", report)
	}
}

func TestAlignExitsWith3WhenTheDataRootIsGone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + filepath.Join(dir, "gone") + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := run([]string{"align", "2026-01-02-site", "--config", cfg}, &out, &errOut)
	if code := exitCode(err); code != 3 {
		t.Fatalf("exit %d: %v\n%s", code, err, errOut.String())
	}
	var report struct{ Error string }
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Error == "" {
		t.Fatalf("%v: %s", err, out.String())
	}
}
