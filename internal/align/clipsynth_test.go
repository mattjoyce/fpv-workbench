package align

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// The synthetic gyro and clips here stand in for real ones. A gyro is three
// smooth rates, in degrees a second, made of a few waves of a second or so. A
// clip is what a camera on that craft would have seen turn, with the mounting
// tilted, noise on it and the two fields of an interlaced picture apart, and
// nothing in them comes from a real flight.

// rates is a smooth rate of a handful of waves up to 3 Hz, with a swing of amp.
func rates(r *rand.Rand, amp float64) func(float64) float64 {
	type w struct{ f, p, a float64 }
	ws := make([]w, 6)
	for i := range ws {
		ws[i] = w{0.2 + 2.8*r.Float64(), 2 * math.Pi * r.Float64(), 0.4 + r.Float64()}
	}
	return func(t float64) float64 {
		var v float64
		for _, c := range ws {
			v += c.a * math.Sin(2*math.Pi*c.f*t+c.p)
		}
		return amp * v / 3
	}
}

// synthGyro is a log of durS seconds at 200 Hz, its gyro in whole degrees a second.
// A zero amp for an axis leaves it still, as a log in which an axis never moved.
func synthGyro(t *testing.T, durS float64, seed uint64, amps [3]float64) gyro {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 5))
	fns := [3]func(float64) float64{rates(r, amps[0]), rates(r, amps[1]), rates(r, amps[2])}
	n := int(durS*200) + 1
	tm := make([]int64, n)
	var cols [3][]int64
	for i := range n {
		sec := float64(i) * 0.005
		tm[i] = 90_000_000 + int64(i)*5000 // the FC's clock, from power-on
		for a := range cols {
			cols[a] = append(cols[a], int64(math.Round(fns[a](sec))))
		}
	}
	l := traces.Log{Index: 1, Rows: n, DurationUs: tm[n-1] - tm[0], Columns: []traces.Column{
		column("time_us", "us", traces.I64, tm),
		column("gyro_roll", "raw", traces.I32, cols[0]), column("gyro_pitch", "raw", traces.I32, cols[1]), column("gyro_yaw", "raw", traces.I32, cols[2]),
	}}
	g, err := newGyro(l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// clipOf is what a camera on the craft of g would have seen turn, as a series of
// durS seconds at 60 a second. The clip's start is at the log's offset seconds
// (negative when the clip starts before the log) and its clock runs at rate log
// seconds to its one. Frames in the stretches of bad are nonsense, as in a crash
// or a burst of interference.
func clipOf(g gyro, offset, rate, durS float64, seed uint64, bad [][2]float64) video.Series {
	const fps = 60.0
	r := rand.New(rand.NewPCG(seed, 9))
	n := int(durS * fps)
	s := video.Series{Info: video.Info{Width: 720, Height: 480, FPSNum: 60, FPSDen: 1, Frames: n + 1}, Width: 160, Height: 106, Frames: n + 1}
	tilt := 25 * math.Pi / 180
	for k := range n {
		ta := rate*float64(k)/fps + offset
		tb := ta + rate/fps
		d := func(a int) float64 { return g.angle(a, tb) - g.angle(a, ta) }
		roll, pitch, yaw := d(0), d(1), d(2)
		dx := 1.4*(math.Cos(tilt)*yaw-math.Sin(tilt)*roll) + 0.08*r.NormFloat64()
		dy := 1.4*pitch + 0.15*float64(1-2*(k&1)) + 0.08*r.NormFloat64()
		rl := (math.Cos(tilt)*roll+math.Sin(tilt)*yaw)*math.Pi/180 + 0.0015*r.NormFloat64()
		clock := float64(k) / fps
		for _, b := range bad {
			if clock >= b[0] && clock < b[1] {
				dx, dy, rl = 6*r.NormFloat64(), 6*r.NormFloat64(), 0.1*r.NormFloat64()
			}
		}
		s.Time = append(s.Time, int64(math.Round(float64(k)*1e6/fps)))
		s.DX, s.DY, s.Roll = append(s.DX, dx), append(s.DY, dy), append(s.Roll, rl)
		s.Quality, s.Contrast = append(s.Quality, 0.3), append(s.Contrast, 40)
	}
	return s
}

// logBox is a blackbox log a clip can be placed on, with the radio clock's
// placement of it: its first frame at startMs.
func logBox(file string, g gyro, startMs int64, uncertainty *int64) clipBox {
	b := &box{file: file, sha: strings.Repeat("c", 64), index: 1, gyro: g, duration: g.duration()}
	return clipBox{box: b, pl: Placement{Schema: PlacementSchema, Kind: "blackbox", File: file, Log: 1, RadioFile: "radio.csv",
		StartMs: startMs, OffsetMs: -20, UncertaintyMs: uncertainty, Method: MethodThrottle}}
}

func int64p(v int64) *int64 { return &v }
