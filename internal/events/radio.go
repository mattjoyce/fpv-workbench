package events

import (
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// MethodRadio names the rules that read events from a radio log. They have no
// thresholds: a blocked arm is a whole log with its flight mode marked
// arming-disabled, and a mode change is a different name between two armed rows.
const MethodRadio = "radio-fm/1"

// The radio's flight mode text ends in "!" while arming is refused, in "*" while
// the craft is disarmed and ready, and in neither while it is armed.
const (
	suffixBlocked  = "!"
	suffixDisarmed = "*"
)

// NeverArmed says whether a radio log never armed: it has flight modes and every one
// is marked arming-disabled. A log with no flight mode column is not called
// blocked, since nothing in it says so.
func NeverArmed(l traces.Log) bool {
	fm, ok := l.Column("fm")
	if !ok || len(fm.Strings) == 0 || l.Rows == 0 {
		return false
	}
	for _, s := range fm.Strings {
		if !strings.HasSuffix(s, suffixBlocked) {
			return false
		}
	}
	return true
}

// FMChange is a change of the flight mode between two armed rows of a radio
// log.
type FMChange struct {
	// AtMs is the first row with the new mode, in the radio log's own clock as the
	// traces have it: milliseconds of the radio's wall clock read as UTC.
	AtMs     int64
	From, To string
}

// FMChanges lists the changes of flight mode while armed. Rows that are not
// armed (blocked or disarmed) are not part of a change, so a disarm is not one.
func FMChanges(l traces.Log) []FMChange {
	fm, ok := l.Column("fm")
	clock, okClock := l.Column("time_ms")
	if !ok || !okClock {
		return nil
	}
	var out []FMChange
	prev := ""
	for i := range l.Rows {
		v := fm.Data[i]
		if v == traces.Missing || v < 0 || int(v) >= len(fm.Strings) {
			continue
		}
		name := fm.Strings[v]
		if strings.HasSuffix(name, suffixBlocked) || strings.HasSuffix(name, suffixDisarmed) {
			prev = "" // a new arm starts a mode and does not change one
			continue
		}
		if prev != "" && name != prev {
			out = append(out, FMChange{AtMs: clock.Data[i], From: prev, To: name})
		}
		prev = name
	}
	return out
}
