package align

import (
	"fmt"
	"math"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// The synthetic flights here stand in for real ones. A flight is four sticks
// as smooth functions of the seconds since the arm. The radio samples them at
// 10 Hz and the blackbox at 200 Hz, and nothing in them comes from a real flight.

// wave is a smooth signal of a few slow sine waves, centred on zero, with a
// largest swing of amp.
func wave(seed int, amp float64) func(float64) float64 {
	return func(t float64) float64 {
		var v float64
		for k := 1; k <= 3; k++ {
			f := 0.17 * float64(k) * (1 + float64(seed%5)*0.11)
			v += math.Sin(2*math.Pi*f*t+float64(seed*k)) / float64(k)
		}
		return amp * v / 1.8
	}
}

type flight struct{ roll, pitch, yaw, thr func(float64) float64 }

// moving is a flight that moves every stick, with seed telling flights apart.
func moving(seed int) flight {
	return flight{wave(seed, 400), wave(seed+1, 400), wave(seed+2, 300),
		func(t float64) float64 { return 1400 + wave(seed+3, 350)(t) }}
}

// turtle is a flight whose throttle is held still while the other sticks move.
func turtle(seed int) flight {
	f := moving(seed)
	f.thr = func(float64) float64 { return 1000 }
	return f
}

// still is a flight with every stick held still.
func still() flight {
	zero := func(float64) float64 { return 0 }
	return flight{zero, zero, zero, func(float64) float64 { return 1000 }}
}

func column(name, unit string, typ traces.Type, data []int64) traces.Column {
	return traces.Column{Name: name, Unit: unit, Type: typ, Data: data}
}

// synthRadio is a radio log that starts at the arm, armMs on the radio clock.
func synthRadio(f flight, armMs int64, durS float64, armed bool) traces.Log {
	n := int(durS*10) + 1
	var t, fm, r, p, y, th []int64
	for i := range n {
		tau := float64(i) * 0.1
		t = append(t, armMs+int64(i)*100)
		fm = append(fm, 0)
		r = append(r, int64(math.Round(1500+f.roll(tau))))
		p = append(p, int64(math.Round(1500+f.pitch(tau))))
		y = append(y, int64(math.Round(1500+f.yaw(tau))))
		th = append(th, int64(math.Round(f.thr(tau))))
	}
	label := "AIR"
	if !armed {
		label = "AIR!"
	}
	fmc := column("fm", "", traces.I32, fm)
	fmc.Strings = []string{label}
	return traces.Log{Index: 1, Rows: n, DurationUs: int64(n-1) * 100_000, Columns: []traces.Column{
		column("time_ms", "ms", traces.I64, t), fmc,
		column("stick_roll", "us", traces.I32, r), column("stick_pitch", "us", traces.I32, p),
		column("stick_throttle", "us", traces.I32, th), column("stick_yaw", "us", traces.I32, y),
	}}
}

// synthBox is a blackbox log of the same flight. Its first frame is shift
// seconds after the arm, and the FC powered on poweredBefore seconds before the
// arm. A second flight in a file is told apart by its index.
func synthBox(f flight, index int, shift, poweredBefore, durS float64) traces.Log {
	n := int(durS*200) + 1
	var t, r, p, y, th []int64
	for k := range n {
		tau := shift + float64(k)*0.005
		t = append(t, int64(math.Round((poweredBefore+tau)*1e6)))
		r = append(r, int64(math.Round(f.roll(tau))))
		p = append(p, int64(math.Round(f.pitch(tau))))
		y = append(y, int64(math.Round(-f.yaw(tau)))) // the stick's sign is the reverse
		th = append(th, int64(math.Round(f.thr(tau))))
	}
	energy := make([]int64, n)
	return traces.Log{Index: index, Rows: n, DurationUs: t[n-1] - t[0], Columns: []traces.Column{
		column("time_us", "us", traces.I64, t), column("rc_throttle", "rc", traces.I32, th),
		column("rc_roll", "rc", traces.I32, r), column("rc_pitch", "rc", traces.I32, p), column("rc_yaw", "rc", traces.I32, y),
		column("energy", "mAh", traces.I32, energy),
	}}
}

func radioOf(name string, l traces.Log) *radio {
	return &radio{file: name, sha: strings.Repeat("a", 64), log: l, armed: armed(l),
		startMs: l.Columns[0].Data[0], duration: float64(l.DurationUs) / 1e6}
}

func boxOf(file string, single bool, l traces.Log) *box {
	return &box{file: file, sha: strings.Repeat("b", 64), index: l.Index, digest: contentDigest(l), log: slim(l), single: single,
		duration: float64(l.DurationUs) / 1e6}
}

// world builds the inputs for flights that arm at the given times. Packs are
// the number of flights on each battery, and power-ons are set so that every
// flight of a pack shares one. The blackbox first frame is 40 ms after the arm.
func world(flights []flight, durS float64, packs []int) (input, []int64) {
	var in input
	var truth []int64
	armMs := int64(1_797_053_853_450)
	pack := 0
	left := packs[0]
	poweron := armMs - 80_000
	for i, f := range flights {
		if left == 0 {
			pack++
			left = packs[pack]
			armMs += 300_000
			poweron = armMs - 80_000
		}
		left--
		shift := 0.04
		rl := synthRadio(f, armMs, durS, true)
		bl := synthBox(f, 1, shift, float64(armMs-poweron)/1000, durS)
		in.radios = append(in.radios, radioOf(fmt.Sprintf("r%02d.csv", i+1), rl))
		in.boxes = append(in.boxes, boxOf(fmt.Sprintf("b%02d.bbl", i+1), true, bl))
		truth = append(truth, armMs+int64(shift*1000))
		armMs += 40_000
	}
	return in, truth
}
