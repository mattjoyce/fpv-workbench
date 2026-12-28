package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJobsTokenFileOptionalAndResolved(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cache := filepath.Join(dir, "cache")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	base := "data_root: " + data + "\nanam_url: http://127.0.0.1:8807\ncache_dir: " + cache + "\n"

	// Omitted: JobsTokenFile stays empty.
	if err := os.WriteFile(cfgPath, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load without jobs_token_file: %v", err)
	}
	if cfg.JobsTokenFile != "" {
		t.Fatalf("JobsTokenFile = %q, want empty", cfg.JobsTokenFile)
	}

	// Relative path in config resolves against the config file directory.
	if err := os.WriteFile(cfgPath, []byte(base+"jobs_token_file: secrets/jobs.token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load with relative jobs_token_file: %v", err)
	}
	want := filepath.Join(dir, "secrets", "jobs.token")
	if cfg.JobsTokenFile != want {
		t.Fatalf("JobsTokenFile = %q, want %q", cfg.JobsTokenFile, want)
	}

	// Environment override wins over config file.
	override := filepath.Join(dir, "env.token")
	t.Setenv("FPV_WORKBENCH_JOBS_TOKEN_FILE", override)
	cfg, err = Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load with env jobs_token_file: %v", err)
	}
	if cfg.JobsTokenFile != override {
		t.Fatalf("JobsTokenFile = %q, want %q", cfg.JobsTokenFile, override)
	}
}
