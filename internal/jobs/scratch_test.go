package jobs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScratchDiscardsPreviousJob(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old := filepath.Join(root, "tmp", "leftover")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "partial"), []byte("incomplete"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := Scratch(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old scratch %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("new scratch %v %v", entries, err)
	}
}
