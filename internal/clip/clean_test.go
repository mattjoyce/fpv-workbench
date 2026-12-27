package clip

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestCleanKeyAndGyroDigest(t *testing.T) {
	t.Parallel()
	if got := GyroDigest(nil); got != "none" {
		t.Fatalf("empty gyro digest = %q", got)
	}
	a := GyroDigest([]GyroRef{{SHA256: "aaa", LogIndex: 1, OffsetMs: 500}, {SHA256: "bbb", LogIndex: 2, OffsetMs: 1000}})
	b := GyroDigest([]GyroRef{{SHA256: "bbb", LogIndex: 2, OffsetMs: 1000}, {SHA256: "aaa", LogIndex: 1, OffsetMs: 500}})
	if a != b || len(a) != 64 {
		t.Fatalf("order-dependent or malformed gyro digest: %q vs %q", a, b)
	}
	k, err := CleanKey(strings.Repeat("a", 64), "ffmpeg-7", "x264", "natural", strings.Repeat("b", 64), a)
	if err != nil {
		t.Fatalf("CleanKey: %v", err)
	}
	if k.Job != CleanJob || k.Tools["profile"] != "natural" || k.Tools["gyro"] != a {
		t.Fatalf("unexpected key: %+v", k)
	}
}

func TestRealCleanCachesAndSkipsSecondRun(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}
	r := newRig(t)
	src := filepath.Join(r.root, "clip.mov")
	cmd := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=128x96:rate=30:duration=0.3",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=32000:duration=0.3",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "pcm_s16le", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	c := Clip{ID: "rec:aaaaaaaaaaaa", Path: "clip.mov", SHA256: fmt.Sprintf("%x", sha256.Sum256(b))}
	path, ver, err := video.Version(context.Background(), ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := clean.ResolveProfile("natural", "")
	if err != nil {
		t.Fatal(err)
	}
	var gotReport clean.Report
	job, err := Clean(CleanSpec{
		Tools:         video.Tools{FFmpeg: path, FFprobe: ffprobe},
		FFmpegVersion: ver,
		Profile:       prof,
		Encoder:       "x264",
		Workers:       2,
		Timeout:       time.Minute,
		OnReport:      func(_ Clip, rep clean.Report) { gotReport = rep },
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.maker.Fill(context.Background(), []Clip{c}, job, nil)
	if err != nil || len(res) != 1 || res[0].Status != Made || gotReport.Frames == 0 {
		t.Fatalf("first fill: %+v %v report=%+v", res, err, gotReport)
	}
	// Second fill must be a cache hit without touching the queue.
	callsBefore := r.queue.calls.Load()
	res2, err := r.maker.Fill(context.Background(), []Clip{c}, job, nil)
	if err != nil || len(res2) != 1 || res2[0].Status != Cached || r.queue.calls.Load() != callsBefore {
		t.Fatalf("second fill: %+v %v calls=%d/%d", res2, err, r.queue.calls.Load(), callsBefore)
	}
	entries, err := r.maker.Store.ListJob(CleanJob)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Tools["profile"] != "natural" {
		t.Fatalf("ListJob: %+v %v", entries, err)
	}
}
