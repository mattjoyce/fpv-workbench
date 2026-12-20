package spectrum

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
)

func compute(t *testing.T, spec audiotest.Spec) (File, []byte, Stats) {
	t.Helper()
	raw := spec.Bytes()
	var out bytes.Buffer
	h, stats, err := Compute(context.Background(), bytes.NewReader(raw), int64(len(raw)), &out)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Read(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if f.Header.Frames != h.Frames {
		t.Fatalf("header %d frames, file %d", h.Frames, f.Header.Frames)
	}
	return f, out.Bytes(), stats
}

func TestAToneStandsAtItsBinAndTheShapeIsAsSpecified(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 3, Noise: 1e-4, Seed: 1, Date: "2026-12-12", TimeRef: 964800000,
		Signal: func(t float64) float64 { return 0.1 * math.Sin(2*math.Pi*1000*t) }}
	f, _, _ := compute(t, spec)
	// 3 s is 144000 samples, so (144000-8192)/1200+1 windows.
	if f.Frames != 114 || f.Bins != 683 || f.Window != 8192 || f.Hop != 1200 || len(f.Data) != 114*683 {
		t.Fatalf("%d frames of %d bins", f.Frames, f.Bins)
	}
	if got := f.BinHz; math.Abs(got-5.859375) > 1e-9 {
		t.Fatal(got)
	}
	// 1000 Hz is bin 170.67, so the peak is at 171.
	peak, level := 0, byte(0)
	for k, b := range f.Frame(50) {
		if b > level {
			peak, level = k, b
		}
	}
	if peak != 171 {
		t.Fatalf("the peak is at bin %d", peak)
	}
	// A sine of 0.1 summed over four capsules, Hann windowed over 8192 samples:
	// the peak magnitude is about 0.1*8192/4 = 205, 46 dB. Noise sits far below.
	if db := f.Level(level); db < 44 || db > 48 {
		t.Fatalf("the peak is %.1f dB", db)
	}
	if noise := f.Level(f.Frame(50)[600]); noise > 0 {
		t.Fatalf("the noise is %.1f dB", noise)
	}
	if f.Recording.Date != "2026-12-12" || f.Recording.TimeReference != 964800000 || f.StepS() != 0.025 {
		t.Fatalf("%+v", f.Recording)
	}
	if got := f.FrameTime(0); math.Abs(got-4096.0/48000) > 1e-12 {
		t.Fatal(got)
	}
}

func TestTheBytesAreTheSameEveryTime(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 1, Noise: 1e-3, Seed: 7, Signal: func(t float64) float64 { return 0.05 * math.Sin(2*math.Pi*700*t) }}
	_, a, _ := compute(t, spec)
	_, b, _ := compute(t, spec)
	if !bytes.Equal(a, b) {
		t.Fatal("the same recording gave different bytes")
	}
}

func TestMemoryDoesNotGrowWithTheRecording(t *testing.T) {
	t.Parallel()
	var peaks []int
	for _, secs := range []float64{2, 20} {
		spec := audiotest.Spec{Seconds: secs, Noise: 1e-4, Seed: 3}
		var out bytes.Buffer
		h, st, err := Compute(context.Background(), spec.Reader(), spec.Frames()*12+2000, &out)
		if err != nil {
			t.Fatal(err)
		}
		peaks = append(peaks, st.PeakBufferedBytes)
		if want := framesFor(spec.Frames()); h.Frames != want {
			t.Fatalf("%d frames, want %d", h.Frames, want)
		}
	}
	if peaks[0] != peaks[1] || peaks[1] > 2<<20 {
		t.Fatalf("held %v bytes of the recording at once", peaks)
	}
}

func TestAShortRecordingHasNoFramesAndAnErrorIsTheFilesOwn(t *testing.T) {
	t.Parallel()
	f, _, _ := compute(t, audiotest.Spec{Seconds: 0.1})
	if f.Frames != 0 || len(f.Data) != 0 {
		t.Fatalf("%d frames", f.Frames)
	}
	raw := audiotest.Spec{Seconds: 0.1, Tracks: []string{"L", "R"}}.Bytes()
	_, _, err := Compute(context.Background(), bytes.NewReader(raw), int64(len(raw)), io.Discard)
	if !errors.Is(err, ErrLayout) {
		t.Fatalf("a recording with other tracks: %v", err)
	}
	_, _, err = Compute(context.Background(), strings.NewReader("RIFFxxxxWAVEjunk"), 16, io.Discard)
	if err == nil {
		t.Fatal("not a sound")
	}
}

func TestACutRecordingIsAnErrorNotAShortSpectrum(t *testing.T) {
	t.Parallel()
	spec := audiotest.Spec{Seconds: 2}
	raw := spec.Bytes()
	cut := raw[:len(raw)-60000]
	// The stream ends before the data chunk says, as a share that died does.
	_, st, err := Compute(context.Background(), bytes.NewReader(cut), int64(len(raw)), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "reading the samples") {
		t.Fatalf("%v", err)
	}
	if st.BytesRead != int64(len(cut)) && st.BytesRead < int64(len(cut))-1<<20 {
		t.Fatal(st.BytesRead)
	}
	// A length that says the file is the cut one clamps the data to what is there.
	_, _, err = Compute(context.Background(), bytes.NewReader(cut), int64(len(cut)), io.Discard)
	if err != nil {
		t.Fatalf("a clamped recording: %v", err)
	}
}

func TestACancelStops(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	spec := audiotest.Spec{Seconds: 3}
	_, _, err := Compute(ctx, spec.Reader(), spec.Frames()*12+2000, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestADamagedFileIsRefusedByTheReader(t *testing.T) {
	t.Parallel()
	_, raw, _ := compute(t, audiotest.Spec{Seconds: 1})
	if _, err := Read(bytes.NewReader(raw[:len(raw)-20])); err == nil {
		t.Fatal("a cut file")
	}
	if _, err := Read(strings.NewReader("not gzip")); err == nil {
		t.Fatal("not gzip")
	}
	h, err := ReadHeader(bytes.NewReader(raw))
	if err != nil || h.Schema != Schema || h.Frames != 34 {
		t.Fatalf("%+v %v", h, err)
	}
}
