// Package throttlecurve is Betaflight's throttle curve, from stick to rcCommand
// and back, built from what a blackbox log's header states.
//
// The radio log holds the stick, and the blackbox holds rcCommand after the
// craft's throttle curve (card 3.1b). This follows initRcProcessing and
// rcLookupThrottle in src/main/fc/rc.c at Betaflight e92c10887. The throttle
// limit is applied later, in the mixer, so it is not in rcCommand.
package throttlecurve

import (
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const (
	// minCheck is Betaflight's default min_check, which the header does not state.
	minCheck = 1050.0
	// steps is THROTTLE_LOOKUP_LENGTH, the points the firmware samples the curve
	// at and reads back between.
	steps = 12
)

// Curve is the firmware's lookup table, in microseconds of rcCommand. It never
// falls as the stick rises.
type Curve [steps]float64

// FromLog builds the table from thr_mid, thr_expo and thr_hover in a log's
// info. It returns false when the header states any of them badly or not at all,
// as firmware before thr_hover does.
func FromLog(l traces.Log) (Curve, bool) {
	var v [3]float64
	for i, key := range []string{"thr_mid", "thr_expo", "thr_hover"} {
		n, err := strconv.Atoi(l.Info[key])
		if err != nil || n < 0 || n > 100 {
			return Curve{}, false
		}
		v[i] = float64(n) / 100
	}
	mid, expo, hover := v[0], v[1], v[2]
	var c Curve
	for i := range c {
		x := float64(i) / (steps - 1)
		// Two quadratic Beziers that meet at (mid, hover). Each control point is
		// halfway along in x, so the Bezier's parameter is linear in x.
		x0, x2, y0, y2, cy := 0.0, mid, 0.0, hover, float64(hover*0.5*(1+expo))
		if x > mid {
			x0, x2, y0, y2, cy = mid, 1, hover, 1, 1+float64((hover-1)*0.5*(1+expo))
		}
		t := 0.0
		if x2 > x0 {
			t = (x - x0) / (x2 - x0)
		}
		u := 1 - t
		y := float64(u*u*y0) + float64(2*u*t*cy) + float64(t*t*y2)
		c[i] = 1000 + float64(1000*y)
	}
	return c, true
}

// Command is the rcCommand the firmware makes of a throttle pulse width.
func (c Curve) Command(pulse float64) float64 {
	x := (min(max(pulse, minCheck), 2000) - minCheck) / (2000 - minCheck)
	at := float64(x * (steps - 1))
	i := min(int(at), steps-2)
	return c[i] + float64((at-float64(i))*(c[i+1]-c[i]))
}

// Stick is the throttle pulse width, 1000 to 2000, that the firmware makes into
// command. It undoes Command above min_check.
//
// Every pulse up to min_check gives the same command, the curve's floor, so the
// log cannot say where in that stretch the stick was. A command at the floor is
// read as the stick all the way down, 1000, where a throttle stick rests. So the
// answer steps from 1000 to just over min_check as the command leaves the floor.
// Where a curve is flat higher up (thr_hover 0 or 100), the answer is the lowest
// stick that gives the command.
func (c Curve) Stick(command float64) float64 {
	if command <= c[0] {
		return 1000
	}
	i := 1
	for i < steps-1 && c[i] < command {
		i++
	}
	// c[i-1] is below the command, so the two points differ unless the command is
	// past the end of the table, where the ratio is over 1 and is cut to 1.
	at := float64(i-1) + min((command-c[i-1])/(c[i]-c[i-1]), 1)
	return minCheck + float64(at/(steps-1)*(2000-minCheck))
}
