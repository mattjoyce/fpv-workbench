package align

import (
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// The synthetic craft of these tests has four motors, each turning at a speed
// that wanders between 150 and 300 times a second, and a tone at the first,
// second and third multiples of it. Its logs are three flights with gaps between,
// so that only one place on the radio's clock lays the recording over them.

const (
	synthBase   = int64(1_797_053_000_000) // a start on the radio clock, in ms
	synthPoles  = 12
	synthPairs  = synthPoles / 2
	synthRecAt  = 25.0  // the recording begins this many seconds after the first log
	synthRecDur = 200.0 // and is this long
	synthHeader = 1.7   // the recorder's clock reads this many seconds ahead of the radio's
	synthMotors = 4
)

// synthFlight is one log of the synthetic craft: when it begins on the radio
// clock, how long it is, and the speed of each motor as a function of the
// seconds since its first frame, with the integral of that speed.
type synthFlight struct {
	startMs int64
	durS    float64
	seed    int
}

// rot is motor m's rotation in hertz at tau seconds into the flight.
func (f synthFlight) rot(m int, tau float64) float64 {
	p := float64(f.seed*7+m*3) * 0.37
	return 225 + 38*math.Sin(2*math.Pi*tau/(5.5+0.7*float64(m))+p) + 22*math.Sin(2*math.Pi*tau/(1.9+0.3*float64(f.seed))+2*p)
}

// phase is the integral of rot from the start of the flight, in cycles.
func (f synthFlight) phase(m int, tau float64) float64 {
	p := float64(f.seed*7+m*3) * 0.37
	w1, w2 := 2*math.Pi/(5.5+0.7*float64(m)), 2*math.Pi/(1.9+0.3*float64(f.seed))
	return 225*tau - 38/w1*(math.Cos(w1*tau+p)-math.Cos(p)) - 22/w2*(math.Cos(w2*tau+2*p)-math.Cos(2*p))
}

func synthFlights() []synthFlight {
	return []synthFlight{
		{synthBase, 60, 1},
		{synthBase + 90_000, 50, 2},
		{synthBase + 180_000, 40, 3},
	}
}

// tone is the omni sound of the craft at t seconds after the first log's first
// frame: every motor of the flight that is in the air, at three multiples.
func tone(fl []synthFlight, t float64) float64 {
	var s float64
	for _, f := range fl {
		tau := t - float64(f.startMs-synthBase)/1000
		if tau < 0 || tau > f.durS {
			continue
		}
		for m := 0; m < synthMotors; m++ {
			ph := f.phase(m, tau)
			s += 0.0040*math.Sin(2*math.Pi*ph) + 0.0030*math.Sin(2*math.Pi*2*ph) + 0.0050*math.Sin(2*math.Pi*3*ph)
		}
	}
	return s
}

// synthRecording is the WAV of the craft heard from synthRecAt, with the recorder's
// own clock synthHeader seconds ahead of the radio's, a steady fan at 1.2 kHz and
// white noise. It is made once, and is only read.
var synthRecording = sync.OnceValue(func() spectrum.File {
	fl := synthFlights()
	// The recorder's clock at the first sample is the radio's, which is where the
	// recording starts, and synthHeader seconds more.
	header := time.UnixMilli(synthBase + int64((synthRecAt+synthHeader)*1000)).UTC()
	spec := audiotest.Spec{Seconds: synthRecDur, Noise: 0.02, Seed: 11, Date: header.Format("2006-01-02"),
		TimeRef: uint64(header.Hour()*3600+header.Minute()*60+header.Second())*audiotest.Rate + uint64(header.Nanosecond()/1e6)*audiotest.Rate/1000,
		Signal: func(t float64) float64 {
			return tone(fl, t+synthRecAt) + 0.02*math.Sin(2*math.Pi*1200*t)
		}}
	raw := spec.Bytes()
	var out bytes.Buffer
	if _, _, err := spectrum.Compute(context.Background(), bytes.NewReader(raw), int64(len(raw)), &out); err != nil {
		panic(err)
	}
	f, err := spectrum.Read(&out)
	if err != nil {
		panic(err)
	}
	return f
})

// synthToneLogs are the logs of the craft as the fit reads them, built from the
// same speeds. The truth is that the recording's first sample is at
// synthBase+synthRecAt on the radio clock.
func synthToneLogs(fl []synthFlight) []*toneLog {
	var out []*toneLog
	for i, f := range fl {
		l := &toneLog{key: boxKey{"synth.bbl", i + 1}, startMs: f.startMs, durS: f.durS}
		n := int(f.durS/rotStepS) + 2
		for m := range l.rot {
			l.rot[m] = make([]float32, n)
			for g := range l.rot[m] {
				l.rot[m][g] = float32(f.rot(m, float64(g)*rotStepS))
			}
		}
		out = append(out, l)
	}
	return out
}

// synthBoxes are the logs as blackbox traces, with eRPM in the unit the decoder
// gives, and the poles in the header, as the cache holds them.
func synthBoxes(fl []synthFlight, poles int) []*box {
	var out []*box
	for i, f := range fl {
		n := int(f.durS*218) + 1
		cols := []traces.Column{{Name: "time_us", Type: traces.I64}}
		for m := 0; m < synthMotors; m++ {
			cols = append(cols, traces.Column{Name: "erpm_" + strconv.Itoa(m), Unit: "100 erpm", Type: traces.I32})
		}
		for k := 0; k < n; k++ {
			tau := float64(k) / 218
			cols[0].Data = append(cols[0].Data, int64(math.Round((100+tau)*1e6)))
			for m := 0; m < synthMotors; m++ {
				// rotation in Hz to eRPM in hundreds: rotation x pole pairs x 60 / 100.
				cols[m+1].Data = append(cols[m+1].Data, int64(math.Round(f.rot(m, tau)*float64(poles/2)*60/100)))
			}
		}
		l := traces.Log{Index: i + 1, Rows: n, DurationUs: cols[0].Data[n-1] - cols[0].Data[0], Columns: cols, Info: map[string]string{}}
		if poles > 0 {
			l.Info["motor_poles"] = strconv.Itoa(poles)
		}
		out = append(out, &box{file: "synth.bbl", sha: strings.Repeat("c", 64), index: i + 1, log: slim(l), duration: float64(l.DurationUs) / 1e6})
	}
	return out
}
