package clean

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOutputRefusesDataRootAndAliases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "data")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(root, "source.mov")
	if err := os.WriteFile(input, []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	fileAlias := filepath.Join(dir, "outside.mp4")
	if err := os.Symlink(input, fileAlias); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{root, filepath.Join(root, "new", "out.mp4"), filepath.Join(alias, "new", "out.mp4"), fileAlias} {
		if _, err := safeOutput(root, input, out); !errors.Is(err, ErrOutputRefused) {
			t.Fatalf("accepted %s: %v", out, err)
		}
	}
	// Hard links cannot turn an explicitly selected source into its own output.
	hard := filepath.Join(dir, "hard.mp4")
	if err := os.Link(input, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := safeOutput(root, input, hard); !errors.Is(err, ErrOutputRefused) {
		t.Fatalf("hard link accepted: %v", err)
	}
	if _, err := safeOutput(root, input, filepath.Join(dir, "data-copy", "out.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused output created a directory: %v", err)
	}
}

func TestOutputRefusesMissingRootAndInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "missing-data")
	if _, err := safeOutput(root, "input.mov", filepath.Join(root, "a.mp4")); !errors.Is(err, ErrOutputRefused) {
		t.Fatal(err)
	}
	if _, err := safeOutput(root, filepath.Join(dir, "same"), filepath.Join(dir, "same")); !errors.Is(err, ErrOutputRefused) {
		t.Fatal(err)
	}
	if _, err := safeOutput("", "input.mov", filepath.Join(dir, "out.mp4")); err == nil {
		t.Fatal("missing root accepted")
	}
}
