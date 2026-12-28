package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanEncoderConfig(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cacheDir := filepath.Join(dir, "cache")
	tokenFile := filepath.Join(dir, "reader.token")
	for _, d := range []string{dataDir, cacheDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(tokenFile, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := "data_root: " + dataDir + "\nanam_url: http://127.0.0.1:8807\ntoken_file: " + tokenFile + "\ncache_dir: " + cacheDir + "\n"
	cfgPath := filepath.Join(dir, "config.yaml")

	// Default is x264.
	if err := os.WriteFile(cfgPath, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if c.CleanEncoder != "" {
		t.Fatalf("default CleanEncoder = %q, want empty", c.CleanEncoder)
	}

	// Explicit nvenc is accepted.
	if err := os.WriteFile(cfgPath, []byte(base+"clean_encoder: nvenc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(cfgPath, nil)
	if err != nil {
		t.Fatalf("Load nvenc: %v", err)
	}
	if c.CleanEncoder != "nvenc" {
		t.Fatalf("CleanEncoder = %q, want nvenc", c.CleanEncoder)
	}

	// Unknown encoder is rejected by schema.
	if err := os.WriteFile(cfgPath, []byte(base+"clean_encoder: av1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath, nil); err == nil {
		t.Fatal("expected schema error for invalid clean_encoder")
	}
}
