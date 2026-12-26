package align

import (
	"math"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func header(mid, expo, hover string) traces.Log {
	return traces.Log{Info: map[string]string{"thr_mid": mid, "thr_expo": expo, "thr_hover": hover}}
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
		c, ok := newThrottleCurve(header(tc.mid, "35", "35"))
		if !ok {
			t.Fatalf("%s: no curve", name)
		}
		for i, p := range pulses {
			if got := c.command(p); math.Abs(got-tc.want[i]) > 0.01 {
				t.Errorf("%s at %v us = %.2f, want %.2f", name, p, got, tc.want[i])
			}
		}
	}
}

func TestAHeaderWithoutACurveLeavesTheStickAlone(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]traces.Log{
		"no info":      {},
		"no hover":     {Info: map[string]string{"thr_mid": "35", "thr_expo": "35"}},
		"not a number": header("35", "x", "35"),
		"over 100":     header("135", "35", "35"),
	} {
		if _, ok := newThrottleCurve(l); ok {
			t.Errorf("%s: made a curve", name)
		}
	}
}

// The ends of thr_mid leave one segment with no width. The firmware then puts
// zero stick at idle and, at thr_mid 100, full stick at thr_hover.
func TestTheThrottleCurveAtTheEndsOfThrMid(t *testing.T) {
	t.Parallel()
	for mid, full := range map[string]float64{"0": 2000, "100": 1350} {
		c, ok := newThrottleCurve(header(mid, "35", "35"))
		if !ok {
			t.Fatalf("thr_mid %s: no curve", mid)
		}
		if low, high := c.command(1050), c.command(2000); low != 1000 || math.Abs(high-full) > 0.01 {
			t.Errorf("thr_mid %s: %.2f to %.2f, want 1000 to %.0f", mid, low, high, full)
		}
	}
}

// A blackbox log records the curved throttle. With its header the fit compares
// like with like, and without it the middle of the stick is far out.
func TestTheThrottleIsFittedThroughTheCurve(t *testing.T) {
	t.Parallel()
	f := moving(3)
	radio := synthRadio(f, 1_797_053_853_450, 30, true)
	info := header("44", "35", "35").Info
	c, _ := newThrottleCurve(traces.Log{Info: info})
	stick := f.thr
	f.thr = func(tau float64) float64 { return c.command(stick(tau)) }
	box := synthBox(f, 1, 0.04, 80, 30)

	residual := func(box traces.Log) float64 {
		p, err := newPair(radio, slim(box))
		if err != nil {
			t.Fatal(err)
		}
		found, ok := p.search([]int{throttle})
		if !ok {
			t.Fatal("no fit")
		}
		return p.check(found)[throttle].RMSUs
	}
	raw := residual(box)
	box.Info = info
	curved := residual(box)
	if curved > 3 || raw < 60 {
		t.Errorf("residual through the curve %.1f us, as it is %.1f us", curved, raw)
	}
}
