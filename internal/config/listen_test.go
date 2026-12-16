package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// config check passed "tailnet" with no port, and serve then failed at start
// on the ThinkPad (2026-12-17). The config refuses an address serve cannot use.
func TestTheListenAddressHasAHostAndPort(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	load := func(address string) error {
		body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: " + address + "\n"
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path, nil)
		return err
	}
	for _, ok := range []string{"tailnet:8810", "127.0.0.1:8810", `"[::1]:8810"`} {
		if err := load(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"tailnet", "127.0.0.1", ":8810", "tailnet:http", "tailnet:0", "tailnet:65536"} {
		if err := load(bad); err == nil || !strings.Contains(err.Error(), "listen_address") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
