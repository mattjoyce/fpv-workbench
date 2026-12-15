package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestExplainNeedsOneId(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := exitCode(run([]string{"explain"}, &out, &errOut)); code != 2 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
	if code := exitCode(run([]string{"explain", "event:a", "event:b"}, &out, &errOut)); code != 2 {
		t.Fatalf("two ids exited %d", code)
	}
}

func TestExplainReportsABadConfigAsOneJSONDocument(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	err := run([]string{"explain", "event:2026-01-02-aabbccddeeff-5", "--config", filepath.Join(t.TempDir(), "no-such.yaml")}, &out, &errOut)
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit %d: %v", code, err)
	}
	var report struct {
		Schema, ID, Error string
		OK                bool
		Why               []string
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if report.Schema != "workbench.explain/1" || report.ID != "event:2026-01-02-aabbccddeeff-5" || report.Error == "" || report.OK || report.Why == nil {
		t.Fatalf("%+v", report)
	}
}

// explain reads what Anam holds, so with Anam down it says so and exits 3; an id
// that is no kind of id is the caller's mistake and exits 2.
func TestExplainWithAnamDownExits3AndABadIdExits2(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := filepath.Join(dir, "reader.token")
	if err := os.WriteFile(token, []byte("invented-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o750); err != nil {
		t.Fatal(err)
	}
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ntoken_file: " + token + "\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"event:2026-01-02-aabbccddeeff-5": 3, "flight:2026-01-02-pack-1": 3, "bblog:aabbccddeeff/1": 2, "nonsense": 2} {
		var out, errOut bytes.Buffer
		err := run([]string{"explain", id, "--config", cfg}, &out, &errOut)
		if code := exitCode(err); code != want {
			t.Errorf("%s: exit %d, want %d: %v", id, code, want, err)
		}
		var report struct {
			Error string
			OK    bool
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.OK || report.Error == "" {
			t.Errorf("%s: %v %s", id, err, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "cache")); err == nil {
		t.Error("explain made the cache directory")
	}
}
