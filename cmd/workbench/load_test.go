//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

// A config that will not load is exit 2, and one that does not answer is a
// dependency down, exit 3, for every command that loads it and writes a report.
// A named pipe with no writer blocks the read of the file, as a dead mount
// would, until the config's deadline.
func TestConfigLoadFailuresExitByTheirKind(t *testing.T) {
	t.Parallel()
	pipe := filepath.Join(t.TempDir(), "config.yaml")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	t.Cleanup(func() { // let the abandoned reads finish
		for range 3 {
			if f, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
		}
	})
	missing := filepath.Join(t.TempDir(), "no-such.yaml")
	for _, command := range []string{"extract", "align", "status"} {
		for cfg, want := range map[string]int{missing: 2, pipe: 3} {
			t.Run(command+"/"+filepath.Base(cfg), func(t *testing.T) {
				t.Parallel()
				var out, errOut bytes.Buffer
				start := time.Now()
				args := []string{command, "2026-01-02-site", "--config", cfg}
				if command == "status" {
					args = append(args, "--json")
				}
				err := run(args, &out, &errOut)
				if code := exitCode(err); code != want {
					t.Fatalf("exit %d, want %d: %v", code, want, err)
				}
				if time.Since(start) > 20*time.Second {
					t.Fatalf("waited %s", time.Since(start))
				}
				var report struct{ Error string }
				if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Error == "" {
					t.Fatalf("%v: %s", err, out.String())
				}
			})
		}
	}
}

// A cache not proved to lie outside the data root is a dependency down too, as
// the commands classify it.
func TestAnUnprovenCacheIsADependency(t *testing.T) {
	t.Parallel()
	err := &config.UnprovenCacheError{Err: fmt.Errorf("data root: %w", syscall.EIO)}
	if code := exitCode(fmt.Errorf("loading: %w", err)); code != 3 {
		t.Fatalf("exit %d", code)
	}
}
