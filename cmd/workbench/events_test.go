package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEventsNeedsOneSession(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := exitCode(run([]string{"events"}, &out, &errOut)); code != 2 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
	if code := exitCode(run([]string{"events", "a", "b"}, &out, &errOut)); code != 2 {
		t.Fatalf("two sessions exited %d", code)
	}
}

func TestEventsReportsABadConfigAsOneJSONDocument(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"events", "2026-01-02-site", "--config", filepath.Join(t.TempDir(), "no-such.yaml")}, &out, &errOut)
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit %d: %v", code, err)
	}
	var report struct {
		Schema, Session, Error string
		OK                     bool
		Events                 []any
		Mappings               []any
		Skipped                []any
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if report.Schema != "workbench.events/1" || report.Session != "2026-01-02-site" || report.Error == "" || report.OK || report.Events == nil || report.Mappings == nil || report.Skipped == nil {
		t.Fatalf("%+v", report)
	}
}

// With Anam down there is no live definition to check the kinds against, so
// nothing is reported and the exit is 3.
func TestEventsWithAnamDownReportsNothingAndExits3(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := filepath.Join(dir, "reader.token")
	if err := os.WriteFile(token, []byte("invented-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights", "2026-01-02-site"), 0o750); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ntoken_file: " + token + "\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := run([]string{"events", "2026-01-02-site", "--config", cfg}, &out, &errOut)
	if code := exitCode(err); code != 3 {
		t.Fatalf("exit %d: %v\n%s", code, err, errOut.String())
	}
	var report struct {
		Error  string
		OK     bool
		Events []any
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if report.OK || report.Error == "" || len(report.Events) != 0 {
		t.Fatalf("%+v", report)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache")); err == nil {
		t.Error("events made the cache directory")
	}
}
