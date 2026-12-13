package writer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const rel = "2026-12-12/workbench-2026-12-12-peace-park-fpv-analysis.jsonl"

func TestAnAllowedPathIsWrittenWholeAndLeavesNoTempFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := w.Write(rel, []byte("// header\n{\"a\":1}\n"))
	if err != nil || out != Written {
		t.Fatal(out, err)
	}
	got, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil || string(got) != "// header\n{\"a\":1}\n" {
		t.Fatal(string(got), err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "2026-12-12"))
	if len(entries) != 1 {
		t.Fatal("a temp file was left:", entries)
	}
}

func TestUnchangedBytesAreNotWrittenAgain(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w, _ := New(root)
	if _, err := w.Write(rel, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, rel)
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}
	out, err := w.Write(rel, []byte("x\n"))
	if err != nil || out != Unchanged {
		t.Fatal(out, err)
	}
	if info, _ := os.Stat(target); !info.ModTime().Equal(old) {
		t.Fatal("the file was touched though its bytes were the same")
	}
	if out, err := w.Write(rel, []byte("y\n")); err != nil || out != Written {
		t.Fatal(out, err)
	}
	if got, _ := os.ReadFile(target); string(got) != "y\n" {
		t.Fatal(string(got))
	}
}

func TestPathsOutsideTheAllowListAreRefused(t *testing.T) {
	t.Parallel()
	w, _ := New(t.TempDir())
	for _, bad := range []string{
		"", "/abs/x.jsonl", "../2026-12-12/workbench-2026-12-12-a-b.jsonl",
		"2026-12-12/../2026-12-12/workbench-2026-12-12-a-b.jsonl",
		"evidence/2026-12-12/workbench-2026-12-12-a-b.jsonl",
		"2026-12-12/evidence/workbench-2026-12-12-a-b.jsonl",
		"flights/x/evidence/blackbox/btfl_001.bbl",
		"2026-12-12/analysis.jsonl",              // another producer's name
		"2026-12-12/workbench-2026-12-12-.jsonl", // nothing after the date
		"2026-12-13/workbench-2026-12-12-a-b.jsonl",
		"2026-12-12/workbench-2026-12-12-a-b.jsonl.bak",
		"workbench-2026-12-12-a-b.jsonl",
		"2026-12-12/sub/workbench-2026-12-12-a-b.jsonl",
		"2026-12-12/.workbench-2026-12-12-a-b.jsonl.tmp-1-2",
	} {
		if _, err := w.Write(bad, []byte("x\n")); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestAnEmptyFileOrPartialLineIsRefused(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w, _ := New(root)
	for _, bad := range [][]byte{nil, {}, []byte("\n"), []byte("  \n\n"), []byte("no newline")} {
		if _, err := w.Write(rel, bad); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "2026-12-12")); err == nil {
		t.Fatal("a refused write made a folder")
	}
}

func TestASymlinkOnTheWayIsRefused(t *testing.T) {
	t.Parallel()
	root, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(root, "2026-12-12")); err != nil {
		t.Skip(err)
	}
	w, _ := New(root)
	if _, err := w.Write(rel, []byte("x\n")); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatal("wrote through the symlink")
	}
	// The target itself a symlink.
	root2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(root2, "2026-12-12"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "victim"), filepath.Join(root2, rel)); err != nil {
		t.Skip(err)
	}
	w2, _ := New(root2)
	if _, err := w2.Write(rel, []byte("x\n")); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "victim")); err == nil {
		t.Fatal("wrote through a symlink target")
	}
}

func TestTheRootMayBeReachedThroughASymlink(t *testing.T) {
	t.Parallel()
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	w, err := New(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(rel, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyThisTargetsStaleTempFilesAreSwept(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "2026-12-12")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, ".workbench-2026-12-12-peace-park-fpv-analysis.jsonl.tmp-1-abc")
	other := filepath.Join(dir, ".workbench-2026-12-12-peace-park-fpv-records.jsonl.tmp-1-abc")
	stranger := filepath.Join(dir, "analysis.jsonl")
	for _, p := range []string{mine, other, stranger} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w, _ := New(root)
	if _, err := w.Write(rel, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); err == nil {
		t.Error("its own stale temp file stayed")
	}
	for _, p := range []string{other, stranger} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
}

func TestATargetThatIsNotAFolderIsRefused(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(f); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	if _, err := New(""); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	if _, err := New(filepath.Join(t.TempDir(), "none")); err == nil || strings.Contains(err.Error(), "refused") {
		t.Fatal(err)
	}
}

func TestATargetRootUnderEvidenceIsRefused(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "flights", "2026-12-12-x", "Evidence", "blackbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
}
