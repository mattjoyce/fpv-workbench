package video

import (
	"bytes"
	"math"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func sampleSeries() Series {
	s := newSeries(Info{Width: 720, Height: 480, FPSNum: 60, FPSDen: 1, Frames: 5}, 160, 106)
	for i := 0; i < 4; i++ {
		s.add(Motion{DX: float64(i) * 0.3333333, DY: -float64(i) * 0.1, Roll: 0.002 * float64(i), Quality: 0.25 + 0.1*float64(i), Contrast: 33.3})
	}
	s.Frames = 5
	return s
}

func TestASeriesSurvivesTheTraceFileAndKeepsItsTimes(t *testing.T) {
	t.Parallel()
	s := sampleSeries()
	var buf bytes.Buffer
	if err := traces.Write(&buf, s.File()); err != nil {
		t.Fatal(err)
	}
	f, err := traces.Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := FromFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if got.Len() != 4 || got.Frames != 5 || got.Info.FPSNum != 60 || got.Info.FPSDen != 1 || got.Info.Width != 720 || got.Info.Height != 480 || got.Width != 160 || got.Height != 106 {
		t.Fatalf("%+v", got)
	}
	if got.Time[3] != 50_000 || got.Time[1] != 16_666 {
		t.Errorf("times %v", got.Time)
	}
	for i := range s.DX {
		for name, pair := range map[string][2]float64{"dx": {got.DX[i], s.DX[i]}, "dy": {got.DY[i], s.DY[i]}, "roll": {got.Roll[i], s.Roll[i]}, "quality": {got.Quality[i], s.Quality[i]}, "contrast": {got.Contrast[i], s.Contrast[i]}} {
			if math.Abs(pair[0]-pair[1]) > 0.006 {
				t.Errorf("%s[%d] = %v, want %v", name, i, pair[0], pair[1])
			}
		}
	}
	if d := got.DurationS(); math.Abs(d-5.0/60) > 1e-9 {
		t.Errorf("duration %v", d)
	}
}

func TestTheSameSeriesGivesTheSameBytes(t *testing.T) {
	t.Parallel()
	var a, b bytes.Buffer
	if err := traces.Write(&a, sampleSeries().File()); err != nil {
		t.Fatal(err)
	}
	if err := traces.Write(&b, sampleSeries().File()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("two writes of one series differ")
	}
}

func TestATraceFileThatIsNotACameraMotionIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := FromFile(traces.File{Kind: traces.KindRadio, Logs: []traces.Log{{}}}); err == nil {
		t.Error("a radio log was read as camera motion")
	}
	f := sampleSeries().File()
	f.Logs[0].Info["fps"] = "sixty"
	if _, err := FromFile(f); err == nil {
		t.Error("an unreadable frame rate was accepted")
	}
	f = sampleSeries().File()
	f.Logs[0].Columns = f.Logs[0].Columns[:2]
	if _, err := FromFile(f); err == nil {
		t.Error("a series with columns missing was accepted")
	}
}
