package radiolog

import (
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func modeLog(rows int, labels ...string) traces.Log {
	return traces.Log{Rows: rows, Columns: []traces.Column{{Name: "fm", Type: traces.I32, Strings: labels, Data: make([]int64, rows)}}}
}

func TestTheRadiosFlightModeTextIsReadInOnePlace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		l            traces.Log
		armed, never bool
	}{
		{"armed", modeLog(3, "AIR*", "AIR"), true, false},
		{"ready only", modeLog(3, "AIR*"), true, false}, // a label that is not blocked has always paired the log
		{"armed then blocked", modeLog(3, "AIR!", "AIR"), true, false},
		{"blocked throughout", modeLog(3, "AIR!"), false, true},
		{"no rows", modeLog(0), false, false},
		// A blank cell says nothing. It is not armed, as align has always read it,
		// and it is not blocked, as the script read it.
		{"blank only", modeLog(3, ""), false, false},
		{"blank and blocked", modeLog(3, "", "AIR!"), false, false},
		{"blank and armed", modeLog(3, "", "AIR"), true, false},
		{"no mode column", traces.Log{Rows: 3}, false, false},
	} {
		if got := Armed(c.l); got != c.armed {
			t.Errorf("%s: armed %v", c.name, got)
		}
		if got := NeverArmed(c.l); got != c.never {
			t.Errorf("%s: never armed %v", c.name, got)
		}
	}
	if !Blocked("AIR!") || Blocked("AIR*") || !Ready("AIR*") || Ready("AIR") {
		t.Error("the suffixes are read the wrong way")
	}
}
