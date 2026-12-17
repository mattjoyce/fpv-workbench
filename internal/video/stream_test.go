package video

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func TestTheProbeOutputIsReadAndAVariableRateIsRefused(t *testing.T) {
	t.Parallel()
	const ok = `{"streams":[{"width":720,"height":480,"r_frame_rate":"60/1","avg_frame_rate":"60/1","nb_frames":"1665"}]}`
	got, err := parseProbe([]byte(ok))
	if err != nil || got != (Info{Width: 720, Height: 480, FPSNum: 60, FPSDen: 1, Frames: 1665}) {
		t.Fatalf("%+v %v", got, err)
	}
	if got.FPS() != 60 {
		t.Errorf("fps %v", got.FPS())
	}
	// No frame count is a clip whose count is not known, not a refusal.
	if got, err = parseProbe([]byte(`{"streams":[{"width":2,"height":2,"r_frame_rate":"30000/1001","avg_frame_rate":"30000/1001"}]}`)); err != nil || got.Frames != 0 {
		t.Errorf("%+v %v", got, err)
	}
	for name, doc := range map[string]string{
		"variable": `{"streams":[{"width":720,"height":480,"r_frame_rate":"60/1","avg_frame_rate":"2997/50"}]}`,
		"no rate":  `{"streams":[{"width":720,"height":480,"r_frame_rate":"0/0","avg_frame_rate":"0/0"}]}`,
		"no size":  `{"streams":[{"r_frame_rate":"60/1","avg_frame_rate":"60/1"}]}`,
		"no video": `{"streams":[]}`,
		"garbage":  `not json`,
	} {
		if _, err := parseProbe([]byte(doc)); err == nil {
			t.Errorf("%s: no error", name)
		} else if name == "variable" && !errors.Is(err, ErrVariableRate) {
			t.Errorf("variable: %v", err)
		}
	}
}

func TestTheAnalysisSizeKeepsTheShapeAndMakesTheHeightEven(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ w, h, aw, ah int }{{720, 480, 160, 106}, {640, 480, 160, 120}, {1920, 1080, 160, 90}} {
		if aw, ah := AnalysisSize(c.w, c.h); aw != c.aw || ah != c.ah {
			t.Errorf("%dx%d gave %dx%d, want %dx%d", c.w, c.h, aw, ah, c.aw, c.ah)
		}
	}
}

func tool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	return p
}

// pan makes a short clip of a textured picture panning left three pixels a frame
// at 320 pixels wide, so 1.5 a frame at the analysis width.
func pan(t *testing.T, ffmpeg string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "pan.mov")
	expr := "128+60*sin(0.12*(X+3*N))*sin(0.1*Y)+40*sin(0.05*(X+3*N)+0.07*Y)+20*sin(0.31*(X+3*N)-0.23*Y)"
	cmd := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", //nolint:gosec,nolintlint // The test's own ffmpeg.
		"nullsrc=s=320x240:r=30:d=3,format=gray,geq=lum='"+expr+"'", "-c:v", "mpeg4", "-q:v", "2", "-pix_fmt", "yuv420p", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making the clip: %v: %s", err, b)
	}
	return out
}

func TestAClipIsStreamedAndItsPanIsMeasured(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	s, err := Measure(context.Background(), tools, pan(t, tools.FFmpeg))
	if err != nil {
		t.Fatal(err)
	}
	if s.Frames != 90 || s.Len() != 89 || s.Info.FPSNum != 30 || s.Width != 160 || s.Height != 120 {
		t.Fatalf("%d frames, %d samples, %+v, %dx%d", s.Frames, s.Len(), s.Info, s.Width, s.Height)
	}
	var dx, dy float64
	for i := 5; i < 80; i++ { // the middle, clear of the first and last frames
		dx += s.DX[i]
		dy += s.DY[i]
	}
	dx, dy = dx/75, dy/75
	// The picture slides left by 1.5 pixels a frame, a little short as the window
	// has it, and does not move up or down. The picture is a few strongly periodic
	// waves, which a patch of this size reads a little off along the other axis.
	if dx > -1.2 || dx < -1.65 || math.Abs(dy) > 0.25*math.Abs(dx) {
		t.Errorf("mean slide (%.3f, %.3f), want about (-1.5, 0)", dx, dy)
	}
	if s.Time[1] != 33_333 || s.Time[30] != 1_000_000 {
		t.Errorf("times %d %d", s.Time[1], s.Time[30])
	}
}

func TestAFileThatIsNotAClipIsAnErrorAndNotAnEmptySeries(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	bad := filepath.Join(t.TempDir(), "bad.mov")
	if err := os.WriteFile(bad, []byte("this is not a movie"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Measure(context.Background(), tools, bad); err == nil || !strings.Contains(err.Error(), "ffprobe") {
		t.Errorf("error %v", err)
	}
}

func TestACancelledMeasurementReturnsAtOnce(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	clip := pan(t, tools.FFmpeg) // made before the clock starts: only Measure is timed
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := Measure(ctx, tools, clip); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

func TestTheVersionNamesTheBuildAndRefusesAProgramThatIsNotFFmpeg(t *testing.T) {
	t.Parallel()
	_, v, err := Version(context.Background(), tool(t, "ffmpeg"))
	if err != nil || !strings.Contains(v, ", sha256:") {
		t.Errorf("%q %v", v, err)
	}
	if _, _, err := Version(context.Background(), tool(t, "ffprobe")); err == nil {
		t.Error("ffprobe was taken for ffmpeg")
	}
	if _, _, err := Version(context.Background(), "no-such-ffmpeg-anywhere"); err == nil {
		t.Error("a missing program was found")
	}
}

func TestAContainerWithNoFrameCountSaysTheCheckWasNotMade(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	out := filepath.Join(t.TempDir(), "pan.mkv")
	cmd := exec.Command(tools.FFmpeg, "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", "testsrc2=s=320x240:r=25:d=2", "-c:v", "mpeg4", "-q:v", "3", "-pix_fmt", "yuv420p", out) //nolint:gosec,nolintlint // The test's own ffmpeg.
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	s, err := Measure(context.Background(), tools, out)
	if err != nil {
		t.Fatal(err)
	}
	if s.Info.Frames != 0 || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "not checked") {
		t.Fatalf("frames %d notes %v", s.Info.Frames, s.Notes)
	}
	// The note travels with the series through its trace file.
	back, err := FromFile(s.File())
	if err != nil || len(back.Notes) != 1 {
		t.Errorf("%v %v", err, back.Notes)
	}
	// A clip that counts its frames has no note.
	if s, err := Measure(context.Background(), tools, pan(t, tools.FFmpeg)); err != nil || len(s.Notes) != 0 {
		t.Errorf("%v %v", err, s.Notes)
	}
}

func TestMeasuringAClipTwiceGivesTheSameBytes(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	clip := pan(t, tools.FFmpeg)
	var out [2]bytes.Buffer
	for i := range out {
		s, err := Measure(context.Background(), tools, clip)
		if err != nil {
			t.Fatal(err)
		}
		if err := traces.Write(&out[i], s.File()); err != nil {
			t.Fatal(err)
		}
	}
	// On one machine and one build. Across machines the floats are not claimed to
	// be identical until measured: a re-run is a no-op when it agrees within the
	// placement's uncertainty.
	if !bytes.Equal(out[0].Bytes(), out[1].Bytes()) {
		t.Error("two measurements of one clip differ")
	}
}

// A container's facts are read as ffprobe prints them, a recording with no sound
// has no audio, and a file with no picture or no length is refused.
func TestTheContainerProbeIsReadAsFFprobePrintsIt(t *testing.T) {
	t.Parallel()
	const doc = `{"streams":[{"codec_type":"video","codec_name":"h264","width":720,"height":480,"r_frame_rate":"60/1"},
	  {"codec_type":"audio","codec_name":"pcm_s16le","sample_rate":"32000","channels":1}],
	  "format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"280.480000","tags":{"creation_time":"2018-06-05T05:07:04.000000Z"}}}`
	got, err := parseContainer([]byte(doc))
	want := Container{Format: "mov", DurationS: 280.48, CreationTime: "2018-06-05T05:07:04.000000Z",
		Video: ContainerVideo{Codec: "h264", Width: 720, Height: 480, FPSNum: 60, FPSDen: 1},
		Audio: &ContainerAudio{Codec: "pcm_s16le", SampleRate: 32000, Channels: 1}}
	if err != nil || got.Audio == nil || *got.Audio != *want.Audio || got.Video != want.Video || got.Format != want.Format || got.DurationS != want.DurationS || got.CreationTime != want.CreationTime {
		t.Fatalf("%+v %v", got, err)
	}
	silent, err := parseContainer([]byte(`{"streams":[{"codec_type":"video","codec_name":"h264","width":2,"height":2,"r_frame_rate":"30/1"}],"format":{"format_name":"mp4","duration":"1.0"}}`))
	if err != nil || silent.Audio != nil || silent.CreationTime != "" {
		t.Fatalf("%+v %v", silent, err)
	}
	for name, bad := range map[string]string{
		"no picture": `{"streams":[{"codec_type":"audio"}],"format":{"format_name":"wav","duration":"1"}}`,
		"no length":  `{"streams":[{"codec_type":"video"}],"format":{"format_name":"mp4"}}`,
		"garbage":    `x`,
	} {
		if _, err := parseContainer([]byte(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestFullSizeYUVKeepsCodeValues(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	dir := t.TempDir()
	raw := filepath.Join(dir, "planes.yuv")
	clip := filepath.Join(dir, "planes.avi")
	// Limited-range luma deliberately includes 16 and 235. Neither is stretched.
	y := bytes.Repeat([]byte{16, 235}, 24*80/2)
	cb, cr := bytes.Repeat([]byte{123}, 12*40), bytes.Repeat([]byte{134}, 12*40)
	frame := append(append(append([]byte{}, y...), cb...), cr...)
	if err := os.WriteFile(raw, append(append([]byte{}, frame...), frame...), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tools.FFmpeg, "-v", "error", "-nostdin", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", "24x80", "-r", "2", "-i", raw, "-c:v", "ffv1", clip)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	count := 0
	info, n, err := StreamYUV(t.Context(), tools, clip, func(i Info, b []byte) {
		count++
		if i.Width != 24 || i.Height != 80 || !bytes.Equal(frame, b) {
			t.Error("planes changed")
		}
	})
	if err != nil || n != 2 || count != 2 || info.FPS() != 2 {
		t.Fatalf("%+v %d %d %v", info, n, count, err)
	}
}

func TestFullSizeYUVRefusesVariableRate(t *testing.T) {
	t.Parallel()
	tools := Tools{FFmpeg: tool(t, "ffmpeg"), FFprobe: tool(t, "ffprobe")}
	clip := filepath.Join(t.TempDir(), "vfr.mp4")
	cmd := exec.Command(tools.FFmpeg, "-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=s=24x80:r=10:d=1", "-vf", "select='not(eq(n,3))'", "-fps_mode", "vfr", "-c:v", "mpeg4", clip)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	called := false
	_, _, err := StreamYUV(t.Context(), tools, clip, func(Info, []byte) { called = true })
	if !errors.Is(err, ErrVariableRate) || called {
		t.Fatalf("called=%v %v", called, err)
	}
}
