//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

// TestMain lets a test run the real main in a child process: with
// WORKBENCH_AS_MAIN set, the test binary behaves as the workbench command.
func TestMain(m *testing.M) {
	if args := os.Getenv("WORKBENCH_AS_MAIN"); args != "" {
		os.Args = append([]string{"workbench"}, strings.Fields(args)...)
		main()
		return
	}
	os.Exit(m.Run())
}

// A signal stops the workbench and the tool it started, and leaves nothing that
// would refuse the next job or count as the input's failure.
func TestInterruptStopsTheDecoderAndLeavesNothingBehind(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			root, cache := t.TempDir(), filepath.Join(t.TempDir(), "cache")
			ev := filepath.Join(root, "flights", "2026-01-02-test", "evidence", "blackbox")
			if err := os.MkdirAll(ev, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ev, "btfl_001.bbl"), []byte("a log"), 0o600); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(t.TempDir(), "decoder.pid")
			tool := fakedecoder.New(t, fakedecoder.Options{Mode: "hang", Marker: marker})
			cfg := filepath.Join(t.TempDir(), "config.yaml")
			body := fmt.Sprintf("data_root: %s\ncache_dir: %s\nanam_url: http://127.0.0.1:1\nlisten_address: 127.0.0.1:1\nblackbox_decode: %s\n", root, cache, tool)
			if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), "WORKBENCH_AS_MAIN=extract 2026-01-02-test --config "+cfg)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var pid int
			for range 500 {
				if b, err := os.ReadFile(marker); err == nil {
					if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			if pid == 0 {
				_ = cmd.Process.Kill()
				t.Fatalf("the decoder never started: %s", &stderr)
			}
			t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 3 {
					t.Fatalf("exit %v, want 3\n%s", err, &stderr)
				}
			case <-time.After(15 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("the workbench did not stop")
			}
			for range 100 {
				if syscall.Kill(pid, 0) != nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if syscall.Kill(pid, 0) == nil {
				t.Fatal("the decoder outlived the workbench")
			}
			var report struct {
				Error   string
				Results []struct{ Status, Reason string }
			}
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Results) != 1 || report.Results[0].Status != "skipped" || report.Results[0].Reason != "interrupted" {
				t.Fatalf("report %v\n%s", err, &stdout)
			}
			err := filepath.WalkDir(cache, func(p string, d fs.DirEntry, err error) error {
				if err == nil && (strings.Contains(d.Name(), ".tmp-") || d.Name() == "heavy.wedged" || d.Name() == "manifest.json" || d.Name() == "output") {
					return fmt.Errorf("left behind: %s", p)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
