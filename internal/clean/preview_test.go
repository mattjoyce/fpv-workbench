package clean

import (
	"bytes"
	"context"
	"image/jpeg"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestPreviewFrameAndClip(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "sample.mp4")
	cmd := exec.Command(ffmpeg, "-y", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=30:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test clip: %v (%s)", err, out)
	}

	tools := video.Tools{FFmpeg: ffmpeg, FFprobe: ffprobe}
	cache := NewPreviewCache()
	p, err := ResolveProfile("punchy", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := p.ToConfig("x264", 2, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	fp, err := PreviewFrame(context.Background(), tools, src, 1.0, nil, cfg, cache)
	if err != nil {
		t.Fatalf("PreviewFrame: %v", err)
	}
	if fp.Width != 160 || fp.Height != 120 || fp.Frames < 1 {
		t.Fatalf("unexpected preview geometry: %+v", fp)
	}
	if _, err := jpeg.Decode(bytes.NewReader(fp.BeforeJPEG)); err != nil {
		t.Fatalf("decode BeforeJPEG: %v", err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(fp.AfterJPEG)); err != nil {
		t.Fatalf("decode AfterJPEG: %v", err)
	}
	if bytes.Equal(fp.BeforeJPEG, fp.AfterJPEG) {
		t.Fatal("expected punchy grade to alter frame bytes")
	}

	// Second frame preview reuses PreviewCache without error.
	if _, err := PreviewFrame(context.Background(), tools, src, 1.2, nil, cfg, cache); err != nil {
		t.Fatalf("second PreviewFrame: %v", err)
	}

	// Short clip preview writes a valid MP4.
	cfg.StartS = 0.2
	cfg.DurationS = 0.8
	outMP4 := filepath.Join(dir, "preview.mp4")
	rep, err := PreviewClip(context.Background(), tools, src, outMP4, nil, cfg, cache)
	if err != nil {
		t.Fatalf("PreviewClip: %v", err)
	}
	if rep.Frames < 15 || rep.OutputBytes == 0 {
		t.Fatalf("unexpected preview clip report: %+v", rep)
	}
}
