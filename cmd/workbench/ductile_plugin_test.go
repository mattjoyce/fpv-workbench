package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDuctilePluginHashAndUnknownCommand(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cache := filepath.Join(dir, "cache")
	sidecars := filepath.Join(dir, "sha256")
	ev := filepath.Join(data, "flights", "2026-12-30-plugin", "evidence", "video", "clip.mov")
	if err := os.MkdirAll(filepath.Dir(ev), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ev, []byte("plugin test bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgText := "data_root: " + data + "\nanam_url: http://127.0.0.1:8807\ncache_dir: " + cache + "\nsha256_dir: " + sidecars + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}

	reqBody, _ := json.Marshal(ductileRequest{
		Protocol: 2,
		JobID:    "job-hash-1",
		Command:  "hash",
		Config:   map[string]any{"config_path": cfgPath},
		Payload:  map[string]any{"session": "2026-12-30-plugin", "verify": false},
	})
	var out bytes.Buffer
	if err := ductilePluginCommand(context.Background(), bytes.NewReader(reqBody), &out); err != nil {
		t.Fatalf("ductilePluginCommand: %v", err)
	}
	var resp ductileResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v (%s)", err, out.String())
	}
	if resp.Status != "ok" || !strings.Contains(resp.Result, "1 hashed") {
		t.Fatalf("unexpected hash response: %+v", resp)
	}

	// Unknown command returns structured protocol error.
	badReq, _ := json.Marshal(ductileRequest{Protocol: 2, JobID: "job-bad", Command: "nope"})
	out.Reset()
	if err := ductilePluginCommand(context.Background(), bytes.NewReader(badReq), &out); err != nil {
		t.Fatalf("bad command write: %v", err)
	}
	resp = ductileResponse{}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}
	if resp.Status != "error" || !strings.Contains(resp.Error, "unsupported command") {
		t.Fatalf("unexpected error response: %+v", resp)
	}
}
