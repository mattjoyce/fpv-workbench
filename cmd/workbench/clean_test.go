package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

func TestCleanRefusesOutputUnderDataRoot(t *testing.T) {
	// commandMachine changes the process environment.
	path := commandMachine(t)
	data := filepath.Join(filepath.Dir(path), "data")
	input := filepath.Join(data, "flights", "2026-01-02-site", "evidence", "clip.mov")
	writeFixture(t, input, "invented clip")
	for _, out := range []string{
		filepath.Join(data, "cleaned.mp4"),
		filepath.Join(data, "new-dir", "cleaned.mp4"),
		input,
	} {
		var stdout bytes.Buffer
		err := run([]string{"clean", "-in", input, "-out", out, "--config", path}, &stdout, io.Discard)
		if !errors.Is(err, clean.ErrOutputRefused) {
			t.Fatalf("out %s: %v", out, err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("refused output printed %q", stdout.String())
		}
	}
	if _, err := os.Stat(filepath.Join(data, "new-dir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused output created a directory: %v", err)
	}
	if body, err := os.ReadFile(input); err != nil || string(body) != "invented clip" {
		t.Fatalf("source changed: %q %v", body, err)
	}
}

func TestCleanRequiresInputAndOutput(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"clean"}, {"clean", "-in", "a.mov"}, {"clean", "-out", "b.mp4"}, {"clean", "-in", "a", "-out", "b", "extra"}} {
		if err := run(args, io.Discard, io.Discard); exitCode(err) != 2 {
			t.Fatalf("%v: exit %d: %v", args, exitCode(err), err)
		}
	}
}

func TestCleanListProfilesAndSessionMode(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cache := filepath.Join(dir, "cache")
	profiles := filepath.Join(dir, "profiles")
	token := filepath.Join(dir, "reader.token")
	writeFixture(t, token, "tok\n")
	if err := os.MkdirAll(profiles, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profiles, "dawn.json"), []byte(`{"id":"dawn","label":"Dawn Warm","grade":{"gamma":1.15,"saturation":1.2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rel := "flights/2026-01-02-site/evidence/clip.mov"
	clipPath := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(clipPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=128x96:rate=30:duration=0.3",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", clipPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}
	b, err := os.ReadFile(clipPath)
	if err != nil {
		t.Fatal(err)
	}
	clipSHA := fmt.Sprintf("%x", sha256.Sum256(b))
	cfgPath := filepath.Join(dir, "config.yaml")
	writeFixture(t, cfgPath, fmt.Sprintf("data_root: %s\nanam_url: http://127.0.0.1:1\ntoken_file: %s\ncache_dir: %s\nprofiles_dir: %s\nffmpeg: %s\nffprobe: %s\n",
		data, token, cache, profiles, ffmpeg, ffprobe))

	// 1. --list-profiles lists built-ins + custom dawn profile.
	var listOut bytes.Buffer
	if err := run([]string{"clean", "--list-profiles", "--config", cfgPath}, &listOut, io.Discard); err != nil {
		t.Fatalf("list-profiles: %v", err)
	}
	if !strings.Contains(listOut.String(), `"dawn"`) || !strings.Contains(listOut.String(), `"natural"`) {
		t.Fatalf("unexpected profiles list: %s", listOut.String())
	}

	// 2. Session mode cleans into cache, and second run is cached.
	reader := fakeSessionReader{snap: session.NewSnapshot("session:2026-01-02-site", 1, []session.Fact{{
		Type:    typeRecording,
		Payload: fmt.Sprintf(`{"id":"rec:aaaaaaaaaaaa","at":"2026-01-02T10:00:00+11:00","path":%q,"sha256":%q,"kind":"dvr","duration_s":0.3}`, rel, clipSHA),
	}})}
	var out1, err1 bytes.Buffer
	if err := cleanWith(context.Background(), []string{"2026-01-02-site", "--profile", "dawn", "--config", cfgPath}, &out1, &err1, reader); err != nil {
		t.Fatalf("clean session 1: %v (stderr: %s)", err, err1.String())
	}
	if !strings.Contains(out1.String(), "made (profile=dawn") {
		t.Fatalf("run 1 stdout = %q", out1.String())
	}
	var out2, err2 bytes.Buffer
	if err := cleanWith(context.Background(), []string{"2026-01-02-site", "--profile", "dawn", "--config", cfgPath}, &out2, &err2, reader); err != nil {
		t.Fatalf("clean session 2: %v (stderr: %s)", err, err2.String())
	}
	if !strings.Contains(out2.String(), "cached (profile=dawn") {
		t.Fatalf("run 2 stdout = %q", out2.String())
	}
}

type fakeSessionReader struct{ snap session.Snapshot }

func (f fakeSessionReader) ReadSnapshot(context.Context, string) (session.Snapshot, error) {
	return f.snap, nil
}
