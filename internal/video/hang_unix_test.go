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
	// The context ends when the hung ffmpeg says it has started, and not after a
	// time that ffprobe and a loaded machine could use up before it started.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(raw)) != "" { //nolint:gosec,nolintlint // The test's own temp file.
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, err := Measure(ctx, Tools{FFmpeg: hangingFFmpeg(t, marker), FFprobe: probe}, clip)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "ffmpeg stopped") {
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
