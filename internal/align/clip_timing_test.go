//go:build darwin || linux

package align

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// This test shares no formula with the fit. The picture is made by ffmpeg to slide
// in steps that begin at known frames, and the gyro is written from those same
// frame numbers as rates that are constant while each step lasts. Nothing here
// integrates, interpolates or resamples, so a fit that is out by a frame, by half a
// frame or by a sign of the convention for where a sample sits would not agree.

const (
	pulseFPS  = 30.0
	pulseRamp = 4    // frames a step takes
	pulseLead = 5.2  // seconds the clip starts before the log...
	pulseHalf = 0.5  // ...and half a frame more
	pulseLogS = 22.0 // the log's length
)

type pulse struct {
	frame  int
	ax, ay float64 // pixels slid sideways and down over the ramp
}

// The steps come every six frames, four frames of slide and two of rest, with
// sizes and directions that never repeat, so that the picture is moving most of the
// time and a log a frame out leaves a third of its samples wrong. Sparse steps would
// let the fit's trim throw the wrong samples away and place the clip a frame out
// with a perfect score.
var pulses = makePulses()

func makePulses() []pulse {
	r := rand.New(rand.NewPCG(7, 8))
	var out []pulse
	var x, y float64
	step := func(pos float64) float64 {
		a := float64(4 * (1 + r.IntN(3))) // 4, 8 or 12 pixels over the four frames
		if (pos > 30 && r.IntN(4) != 0) || pos > 60 {
			return -a
		}
		if pos < -30 {
			return a
		}
		if r.IntN(2) == 0 {
			return -a
		}
		return a
	}
	for f := 30; f < 880; f += 2*pulseRamp - 2 {
		ax, ay := step(x), step(y)
		x, y = x+ax, y+ay
		out = append(out, pulse{f, ax, ay})
	}
	return out
}

// slideAt is how far the picture has slid by frame n, in whole pixels, sideways
// and down: each step is of a multiple of four pixels over four frames, so every
// frame of it is a whole number of pixels.
func slideAt(n int) (x, y int) {
	for _, p := range pulses {
		k := min(max(n-p.frame, 0), pulseRamp)
		x, y = x+int(p.ax)*k/pulseRamp, y+int(p.ay)*k/pulseRamp
	}
	return x, y
}

// makePulseClip writes the frames itself, a window of one texture that moves as
// slideAt says, and has ffmpeg encode them, so what the picture does at each frame
// is written here and not computed by a filter.
func makePulseClip(t *testing.T, ffmpeg, clip string) {
	t.Helper()
	const tw, th, w, h = 400, 300, 160, 120
	r := rand.New(rand.NewPCG(5, 6))
	type wave struct{ fx, fy, ph, amp float64 }
	var ws []wave
	for range 40 {
		f, a := 0.05+0.9*r.Float64(), 2*math.Pi*r.Float64()
		ws = append(ws, wave{f * math.Cos(a), f * math.Sin(a), 2 * math.Pi * r.Float64(), 6 / (0.3 + f)})
	}
	tex := make([]byte, tw*th)
	for y := range th {
		for x := range tw {
			v := 128.0
			for _, c := range ws {
				v += c.amp * math.Sin(c.fx*float64(x)+c.fy*float64(y)+c.ph)
			}
			tex[y*tw+x] = byte(math.Max(0, math.Min(255, v)))
		}
	}
	cmd := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-y", "-f", "rawvideo", "-pix_fmt", "gray", "-s", "160x120", "-r", fmt.Sprint(pulseFPS), "-i", "-", //nolint:gosec,nolintlint // The test's own ffmpeg.
		"-c:v", "mpeg4", "-q:v", "2", "-pix_fmt", "yuv420p", clip)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, w*h)
	for n := range int(pulseFPS * 30) {
		sx, sy := slideAt(n)
		for y := range h {
			copy(frame[y*w:(y+1)*w], tex[(90+sy+y)*tw+120+sx:])
		}
		if _, err := in.Write(frame); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
}

// pulseGyro is the log: yaw and pitch at the rate of each step while it lasts, and
// zero between. The log's second 0 is the clip's second pulseLead plus half a frame.
func pulseGyro(t *testing.T) gyro {
	t.Helper()
	offset := -(pulseLead + pulseHalf/pulseFPS) // the clip's start less the log's
	n := int(pulseLogS*200) + 1
	tm := make([]int64, n)
	roll, pitch, yaw := make([]int64, n), make([]int64, n), make([]int64, n)
	for i := range n {
		tau := float64(i) * 0.005
		clipT := tau - offset // the clip's second at this log second
		tm[i] = 50_000_000 + int64(i)*5000
		for _, p := range pulses {
			start, end := float64(p.frame)/pulseFPS, float64(p.frame+pulseRamp)/pulseFPS
			if clipT >= start && clipT < end {
				yaw[i] = int64(math.Round(p.ax / (end - start)))
				pitch[i] = int64(math.Round(p.ay / (end - start)))
			}
		}
	}
	l := traces.Log{Index: 1, Rows: n, DurationUs: tm[n-1] - tm[0], Columns: []traces.Column{
		column("time_us", "us", traces.I64, tm),
		column("gyro_roll", "raw", traces.I32, roll), column("gyro_pitch", "raw", traces.I32, pitch), column("gyro_yaw", "raw", traces.I32, yaw),
	}}
	g, err := newGyro(l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestAMotionAtAKnownFrameIsFoundAtThatFrameAndTheClipPlacedToHalfAFrame(t *testing.T) {
	t.Parallel()
	ffmpeg, ffprobe := ffmpegTool(t)
	clip := filepath.Join(t.TempDir(), "pulses.mov")
	makePulseClip(t, ffmpeg, clip)
	v, err := video.Measure(context.Background(), video.Tools{FFmpeg: ffmpeg, FFprobe: ffprobe}, clip)
	if err != nil {
		t.Fatal(err)
	}
	// The first step begins between frame 150 and frame 151, which is sample 150, and
	// that sample is at the clip time of frame 150.
	first := -1
	for k, dx := range v.DX {
		if math.Abs(dx) > 0.5 {
			first = k
			break
		}
	}
	if first != pulses[0].frame || v.Time[first] != int64(pulses[0].frame)*1_000_000/30 {
		t.Fatalf("the first motion is at sample %d, time %d us; want sample %d", first, v.Time[first], pulses[0].frame)
	}
	f, err := fitClip(v, pulseGyro(t), RateTrue)
	if err != nil {
		t.Fatal(err)
	}
	want := -(pulseLead + pulseHalf/pulseFPS)
	t.Logf("offset %.4f, want %.4f, correlation %.3f over %.3f", f.offset, want, f.corr, f.runnerUp)
	if f.hasRunnerUp && f.corr-f.runnerUp < 0.1 {
		t.Errorf("the fit stands only %.3f above the best fit elsewhere", f.corr-f.runnerUp)
	}
	if d := math.Abs(f.offset - want); d > 0.25/pulseFPS {
		t.Errorf("offset %.4f, want %.4f: %.1f ms out, over a quarter of a frame (%.1f ms)", f.offset, want, d*1000, 250/pulseFPS)
	}
}
