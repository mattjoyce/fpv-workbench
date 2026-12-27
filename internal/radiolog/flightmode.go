package radiolog

import (
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// The radio's flight mode text ends in "!" while arming is refused, in "*" while
// the craft is disarmed and ready, and in neither while it is armed. This file is
// the one place that reads that text.
const (
	suffixBlocked  = "!"
	suffixDisarmed = "*"
)

// Blocked says whether a flight mode text is one of arming refused.
func Blocked(label string) bool { return strings.HasSuffix(label, suffixBlocked) }

// Ready says whether a flight mode text is one of a disarmed craft ready to arm.
func Ready(label string) bool { return strings.HasSuffix(label, suffixDisarmed) }

// Armed says whether a radio log ever armed, as the pairing of a radio log with a
// blackbox log has always read it. It has a flight mode column and a label in it
// that is not empty and does not end in "!". A label that ends in "*" counts, since
// the radio logs that state in the rows around an arm. A blank cell is a label of
// "" and says nothing, so it does not count. A log with no flight mode column, or
// no label, is not armed.
func Armed(l traces.Log) bool {
	fm, ok := l.Column("fm")
	if !ok {
		return false
	}
	for _, s := range fm.Strings {
		if s != "" && !Blocked(s) {
			return true
		}
	}
	return false
}

// NeverArmed says whether a radio log held only rows of arming refused, as the
// legacy script read a blocked arm: it has a flight mode column with labels, and
// every one ends in "!". A blank cell does not end in "!", so a log with one is
// not called blocked, though it is not armed either (Armed). The two are not each
// other's opposite, and the radio log of a blocked arm is the one that is proved
// to be one. A log with no such column or no rows is not said to be blocked.
func NeverArmed(l traces.Log) bool {
	fm, ok := l.Column("fm")
	if !ok || len(fm.Strings) == 0 || l.Rows == 0 {
		return false
	}
	for _, s := range fm.Strings {
		if !Blocked(s) {
			return false
		}
	}
	return true
}

// ArmedWindow returns the half-open row index range [lo, hi) spanning the armed
// portion of a radio log: from the first to the last row whose flight mode is
// neither empty, blocked ("!"), nor disarmed ("*"). When a log has no strictly
// armed row (for instance a brief arm whose only non-blocked rows end in "*"),
// it falls back to the first to last non-blocked non-empty row. It returns false
// when the log has no fm column or no matching row.
func ArmedWindow(l traces.Log) (lo, hi int, ok bool) {
	fm, hasFM := l.Column("fm")
	if !hasFM || len(fm.Data) == 0 {
		return 0, 0, false
	}
	find := func(match func(string) bool) (int, int, bool) {
		first, last := -1, -1
		for i, idx := range fm.Data {
			if idx < 0 || int(idx) >= len(fm.Strings) {
				continue
			}
			if match(fm.Strings[idx]) {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		if first < 0 {
			return 0, 0, false
		}
		return first, last + 1, true
	}
	if lo, hi, ok := find(func(s string) bool { return s != "" && !Blocked(s) && !Ready(s) }); ok {
		return lo, hi, true
	}
	return find(func(s string) bool { return s != "" && !Blocked(s) })
}
