package throttlecurve

import (
	"math"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func header(mid, expo, hover string) traces.Log {
	return traces.Log{Info: map[string]string{"thr_mid": mid, "thr_expo": expo, "thr_hover": hover}}
}

func curve(t *testing.T, mid, expo, hover string) Curve {
	t.Helper()
	c, ok := FromLog(header(mid, expo, hover))
	if !ok {
		t.Fatalf("thr_mid %s, thr_expo %s, thr_hover %s: no curve", mid, expo, hover)
	}
	return c
}

// The craft's two rate profiles, worked out apart from this code by the fpv
// side's script (requests/2026-12-26-throttle-curve-check.py), whose curve
// matched eight TIGHT and two NORMAL logs to a few microseconds.
func TestTheThrottleCurveOfTheHeader(t *testing.T) {
	t.Parallel()
	pulses := []float64{900, 1050, 1300, 1500, 1700, 2000, 2100}
	for name, tc := range map[string]struct {
		mid  string
		want []float64
	}{
		"NORMAL": {"35", []float64{1000, 1000, 1285.23, 1439.37, 1628.49, 2000, 2000}},
		"TIGHT":  {"44", []float64{1000, 1000, 1238.28, 1377.23, 1579.01, 2000, 2000}},
	} {
		c := curve(t, tc.mid, "35", "35")
		for i, p := range pulses {
			if got := c.Command(p); math.Abs(got-tc.want[i]) > 0.01 {
				t.Errorf("%s at %v us = %.2f, want %.2f", name, p, got, tc.want[i])
			}
		}
	}
}

func TestAHeaderWithoutACurveMakesNone(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]traces.Log{
		"no info":      {},
		"no hover":     {Info: map[string]string{"thr_mid": "35", "thr_expo": "35"}},
		"not a number": header("35", "x", "35"),
		"over 100":     header("135", "35", "35"),
	} {
		if _, ok := FromLog(l); ok {
			t.Errorf("%s: made a curve", name)
		}
	}
}

// The ends of thr_mid leave one segment with no width. The firmware then puts
// zero stick at idle and, at thr_mid 100, full stick at thr_hover.
func TestTheThrottleCurveAtTheEndsOfThrMid(t *testing.T) {
	t.Parallel()
	for mid, full := range map[string]float64{"0": 2000, "100": 1350} {
		c := curve(t, mid, "35", "35")
		if low, high := c.Command(1050), c.Command(2000); low != 1000 || math.Abs(high-full) > 0.01 {
			t.Errorf("thr_mid %s: %.2f to %.2f, want 1000 to %.0f", mid, low, high, full)
		}
	}
}

func TestStickUndoesTheCurveAboveMinCheck(t *testing.T) {
	t.Parallel()
	for _, mid := range []string{"0", "35", "44", "100"} {
		for _, expo := range []string{"0", "35", "100"} {
			c := curve(t, mid, expo, "35")
			for pulse := 1051.0; pulse <= 2000; pulse++ {
				if got := c.Stick(c.Command(pulse)); math.Abs(got-pulse) > 1e-6 {
					t.Fatalf("thr_mid %s, thr_expo %s: stick %v comes back as %v", mid, expo, pulse, got)
				}
			}
		}
	}
}

// A centred stick in TIGHT commands 1377, which drawn as it is sits well low.
func TestStickPutsATightHoverBackAtTheCentre(t *testing.T) {
	t.Parallel()
	if got := curve(t, "44", "35", "35").Stick(1377); math.Abs(got-1500) > 1 {
		t.Errorf("command 1377 is stick %.1f, want 1500", got)
	}
}

// The curve is flat up to min_check, and a command outside the table is no
// stick past the ends of its travel.
func TestStickAtTheEndsOfTheCommand(t *testing.T) {
	t.Parallel()
	c := curve(t, "44", "35", "35")
	for command, want := range map[float64]float64{988: 1000, 1000: 1000, 2000: 2000, 2012: 2000} {
		if got := c.Stick(command); math.Abs(got-want) > 1e-6 {
			t.Errorf("command %v is stick %v, want %v", command, got, want)
		}
	}
	if got := c.Stick(1000.001); got < 1050 || got > 1051 {
		t.Errorf("just above the floor is stick %v, want just above min_check", got)
	}
}

// thr_hover 0 and 100 leave a flat half. Every command still has a finite stick
// that gives it back, and it is the lowest one.
func TestStickOnAFlatCurve(t *testing.T) {
	t.Parallel()
	for _, hover := range []string{"0", "100"} {
		c := curve(t, "50", "0", hover)
		for command := 1001.0; command <= 2000; command++ {
			got := c.Stick(command)
			if !(got >= 1050 && got <= 2000) {
				t.Fatalf("thr_hover %s: command %v is stick %v", hover, command, got)
			}
			if back := c.Command(got); math.Abs(back-command) > 1e-6 {
				t.Fatalf("thr_hover %s: command %v is stick %v, which commands %v", hover, command, got, back)
			}
			if got > 1051 && c.Command(got-1) >= command-1e-9 {
				t.Fatalf("thr_hover %s: command %v is stick %v, not the lowest", hover, command, got)
			}
		}
	}
}
