package events

import (
	"math"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// rateHz is the synthetic logs' row rate, so a row is 10 ms.
const rateHz = 100

// spike is a jolt in a synthetic log: a boxcar of total acceleration g that lasts
// rows rows from the row nearest at, so its width at half the peak is
// (rows-1)*10 ms.
type spike struct {
	at   float64
	g    float64
	rows int
	// flat takes the craft's own 1 g away for the spike's rows, so the total is
	// exactly g and a test can sit on a threshold.
	flat bool
}

// synthLog makes a blackbox log of durS seconds. The craft lies at startZ g in
// the first second, flies at +1 g, and lies at endZ g in the last second. Each
// spike is put on the x axis.
func synthLog(durS, startZ, endZ float64, spikes ...spike) traces.Log {
	n := int(durS*rateHz) + 1
	tm := make([]int64, n)
	x := make([]int64, n)
	y := make([]int64, n)
	z := make([]int64, n)
	thr := make([]int64, n)
	vbat := make([]int64, n)
	mode := make([]int64, n)
	for i := range n {
		t := float64(i) / rateHz
		tm[i] = 5_000_000 + int64(i)*1_000_000/rateHz // the clock counts from power-on, not from zero
		zz := 1.0
		switch {
		case t < 1:
			zz = startZ
		case t > durS-1:
			zz = endZ
		}
		z[i] = int64(math.Round(zz * 2048))
		thr[i] = 1300
		vbat[i] = 3700
		mode[i] = 1 // acro
	}
	for _, s := range spikes {
		c := int(math.Round(s.at * rateHz))
		for k := range s.rows {
			if i := c + k; i < n {
				x[i] = int64(math.Round(s.g * 2048))
				if s.flat {
					z[i] = 0
				}
			}
		}
	}
	return traces.Log{Index: 1, Rows: n, DurationUs: int64(durS * 1e6), Info: map[string]string{}, Columns: []traces.Column{
		{Name: "time_us", Type: traces.I64, Data: tm},
		{Name: "acc_x", Type: traces.I32, Data: x},
		{Name: "acc_y", Type: traces.I32, Data: y},
		{Name: "acc_z", Type: traces.I32, Data: z},
		{Name: "rc_throttle", Type: traces.I32, Data: thr},
		{Name: "vbat", Type: traces.I32, Decimals: 3, Data: vbat},
		{Name: "flight_mode", Type: traces.I32, Strings: []string{"disarmed", "acro", "angle", "horizon"}, Data: mode},
	}}
}
