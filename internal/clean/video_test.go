package clean

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

func generatedClip(t *testing.T, format string) (config.Config, string) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	machine := config.Config{DataRoot: filepath.Join(dir, "data"), CacheDir: filepath.Join(dir, "cache"), FFmpeg: ffmpeg, FFprobe: ffprobe}
	if err := os.MkdirAll(machine.DataRoot, 0700); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(machine.DataRoot, "generated.mkv")
	cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=64x64:rate=30:duration=1", "-pix_fmt", format, "-c:v", "ffv1", input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test video: %v %s", err, out)
	}
	return machine, input
}

func TestCleanGeneratedVideo(t *testing.T) {
	t.Parallel()
	machine, input := generatedClip(t, "yuv420p")
	before, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "nested", "out.mp4")
	cfg := DefaultConfig()
	cfg.Workers, cfg.Grid, cfg.Grade = 2, 4, "natural"
	cfg.Timeout = 20 * time.Second
	r, err := Run(t.Context(), machine, input, output, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if r.Frames != 30 || r.OutputBytes <= 0 || r.Grade != "natural" || r.FPS != 30 {
		t.Fatalf("bad report: %+v", r)
	}
	m, err := probeVideo(t.Context(), machine.FFprobe, output)
	if err != nil || m.W != 64 || m.H != 64 || m.FPS != 30 {
		t.Fatalf("output metadata %+v: %v", m, err)
	}
	after, err := os.ReadFile(input)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("input changed: %v", err)
	}
}

func TestCleanFailurePreservesOutputAndReleasesSlot(t *testing.T) {
	t.Parallel()
	machine, input := generatedClip(t, "yuv420p")
	output := filepath.Join(t.TempDir(), "out.mp4")
	if err := os.WriteFile(output, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	machine.FFmpeg = filepath.Join(t.TempDir(), "missing-ffmpeg")
	cfg := DefaultConfig()
	cfg.Workers, cfg.OSDRestore = 2, false
	cfg.Timeout = time.Second
	if _, err := Run(t.Context(), machine, input, output, nil, cfg); err == nil {
		t.Fatal("missing tool succeeded")
	}
	b, err := os.ReadFile(output)
	if err != nil || string(b) != "keep" {
		t.Fatalf("lost existing output: %q %v", b, err)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(output), ".out.mp4.*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary output leaked: %v %v", matches, err)
	}
	store, err := jobs.Open(machine.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.WithHeavySlot(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestCleanCanceledContextStartsNoTools(t *testing.T) {
	t.Parallel()
	machine, input := generatedClip(t, "yuv420p")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg := DefaultConfig()
	_, err := Run(ctx, machine, input, filepath.Join(t.TempDir(), "out.mp4"), nil, cfg)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBitExactDecodeEffect(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"yuv420p", "yuv444p"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			machine, input := generatedClip(t, format)
			legacyArgs := []string{"-v", "error", "-i", input, "-f", "rawvideo", "-pix_fmt", "yuv420p", "-"}
			legacy, err := exec.CommandContext(t.Context(), machine.FFmpeg, legacyArgs...).Output()
			if err != nil {
				t.Fatal(err)
			}
			exact, err := exec.CommandContext(t.Context(), machine.FFmpeg, buildDecodeArgs(input, clipRange{})...).Output()
			if err != nil {
				t.Fatal(err)
			}
			if len(exact) != 30*64*64*3/2 || len(exact) != len(legacy) {
				t.Fatalf("decoded lengths %d/%d", len(exact), len(legacy))
			}
			if !bytes.Equal(exact, legacy) {
				t.Fatal("generated decoded planes changed under bit-exact flags")
			}
			if !bytes.Equal(cleanFirstFrame(t, exact), cleanFirstFrame(t, legacy)) {
				t.Fatal("generated cleaner output changed under bit-exact flags")
			}

		})
	}
}

func cleanFirstFrame(t *testing.T, raw []byte) []byte {
	t.Helper()
	m := videoMeta{W: 64, H: 64, CW: 32, CH: 32, N: 4096, CN: 1024, FPS: 30}
	f := &frame{Y: append([]byte(nil), raw[:m.N]...), Cb: append([]byte(nil), raw[m.N:m.N+m.CN]...), Cr: append([]byte(nil), raw[m.N+m.CN:m.N+2*m.CN]...), OSD: make([]byte, m.N), NotchedY: make([]byte, m.N)}
	if err := analyzeAndNotch(f, m, nil); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Grid, cfg.Grade, cfg.OSDRestore = 4, "natural", false
	geom := newGridGeometry(m, cfg.Grid)
	pool := &sync.Pool{New: func() any {
		return &outBuf{Y: make([]byte, m.N), Cb: make([]byte, m.CN), Cr: make([]byte, m.CN), RawLuma: make([]float32, 16), RawChroma: make([]float32, 16)}
	}}
	out, _, _ := processFrame(newScratch(m), frameWindow{Cur: f, Nbrs5: [5]*frame{nil, nil, f, nil, nil}}, m, gyroTimeline{}, cfg, geom, nil, pool)
	if _, _, err := newTemporalAdaptiveBlender(m, geom).Step(0, f, out.Y, out.Cb, out.Cr, out.RawLuma, out.RawChroma); err != nil {
		t.Fatal(err)
	}
	spec, err := grade.Lookup(cfg.Grade)
	if err != nil {
		t.Fatal(err)
	}
	lut, err := spec.Compile()
	if err != nil {
		t.Fatal(err)
	}
	lut.ApplyScene(out.Y, out.Cb, out.Cr, m.W, m.H, make([]byte, m.N))
	newOSDCompositor(m, nil, false).Composite(f, out.Y, out.Cb, out.Cr, nil)
	return append(append(out.Y, out.Cb...), out.Cr...)
}

// When the encoder dies on its own, the writer's broken pipe cancels the
// pipeline. The error must still carry what ffmpeg said, or the cause is lost.
func TestEncoderFailureReportsFFmpegStderr(t *testing.T) {
	t.Parallel()
	machine, input := generatedClip(t, "yuv420p")
	out, err := exec.CommandContext(t.Context(), machine.FFmpeg, "-hide_banner", "-encoders").Output()
	if err != nil || bytes.Contains(out, []byte("h264_nvenc")) {
		t.Skip("this ffmpeg may have nvenc, so the nvenc encoder may not fail")
	}
	cfg := DefaultConfig()
	cfg.Workers, cfg.Grid, cfg.Encoder, cfg.OSDRestore = 2, 4, "nvenc", false
	cfg.Timeout = 20 * time.Second
	_, err = Run(t.Context(), machine, input, filepath.Join(t.TempDir(), "out.mp4"), nil, cfg)
	if err == nil || !strings.Contains(err.Error(), "Unrecognized option") && !strings.Contains(err.Error(), "Unknown encoder") {
		t.Fatalf("the error does not say why the encoder failed: %v", err)
	}
}

// The caller's cancel is not a stage failure: no encoder stderr is added to it.
func TestPipelineErrorKeepsACallersCancelPlain(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.Canceled)
	enc := toolPipe{stderr: newLimitedBuffer(0)}
	_, _ = enc.stderr.Write([]byte("noise"))
	err := pipelineError(ctx, stageResult{}, stageResult{err: errors.New("broken pipe")}, toolPipe{stderr: newLimitedBuffer(0)}, enc, nil, nil)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "noise") {
		t.Fatalf("%v", err)
	}
}

// A clip of three frames has three frames to sample, not six, and each grab
// must land on its own frame.
func TestOSDSamplesAreNoMoreThanTheFramesInRange(t *testing.T) {
	t.Parallel()
	m := videoMeta{FPS: 30, Duration: 0.1}
	times := osdSampleTimes(m, clipRange{})
	if len(times) != 3 {
		t.Fatalf("%d samples for 3 frames: %v", len(times), times)
	}
	for i, ts := range times {
		if frame := float64(i) / 30; ts > frame || ts < frame-1.0/30 {
			t.Errorf("sample %d at %.4f misses frame %d at %.4f", i, ts, i, frame)
		}
	}
	// A long clip is still sampled 28 times, and a short range of a long clip by its frames.
	if got := osdSampleTimes(videoMeta{FPS: 30, Duration: 60}, clipRange{}); len(got) != 28 {
		t.Errorf("%d samples for a long clip", len(got))
	}
	if got := osdSampleTimes(videoMeta{FPS: 30, Duration: 60}, clipRange{StartS: 10, DurationS: 0.1}); len(got) != 3 {
		t.Errorf("%d samples for a 3 frame range", len(got))
	}
}

func TestCleanThreeFrameClipBuildsItsOSDMap(t *testing.T) {
	t.Parallel()
	machine, _ := generatedClip(t, "yuv420p")
	input := filepath.Join(machine.DataRoot, "three.mkv")
	cmd := exec.CommandContext(t.Context(), machine.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=64x64:rate=30:duration=1", "-frames:v", "3", "-pix_fmt", "yuv420p", "-c:v", "ffv1", input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test video: %v %s", err, out)
	}
	cfg := DefaultConfig() // OSD restore is on
	cfg.Workers, cfg.Grid = 2, 4
	cfg.Timeout = 20 * time.Second
	r, err := Run(t.Context(), machine, input, filepath.Join(t.TempDir(), "out.mp4"), nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if r.Frames != 3 {
		t.Fatalf("%+v", r)
	}
}
