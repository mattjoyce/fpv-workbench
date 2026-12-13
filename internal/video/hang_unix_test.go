//go:build darwin || linux

package video

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hangingFFmpeg is a program that starts a child, writes the child's pid to
// marker and waits, as an ffmpeg that has stopped answering would.
func hangingFFmpeg(t *testing.T, marker string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\nsleep 300 &\necho $! > %q\nwait\n", marker)
	if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAHungFFmpegIsKilledWithItsChildrenWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	probe := tool(t, "ffprobe")
	clip := pan(t, tool(t, "ffmpeg"))
	marker := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Measure(ctx, Tools{FFmpeg: hangingFFmpeg(t, marker), FFprobe: probe}, clip)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "ffmpeg stopped") {
		t.Fatalf("error %v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
	raw, rerr := os.ReadFile(marker) //nolint:gosec,nolintlint // The test's own temp file.
	if rerr != nil {
		t.Fatalf("the child never started: %v", rerr)
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if perr != nil {
		t.Fatal(perr)
	}
	// The child belongs to the tool's group, which is killed whole.
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("the child %d is still running", pid)
	}
}

func TestFFmpegDecodesBitExactSoTwoBuildsGiveTheSameFrames(t *testing.T) {
	t.Parallel()
	probe := tool(t, "ffprobe")
	clip := pan(t, tool(t, "ffmpeg"))
	argsFile := filepath.Join(t.TempDir(), "args")
	p := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(p, []byte(fmt.Sprintf("#!/bin/sh\necho \"$@\" > %q\nexit 1\n", argsFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Measure(context.Background(), Tools{FFmpeg: p, FFprobe: probe}, clip); err == nil {
		t.Fatal("a failing ffmpeg gave a series")
	}
	raw, err := os.ReadFile(argsFile) //nolint:gosec,nolintlint // The test's own temp file.
	if err != nil || !strings.Contains(string(raw), "-flags +bitexact -i ") {
		t.Errorf("%v %q", err, raw)
	}
}
