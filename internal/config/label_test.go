package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The label a blackbox fact names its decoder by is printable text of at most 64
// bytes, and the config refuses any other (third round, S2).
func TestTheDecoderLabelHasAShape(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	load := func(label string) error {
		body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\nblackbox_decode_label: " + label + "\n"
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path, nil)
		return err
	}
	if err := load(`"blackbox-tools 49e18ca"`); err != nil {
		t.Fatal(err)
	}
	if err := load(`"` + strings.Repeat("x", 64) + `"`); err != nil {
		t.Fatal(err)
	}
	for name, label := range map[string]string{"too long": `"` + strings.Repeat("x", 65) + `"`, "a control character": `"a\tb"`, "a newline": `"a\nb"`} {
		if err := load(label); err == nil || !strings.Contains(err.Error(), "blackbox_decode_label") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
