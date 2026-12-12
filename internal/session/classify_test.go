//go:build darwin || linux

package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A filesystem failure is the machine's; a path that is not there, or a folder
// that is not valid evidence, is the input's.
func TestClassifySeparatesFilesystemFailures(t *testing.T) {
	t.Parallel()
	path := func(errno syscall.Errno) error {
		return fmt.Errorf("reading: %w", &fs.PathError{Op: "readdirent", Path: "flights/x/evidence", Err: errno})
	}
	for _, tc := range []struct {
		err        error
		unreadable bool
	}{
		{path(syscall.EIO), true},
		{path(syscall.ESTALE), true},
		{path(syscall.EACCES), true},
		{path(syscall.ENOENT), false},
		{path(syscall.ENOTDIR), false},
		{errors.New("expected a session folder name"), false},
		{errors.Join(path(syscall.EIO), errors.New("close")), true},
	} {
		got := classify(tc.err)
		if errors.Is(got, ErrUnreadable) != tc.unreadable || got.Error() != tc.err.Error() || !errors.Is(got, tc.err) {
			t.Errorf("%v: %v, unreadable %v", tc.err, got, errors.Is(got, ErrUnreadable))
		}
	}
	if classify(nil) != nil {
		t.Fatal("nil became an error")
	}
}

// A folder the process may not list is a filesystem failure, found after the
// session folder itself opened.
func TestReadFolderNamesAnUnreadableFolder(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "flights", "2026-01-02-test", "evidence", "blackbox")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := ReadFolder(root, "2026-01-02-test"); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("%v", err)
	}
	if _, err := ReadFolder(root, "2026-01-03-absent"); err == nil || errors.Is(err, ErrUnreadable) {
		t.Fatalf("a missing session is unreadable: %v", err)
	}
}
