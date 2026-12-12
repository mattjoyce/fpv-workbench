//go:build darwin || linux

package align

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

// The clip is a picture that pans and tilts by the amounts below, made by ffmpeg
// from an expression, so what the camera saw is known. The gyro is its
// derivative, a clip-second later than the picture by the offset the test sets.
const (
	clipFPS     = 20.0
	clipLogS    = 22.0
	clipLeadS   = 3.0 // the clip starts this long before the log's first frame
	clipLengthS = 27.0
)

// The picture slides by s(n) pixels sideways and u(n) down and turns by a(n)
// radians at frame n, each a sum of waves of frequencies that have nothing in
// common, so that no stretch of the motion repeats another. shiftRate is their
// derivatives by seconds.
type wave1 struct{ amp, w, p float64 }

var (
	slideX = []wave1{{9, 0.043, 1}, {6, 0.117, 2.2}, {4, 0.231, 0.3}, {3, 0.377, 4}, {2, 0.071, 5.1}}
	slideY = []wave1{{7, 0.031, 2}, {5, 0.097, 0.4}, {4, 0.19, 3.3}, {2.5, 0.337, 1.7}, {2, 0.053, 4.4}}
	turnA  = []wave1{{0.02, 0.05, 0.5}, {0.012, 0.133, 1.9}, {0.008, 0.29, 3.1}, {0.006, 0.083, 5.5}}
)

func waveExpr(ws []wave1) string {
	var b strings.Builder
	for _, w := range ws {
		fmt.Fprintf(&b, "+%v*sin(%v*N+%v)", w.amp, w.w, w.p)
	}
	return "(0" + b.String() + ")"
}

func waveRate(ws []wave1, sec float64) float64 {
	var d float64
	for _, w := range ws {
		d += w.amp * w.w * math.Cos(w.w*sec*clipFPS+w.p)
	}
	return d * clipFPS
}

func shiftRate(sec float64) (ds, du, da float64) {
	return waveRate(slideX, sec), waveRate(slideY, sec), waveRate(turnA, sec)
}

// ffmpegTool finds ffmpeg and ffprobe, or skips.
func ffmpegTool(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	var err error
	if ffmpeg, err = exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	if ffprobe, err = exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not installed")
	}
	return ffmpeg, ffprobe
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec,nolintlint // The test's own temp file.
	if err != nil {
		t.Fatal(err)
	}
	return sha(string(data))
}

func makeClip(t *testing.T, ffmpeg, path, source string, seconds float64) {
	t.Helper()
	cmd := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", fmt.Sprintf(source, seconds), //nolint:gosec,nolintlint // The test's own ffmpeg.
		"-c:v", "mpeg4", "-q:v", "2", "-pix_fmt", "yuv420p", path)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making %s: %v: %s", path, err, b)
	}
}

// panSource is the ffmpeg source of the panning picture: a few waves of random
// frequency and direction, so there is detail at every scale as a real scene has,
// slid and turned as shiftRate says. Its %v is the length.
func panSource() string {
	r := rand.New(rand.NewPCG(3, 4))
	set := "st(3," + waveExpr(turnA) + ");" +
		"st(1,80+cos(ld(3))*(X-80)+sin(ld(3))*(Y-60)+" + waveExpr(slideX) + ");" +
		"st(2,60-sin(ld(3))*(X-80)+cos(ld(3))*(Y-60)+" + waveExpr(slideY) + ");"
	lum := "128"
	for range 14 {
		f, a := 0.05+0.9*r.Float64(), 2*math.Pi*r.Float64()
		lum += fmt.Sprintf("+%.2f*sin(%.4f*ld(1)+%.4f*ld(2)+%.3f)", 9/(0.3+f), f*math.Cos(a), f*math.Sin(a), 2*math.Pi*r.Float64())
	}
	return fmt.Sprintf("nullsrc=s=160x120:r=%v:d=%%v,format=gray,geq=lum='%s%s'", clipFPS, set, lum)
}

type clipWorld struct {
	cfg   config.Config
	truth int64 // the log's first frame on the radio clock
}

// newClipWorld is a session with one flight of 30 s, its radio log and its
// blackbox log (through the fake decoder, whose gyro is the panning picture's
// rates), a clip of the picture that pans the same way starting 3 s before the
// log, and a clip of a dark picture.
func newClipWorld(t *testing.T) *clipWorld {
	t.Helper()
	ffmpeg, ffprobe := ffmpegTool(t)
	root := t.TempDir()
	ev := filepath.Join(root, "flights", e2eSession, "evidence")
	f := moving(1)
	rl := synthRadio(f, e2eArm, clipLogS, true)
	write(t, filepath.Join(ev, "RadioLogs", "Model-2026-01-02-100000.csv"), radioCSV(rl))
	write(t, filepath.Join(ev, "RadioLogs", "SHA256SUMS"), sha(radioCSV(rl))+"  Model-2026-01-02-100000.csv\n")
	bl := synthBox(f, 1, 0.04, 60, clipLogS)
	times, _ := bl.Column("time_us")
	var csv strings.Builder
	csv.WriteString(strings.Join(fakedecoder.Columns, ", ") + "\n")
	col := func(name string, i int) int64 { c, _ := bl.Column(name); return c.Data[i] }
	for i, us := range times.Data {
		// The log's own seconds, and the clip's, which began clipLeadS before.
		ds, du, da := shiftRate(float64(us-times.Data[0])/1e6 + clipLeadS)
		fmt.Fprintf(&csv, "%d, %d, %d, %d, %d, %d, 3.80, 0.10, 1000, %d, %d, %d, 10, 20, 2048, 158, 159, 160, 161, 5, 6, 7, 8, 0, ANGLE_MODE, 1\n",
			i, us, col("rc_roll", i), col("rc_pitch", i), col("rc_yaw", i), col("rc_throttle", i),
			int64(math.Round(3000*da)), int64(math.Round(10*du)), int64(math.Round(10*ds)))
	}
	write(t, filepath.Join(ev, "blackbox", "btfl_001.bbl"), "one log")
	write(t, filepath.Join(ev, "blackbox", "SHA256SUMS"), sha("one log")+"  btfl_001.bbl\n")
	vid := filepath.Join(ev, "video")
	write(t, filepath.Join(vid, "placeholder"), "")
	makeClip(t, ffmpeg, filepath.Join(vid, "VID00001.mov"), "color=c=black:s=160x120:r=20:d=%v", 6)
	makeClip(t, ffmpeg, filepath.Join(vid, "VID00002.mov"), panSource(), clipLengthS)
	write(t, filepath.Join(vid, "placeholder"), "")
	var sums strings.Builder
	for _, n := range []string{"VID00001.mov", "VID00002.mov"} {
		sums.WriteString(fileSHA(t, filepath.Join(vid, n)) + "  " + n + "\n")
	}
	write(t, filepath.Join(vid, "SHA256SUMS"), sums.String())
	cfg := config.Config{
		DataRoot: root, AnamURL: "http://127.0.0.1:1", TokenFile: filepath.Join(t.TempDir(), "no-such-token"),
		CacheDir: filepath.Join(t.TempDir(), "cache"), JobTimeout: 2 * time.Minute, WorkerRestarts: 1, WorkerRestartWindow: time.Minute,
		BlackboxDecode: fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{{
			CSV: csv.String(), Headers: fakedecoder.Headers("Betaflight 2026.6.0-alpha (abcdef012) TESTTARGET"), Events: `{"name":"Log clean end", "time":1}` + "\n"}}}),
		FFmpeg: ffmpeg, FFprobe: ffprobe,
	}
	return &clipWorld{cfg: cfg, truth: e2eArm + 40}
}

func TestAClipIsExtractedAndPlacedOnTheLogWithItsChainToTheRadioClock(t *testing.T) {
	t.Parallel()
	w := newClipWorld(t)
	ctx := context.Background()
	x := extract.Run(ctx, w.cfg, e2eSession, extract.Options{Version: "test"})
	if x.ExitCode() != 0 || x.Tools["ffmpeg"] == "" {
		t.Fatalf("extract: exit %d: %+v", x.ExitCode(), x)
	}
	var motion []extract.Result
	for _, r := range x.Results {
		if r.Job == extract.MotionJob {
			motion = append(motion, r)
		}
	}
	if len(motion) != 2 || motion[0].Status != extract.StatusOK || motion[0].Cached || len(motion[1].Logs) != 1 || motion[1].Logs[0].Frames != int(clipLengthS*clipFPS)-1 {
		t.Fatalf("%+v", motion)
	}
	if again := extract.Run(ctx, w.cfg, e2eSession, extract.Options{Version: "test"}); again.Summary.Cached != again.Summary.OK {
		t.Errorf("a second extract ran a job: %+v", again.Summary)
	}

	r := Run(ctx, w.cfg, e2eSession, Options{Version: "test"})
	if r.ExitCode() != 0 || !r.OK || r.Summary.Placed != 1 || r.Summary.ClipsPlaced != 1 || r.Summary.ClipsUnplaced != 1 || r.Summary.ClipPlacements != 1 {
		for _, res := range r.Results {
			if res.Clip != nil {
				t.Logf("%s: %+v %s", res.File, *res.Clip, res.Reason)
			}
		}
		t.Fatalf("exit %d: %+v %s", r.ExitCode(), r.Summary, r.Error)
	}
	var dark, pan *Result
	for i, res := range r.Results {
		if res.Job == VideoJob && strings.HasSuffix(res.File, "VID00001.mov") {
			dark = &r.Results[i]
		}
		if res.Job == VideoJob && strings.HasSuffix(res.File, "VID00002.mov") {
			pan = &r.Results[i]
		}
	}
	if dark == nil || pan == nil {
		t.Fatalf("results %+v", r.Results)
	}
	// A dark picture is no pack connected, and that is a result and not a failure.
	if dark.Status != StatusOK || dark.Clip.Outcome != "unplaced" || dark.Clip.Reason != ReasonNoPack || len(dark.ClipPlacements) != 0 {
		t.Errorf("%+v", dark)
	}
	if pan.Status != StatusOK || pan.Clip.Outcome != "placed" || len(pan.ClipPlacements) != 1 {
		t.Fatalf("%+v", pan.Clip)
	}
	p := pan.ClipPlacements[0]
	// The clip starts clipLeadS before the log's first frame, at the log's 40 ms
	// after the arm. The rest is the fit, to a frame or so, and the camera's
	// motion read at 20 frames a second.
	if math.Abs(float64(p.OffsetMs)+clipLeadS*1000) > 60 {
		t.Errorf("offset %d ms, want about %d", p.OffsetMs, int(-clipLeadS*1000))
	}
	near(t, "the clip's start on the radio clock", p.StartMs, w.truth-int64(clipLeadS*1000), 60)
	if p.StartMs != p.ReferenceStartMs+p.OffsetMs || p.ReferenceFile == "" || p.Method != MethodGyroMotion || p.Correlation < 0.9 || p.ClipRate != RateTrue {
		t.Errorf("%+v", p)
	}
	if p.UncertaintyMs < 50 || p.UncertaintyMs > 70 { // a frame at 20 a second, plus the rate allowance
		t.Errorf("uncertainty %d ms", p.UncertaintyMs)
	}
	// The same bytes come out each time.
	if first, second := mustJSON(t, r), mustJSON(t, Run(ctx, w.cfg, e2eSession, Options{Version: "test"})); first != second {
		t.Error("a second run differs")
	}
}

func TestAlignWithoutVideoLeavesTheClipsOutAndNeedsNoFFmpeg(t *testing.T) {
	t.Parallel()
	w := newClipWorld(t)
	w.cfg.FFmpeg = "no-such-ffmpeg-anywhere"
	if x := extract.Run(context.Background(), w.cfg, e2eSession, extract.Options{Version: "test", WithoutVideo: true}); x.ExitCode() != 0 {
		t.Fatalf("extract: exit %d: %+v", x.ExitCode(), x)
	}
	r := Run(context.Background(), w.cfg, e2eSession, Options{Version: "test", WithoutVideo: true})
	if r.ExitCode() != 0 || r.Summary.Placed != 1 || r.Summary.ClipsPlaced != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
	for _, res := range r.Results {
		if res.Job == VideoJob {
			t.Errorf("a clip was read: %+v", res)
		}
	}
}

func TestAClipBeforeExtractIsSkippedAndAFFmpegThatDoesNotAnswerIsADependency(t *testing.T) {
	t.Parallel()
	w := newClipWorld(t)
	if x := extract.Run(context.Background(), w.cfg, e2eSession, extract.Options{Version: "test", WithoutVideo: true}); x.ExitCode() != 0 {
		t.Fatal(x)
	}
	r := Run(context.Background(), w.cfg, e2eSession, Options{Version: "test"})
	if r.ExitCode() != 2 || r.Summary.Skipped != 2 || r.Summary.Placed != 1 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
	for _, res := range r.Results {
		if res.Job == VideoJob && (res.Status != StatusSkipped || !strings.Contains(res.Reason, "extract") || !res.RetryMayHelp) {
			t.Errorf("%+v", res)
		}
	}
	w.cfg.FFmpeg = "no-such-ffmpeg-anywhere"
	if r := Run(context.Background(), w.cfg, e2eSession, Options{Version: "test"}); r.ExitCode() != 3 {
		t.Errorf("exit %d", r.ExitCode())
	}
}
