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

func TestArmedWindowFindsArmedRowsIgnoringBlockedPrefixAndTail(t *testing.T) {
	t.Parallel()
	makeLog := func(rows ...string) traces.Log {
		var strs []string
		idx := map[string]int64{}
		data := make([]int64, len(rows))
		for i, r := range rows {
			v, ok := idx[r]
			if !ok {
				v = int64(len(strs))
				idx[r] = v
				strs = append(strs, r)
			}
			data[i] = v
		}
		return traces.Log{Rows: len(rows), Columns: []traces.Column{{Name: "fm", Type: traces.I32, Strings: strs, Data: data}}}
	}
	for _, tc := range []struct {
		name   string
		l      traces.Log
		lo, hi int
		ok     bool
	}{
		{"normal with ready bookends", makeLog("ANGL*", "ANGL", "ANGL", "ANGL*"), 1, 3, true},
		{"blocked tail", makeLog("ANGL*", "ANGL", "ANGL", "ANGL!", "ANGL!", "ANGL!"), 1, 3, true},
		{"blocked prefix", makeLog("ANGL!", "ANGL!", "ANGL*", "ANGL", "ANGL"), 3, 5, true},
		{"ready only fallback", makeLog("ANGL!", "ANGL*", "ANGL*", "ANGL!"), 1, 3, true},
		{"blocked throughout", makeLog("ANGL!", "ANGL!"), 0, 0, false},
		{"no fm column", traces.Log{Rows: 3}, 0, 0, false},
	} {
		lo, hi, ok := ArmedWindow(tc.l)
		if lo != tc.lo || hi != tc.hi || ok != tc.ok {
			t.Errorf("%s: got (%d, %d, %v), want (%d, %d, %v)", tc.name, lo, hi, ok, tc.lo, tc.hi, tc.ok)
		}
	}
}
