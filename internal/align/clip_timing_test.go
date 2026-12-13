//go:build darwin || linux

package align

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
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

var pulses = []pulse{{150, 14, -8}, {230, -10, 12}, {330, 18, -6}, {400, -12, 10}, {480, 9, -14}, {560, -16, 7}, {640, 11, -9}, {720, -8, 13}, {790, 15, -5}}

// slideExpr is the ffmpeg expression for the slide so far, in pixels, by frame N.
func slideExpr(axis func(pulse) float64) string {
	var b strings.Builder
	b.WriteString("(0")
	for _, p := range pulses {
		fmt.Fprintf(&b, "+%v*clip((N-%d)/%d,0,1)", axis(p), p.frame, pulseRamp)
	}
	return b.String() + ")"
}

func pulseSource() string {
	r := rand.New(rand.NewPCG(5, 6))
	set := "st(1,X+" + slideExpr(func(p pulse) float64 { return p.ax }) + ");st(2,Y+" + slideExpr(func(p pulse) float64 { return p.ay }) + ");"
	lum := "128"
	for range 14 {
		f, a := 0.05+0.9*r.Float64(), 2*math.Pi*r.Float64()
		lum += fmt.Sprintf("+%.2f*sin(%.4f*ld(1)+%.4f*ld(2)+%.3f)", 9/(0.3+f), f*math.Cos(a), f*math.Sin(a), 2*math.Pi*r.Float64())
	}
	return fmt.Sprintf("nullsrc=s=160x120:r=%v:d=%%v,format=gray,geq=lum='%s%s'", pulseFPS, set, lum)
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
	makeClip(t, ffmpeg, clip, pulseSource(), 30)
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
	t.Logf("offset %.4f, want %.4f", f.offset, want)
	if d := math.Abs(f.offset - want); d > 0.25/pulseFPS {
		t.Errorf("offset %.4f, want %.4f: %.1f ms out, over a quarter of a frame (%.1f ms)", f.offset, want, d*1000, 250/pulseFPS)
	}
}
