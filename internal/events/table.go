// Package events finds a session's flight events in its decoded logs: the jolts
// a craft took, how each arm ended, the arms that began upside down, the radio
// logs that never armed and the changes of flight mode. It is the Go port of
// scripts/flight_events.py with what 12-12 taught it, and it reads only what
// extract and align left in the cache.
//
// The detector's words (knock, takeoff, pull, blocked) are not Anam's. The one
// place that pairs them is the table in this file, and the live definition of
// activity.flight-event is what the table is checked against before a report
// leaves the package.
package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Type is the Anam type events are facts of.
const Type = "activity.flight-event"

// Class is what the detector calls an event. It is not an Anam kind.
type Class string

// The classes the detector gives.
const (
	// Crash is the incident that ends an arm, when the craft ends not upright.
	Crash Class = "crash"
	// Landing is the incident that ends an arm, when the craft ends upright.
	Landing Class = "landing"
	// Knock is a jolt over the threshold after which flying went on.
	Knock Class = "knock"
	// Takeoff is a jolt in the first seconds of an arm, after which flying went on.
	Takeoff Class = "takeoff"
	// Pull is a jolt wider than a pull's width at half its peak: sustained g in a
	// manoeuvre, not an impact.
	Pull Class = "pull"
	// Armed is the start of a blackbox log, the moment the craft armed.
	Armed Class = "arm"
	// Disarmed is the end of a blackbox log, the moment the craft disarmed. It sits
	// beside the crash or landing that ends the same arm and does not replace it.
	Disarmed Class = "disarm"
	// Turtle is an arm that began with the craft on its back.
	Turtle Class = "turtle"
	// TurtleFlip is a jolt in a turtle arm, the craft flipping back over.
	TurtleFlip Class = "turtle-flip"
	// Blocked is a radio log that never armed.
	Blocked Class = "blocked"
	// ModeChange is a change of flight mode in a radio log.
	ModeChange Class = "mode-change"
)

// mapping is one row of the table: what Anam calls a class, and why.
type mapping struct {
	class Class
	// kind and severity are Anam's. A class Anam has no kind for has neither.
	kind, severity string
	// why says what the pairing rests on, or for a class with no kind, why none
	// fits and what would.
	why string
	// awaits marks a row whose kind the live definition may not name yet. While
	// the definition lacks the kind the row is not proposable and says so; it does
	// not stop the run. Only the rows Anam was asked to add carry it.
	awaits bool
}

// table is the one place the detector's words meet Anam's. A row with no kind
// is never a facts line: it is a suggestion for Matt, in the report. The pairs
// for the first six rows are the ones the 12-12 events went to Anam with
// (work/2026-12-12/build_facts.py, lines 85 to 116, read through the 39 live
// facets at W 453). Nothing else in this package names a kind.
var table = []mapping{
	{Crash, "crash", "major", "the arm ended within seconds of a jolt with the craft not upright; Anam holds these as crash, major", false},
	{Landing, "landing", "info", "the arm ended within seconds of a jolt with the craft upright; Anam holds these as landing, info", false},
	{Knock, "crash", "minor", "12-12 precedent: a jolt after which flying went on went to Anam as crash, minor; no kind says an impact that was flown on from", false},
	{Takeoff, "crash", "minor", "12-12 precedent: a bump in the first seconds went to Anam as crash, minor; failed-takeoff means the craft did not leave", false},
	{Pull, "manoeuvre", "info", "sustained g over 150 ms is a hard manoeuvre, not an impact", false},
	{Turtle, "turtle", "info", "an arm that began on its back, which the pilot then flipped over", false},
	{TurtleFlip, "turtle-flip", "info", "the jolt of the flip itself in an arm that began on its back; Matt accepted it as an event of its own, sitting near the arm's turtle event, on 20 Dec", true},
	{Armed, "arm", "info", "the first frame of a blackbox log, the moment the craft armed; Matt asked on 20 Dec for each arm to be an event of its own", true},
	{Disarmed, "disarm", "info", "the last frame of a blackbox log, the moment the craft disarmed; it sits beside the crash or landing that ends the same arm and does not replace it", true},
	{Blocked, "rearm-attempt", "info", "the radio logged a whole run with the arm refused", false},
	{ModeChange, "", "", "Anam has no kind for a change of flight mode; the mode is in the flight's own fact, a kind such as mode-change would put the change on the timeline", false},
}

// SeparateKind says a kind is one the table gave to a class that waits for the
// definition (arm, disarm, turtle-flip). Such an event sits beside another at the
// same place, a disarm beside the landing that ends the same arm, so a caller that
// pairs events by place must never pair one of these with an event of another kind.
func SeparateKind(kind string) bool {
	for _, m := range table {
		if m.awaits && m.kind == kind {
			return true
		}
	}
	return false
}

// Mapping is a row of the table as the report shows it.
type Mapping struct {
	Class    Class  `json:"class"`
	Kind     string `json:"kind,omitempty"`
	Severity string `json:"severity,omitempty"`
	// Proposable is true for a class with a kind. Only those can become a facts
	// line.
	Proposable bool `json:"proposable"`
	// Awaits is the kind a class is waiting for the definition to name, for a row
	// that may wait and whose kind the definition lacks. Kind and Severity are then
	// empty, since no facts line may carry a kind Anam would refuse.
	Awaits string `json:"awaits,omitempty"`
	Why    string `json:"why"`
}

// Classes lists the classes of the table, in its order.
func Classes() []Class {
	out := make([]Class, len(table))
	for i, m := range table {
		out[i] = m.class
	}
	return out
}

// Checked is the table as it stood against a definition: every class with the
// kind and severity it has, and the definition version they were checked
// against. A Checked is the only way to a kind, so no event can carry one the
// definition did not name.
type Checked struct {
	// Definition is the version of activity.flight-event the table was checked
	// against.
	Definition int
	rows       map[Class]Mapping
	order      []Class
}

// Mappings lists the checked rows, in the table's order.
func (c Checked) Mappings() []Mapping {
	out := make([]Mapping, 0, len(c.order))
	for _, k := range c.order {
		out = append(out, c.rows[k])
	}
	return out
}

// Kind gives a class's kind and severity, and false for a class with none (or
// one the table does not hold).
func (c Checked) Kind(class Class) (kind, severity string, ok bool) {
	m, ok := c.rows[class]
	if !ok || !m.Proposable {
		return "", "", false
	}
	return m.Kind, m.Severity, true
}

// ErrTable means the table holds a kind or a severity the definition does not
// name, or a row that is half filled. It is the table's fault and the data's
// exit: a report with a kind Anam would refuse is never written.
var ErrTable = errors.New("the class table does not match the definition")

// Check reads the kind and severity enumerations out of the schema of a
// definition of activity.flight-event and holds the table to them. It returns the
// checked table, or ErrTable naming every class that is wrong. A row that may wait
// (the three Anam was asked to add) whose kind the definition lacks is not wrong:
// it is reported as not proposable, with the kind it waits for, and the rest of the
// table still holds. Its severity must still be one the definition names.
func Check(version int, schema []byte) (Checked, error) {
	var s struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return Checked{}, fmt.Errorf("the schema of %s is not JSON: %w", Type, err)
	}
	kinds, severities := s.Properties["kind"].Enum, s.Properties["severity"].Enum
	if len(kinds) == 0 || len(severities) == 0 {
		return Checked{}, fmt.Errorf("%w: the schema of %s names no kind or no severity", ErrTable, Type)
	}
	c := Checked{Definition: version, rows: map[Class]Mapping{}}
	var bad []string
	for _, m := range table {
		waiting := m.awaits && m.kind != "" && !slices.Contains(kinds, m.kind)
		switch {
		case waiting && m.severity != "" && !slices.Contains(severities, m.severity):
			bad = append(bad, fmt.Sprintf("%s: severity %q is not one of %s", m.class, m.severity, strings.Join(severities, ", ")))
		case waiting:
			// Not a mistake of the table: the definition has not caught up.
		case (m.kind == "") != (m.severity == ""):
			bad = append(bad, fmt.Sprintf("%s has a kind or a severity but not both", m.class))
		case m.kind != "" && !slices.Contains(kinds, m.kind):
			bad = append(bad, fmt.Sprintf("%s: kind %q is not one of %s", m.class, m.kind, strings.Join(kinds, ", ")))
		case m.severity != "" && !slices.Contains(severities, m.severity):
			bad = append(bad, fmt.Sprintf("%s: severity %q is not one of %s", m.class, m.severity, strings.Join(severities, ", ")))
		}
		if _, dup := c.rows[m.class]; dup {
			bad = append(bad, fmt.Sprintf("%s is in the table twice", m.class))
		}
		row := Mapping{Class: m.class, Kind: m.kind, Severity: m.severity, Proposable: m.kind != "", Why: m.why}
		if waiting {
			row = Mapping{Class: m.class, Awaits: m.kind,
				Why: fmt.Sprintf("not proposable yet: the definition of %s (version %d) does not name the kind %q, and this class waits for it; %s", Type, version, m.kind, m.why)}
		}
		c.rows[m.class] = row
		c.order = append(c.order, m.class)
	}
	if len(bad) > 0 {
		return Checked{}, fmt.Errorf("%w (definition version %d): %s", ErrTable, version, strings.Join(bad, "; "))
	}
	return c, nil
}
