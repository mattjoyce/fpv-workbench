//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// A signal stops the ffmpeg that is running, as it does for the other commands,
// and the command exits 3 without waiting for the job to finish.
func TestRemuxStopsTheRunningToolOnCancel(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("a clip")
	if err := os.WriteFile(filepath.Join(data, "a.mov"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	pid := filepath.Join(dir, "pid")
	tool := filepath.Join(dir, "slow-ffmpeg")
	script := "#!/bin/sh\nif [ \"$1\" = -version ]; then echo 'ffmpeg version invented'; exit 0; fi\necho $$ > '" + pid + "'\nexec sleep 60\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil { //nolint:gosec,nolintlint // Executable test script in a temporary directory.
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	conf := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\nffmpeg: " + tool + "\n"
	if err := os.WriteFile(cfg, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	reader := &fakeAnam{facts: []session.Fact{
		{Type: "activity.session", Payload: `{"id":"session:s"}`},
		recording("rec:aaaaaaaaaaaa", "a.mov", fmt.Sprintf("%x", sha256.Sum256(body))),
		recording("rec:bbbbbbbbbbbb", "a.mov", fmt.Sprintf("%x", sha256.Sum256(body))),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var out, errOut bytes.Buffer
	go func() { done <- remuxWith(ctx, []string{"s", "--config", cfg}, &out, &errOut, reader) }()
	var started int
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(pid); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				started = n
				break
			}
		}
	}
	if started == 0 {
		t.Fatal("the tool never started")
	}
	cancel()
	select {
	case err := <-done:
		if exitCode(err) != 3 {
			t.Fatalf("exit %d: %v", exitCode(err), err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the command did not stop")
	}
	if err := syscall.Kill(started, 0); err == nil {
		t.Fatalf("ffmpeg %d is still running", started)
	}
	if strings.Contains(out.String(), "made") {
		t.Fatalf("a stopped clip was reported made:\n%s", out.String())
	}
	// An interrupted clip is stopped, not failed, and the next is not tried.
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "stopped") || !strings.Contains(lines[0], "interrupted") || strings.Contains(out.String(), "failed") {
		t.Fatalf("an interrupted clip:\n%s", out.String())
	}
}
