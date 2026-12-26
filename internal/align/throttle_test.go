package align

import (
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/throttlecurve"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// A blackbox log records the curved throttle. With its header the fit compares
// like with like, and without it the middle of the stick is far out.
func TestTheThrottleIsFittedThroughTheCurve(t *testing.T) {
	t.Parallel()
	f := moving(3)
	radio := synthRadio(f, 1_797_053_853_450, 30, true)
	info := map[string]string{"thr_mid": "44", "thr_expo": "35", "thr_hover": "35"}
	c, _ := throttlecurve.FromLog(traces.Log{Info: info})
	stick := f.thr
	f.thr = func(tau float64) float64 { return c.Command(stick(tau)) }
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
