//go:build darwin || linux

package config

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A named pipe with no writer blocks open(2), as a dead mount would.
func TestHungConfigFileIsReportedNotWaitedFor(t *testing.T) {
	shortDeadline(t)
	pipe := filepath.Join(t.TempDir(), "config.yaml")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	t.Cleanup(func() { // let the abandoned reader finish
		if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			_ = f.Close()
		}
	})
	t.Setenv("PATH", t.TempDir())
	start := time.Now()
	r := Check(pipe, nil, "test")
	if time.Since(start) > 3*time.Second {
		t.Fatalf("check waited %s", time.Since(start))
	}
	if r.OK || r.ExitCode() != 3 || r.Error == "" || r.Checks[0].OK {
		t.Fatalf("%+v", r)
	}
	if _, err := Load(pipe, nil); !errors.Is(err, ErrNotAnswering) {
		t.Fatal(err)
	}
}
