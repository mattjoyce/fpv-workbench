package align

import (
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// Betaflight's throttle curve (card 3.1b). The radio log holds the stick, and
// the blackbox holds rcCommand after the craft's throttle curve, so the stick is
// taken through the curve the log's own header states before the two are
// compared. This follows initRcProcessing and rcLookupThrottle in
// src/main/fc/rc.c at Betaflight e92c10887. The throttle limit is applied later,
// in the mixer, so it is not in rcCommand.
const (
	// minCheck is Betaflight's default min_check, which the header does not state.
	minCheck = 1050.0
	// throttleSteps is THROTTLE_LOOKUP_LENGTH, the points the firmware samples
	// the curve at and reads back between.
	throttleSteps = 12
)

// throttleCurve is the firmware's lookup table, in microseconds of rcCommand.
type throttleCurve [throttleSteps]float64

// newThrottleCurve builds the table from thr_mid, thr_expo and thr_hover in a
// log's info. It returns false when the header states any of them badly or not at
// all, as firmware before thr_hover does, and the stick is then compared as it is.
func newThrottleCurve(l traces.Log) (throttleCurve, bool) {
	var v [3]float64
	for i, key := range []string{"thr_mid", "thr_expo", "thr_hover"} {
		n, err := strconv.Atoi(l.Info[key])
		if err != nil || n < 0 || n > 100 {
			return throttleCurve{}, false
		}
		v[i] = float64(n) / 100
	}
	mid, expo, hover := v[0], v[1], v[2]
	var c throttleCurve
	for i := range c {
		x := float64(i) / (throttleSteps - 1)
		// Two quadratic Beziers that meet at (mid, hover). Each control point is
		// halfway along in x, so the Bezier's parameter is linear in x.
		x0, x2, y0, y2, cy := 0.0, mid, 0.0, hover, float64(hover*0.5*(1+expo))
		if x > mid || mid == 0 {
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

// command is the rcCommand the firmware makes of a throttle pulse width.
func (c throttleCurve) command(pulse float64) float64 {
	x := (min(max(pulse, minCheck), 2000) - minCheck) / (2000 - minCheck)
	at := float64(x * (throttleSteps - 1))
	i := min(int(at), throttleSteps-2)
	return c[i] + float64((at-float64(i))*(c[i+1]-c[i]))
}
