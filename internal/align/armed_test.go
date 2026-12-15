package align

import (
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// A blank flight mode cell is a label of "" and says nothing, so it never made a
// radio log armed. A radio log of blank cells is not paired with a blackbox log.
func TestARadioLogWithBlankFlightModeCellsIsNotArmed(t *testing.T) {
	t.Parallel()
	mode := func(labels ...string) traces.Log {
		return traces.Log{Rows: 3, Columns: []traces.Column{{Name: "fm", Type: traces.I32, Strings: labels, Data: make([]int64, 3)}}}
	}
	for name, c := range map[string]struct {
		l    traces.Log
		want bool
	}{
		"blank":             {mode(""), false},
		"blank and blocked": {mode("", "AIR!"), false},
		"blank and armed":   {mode("", "AIR"), true},
		"ready":             {mode("AIR*"), true},
		"blocked":           {mode("AIR!"), false},
	} {
		if got := armed(c.l); got != c.want {
			t.Errorf("%s: armed %v, want %v", name, got, c.want)
		}
	}
}
