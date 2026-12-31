package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSHA256DirAndQueueConfig(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cache := filepath.Join(dir, "cache")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	base := "data_root: " + data + "\nanam_url: http://127.0.0.1:8807\ncache_dir: " + cache + "\n"

	// Valid relative paths and queue_url with trailing slash trimmed.
	extra := "sha256_dir: sidecars/sha256\nqueue_url: http://127.0.0.1:8081/\nqueue_token_file: ductile/api.token\n"
	if err := os.WriteFile(cfgPath, []byte(base+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join(dir, "sidecars", "sha256"); cfg.SHA256Dir != want {
		t.Fatalf("SHA256Dir = %q, want %q", cfg.SHA256Dir, want)
	}
	if cfg.QueueURL != "http://127.0.0.1:8081" {
		t.Fatalf("QueueURL = %q, want trimmed URL", cfg.QueueURL)
	}
	if want := filepath.Join(dir, "ductile", "api.token"); cfg.QueueTokenFile != want {
		t.Fatalf("QueueTokenFile = %q, want %q", cfg.QueueTokenFile, want)
	}

	// sha256_dir inside data_root is refused.
	inside := filepath.Join(data, "sha256")
	if err := os.WriteFile(cfgPath, []byte(base+"sha256_dir: "+inside+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath, nil); err == nil || !strings.Contains(err.Error(), "sha256_dir") {
		t.Fatalf("expected sha256_dir containment error, got %v", err)
	}

	// queue_url carrying credentials is rejected and redacted.
	if err := os.WriteFile(cfgPath, []byte(base+"queue_url: http://user:topsecret@127.0.0.1:8081\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath, nil); err == nil {
		t.Fatal("expected schema error for queue_url with credentials")
	} else if strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("queue_url secret leaked in error: %v", err)
	}
}
