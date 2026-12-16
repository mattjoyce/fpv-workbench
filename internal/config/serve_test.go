package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServeDefaultsAndRefreshValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("data_root: data\nanam_url: http://anam.invalid\ncache_dir: cache\ntoken_file: dummy.token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddress != "tailnet:8810" || cfg.AnamRefresh != 20*time.Second {
		t.Fatalf("defaults %s %s", cfg.ListenAddress, cfg.AnamRefresh)
	}
	for _, value := range []string{"0s", "-1s", "bad"} {
		if _, err := Load(path, map[string]string{"anam_refresh": value}); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
	cfg, err = Load(path, map[string]string{"anam_refresh": "2s", "listen_address": "tailnet:8811"})
	if err != nil || cfg.AnamRefresh != 2*time.Second || cfg.ListenAddress != "tailnet:8811" {
		t.Fatalf("override %v %v", cfg, err)
	}
}
