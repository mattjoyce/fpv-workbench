package events

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ReportSchema names the events report in the CLI contract.
const ReportSchema = "workbench.events/1"

// Source is the evidence an event was found in.
type Source struct {
	// Type is "blackbox" for an event found in a flight log and "radio" for one
	// found in a radio log.
	Type   string `json:"type"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	// Log is the blackbox log in the file, counted from one, and zero for a radio
	// log.
	Log int `json:"log,omitempty"`
}

// Values are the numbers an event was judged by. A field that does not apply to
// an event is left out.
type Values struct {
	// Rest is continuous post-impact evidence for a late disarm crash.
	Rest *RestEvidence `json:"rest,omitempty"`
	// Jolts is how many jolts the incident had, JoltG each one's total acceleration
	// in g in time order, PeakG the strongest and WidthMs the width of that one at
	// half its peak.
	Jolts    int       `json:"jolts,omitempty"`
	JoltG    []float64 `json:"jolt_g,omitempty"`
	PeakG    float64   `json:"peak_g,omitempty"`
	WidthMs  *int      `json:"width_ms,omitempty"`
	Throttle *int      `json:"throttle,omitempty"`
	// EndedS is how long after the last jolt the arm ended, for a crash or a
	// landing. End is how the craft lay at the end of the arm, and Start how it lay
	// at the start, for a turtle.
	EndedS *float64 `json:"ended_s,omitempty"`
	End    Attitude `json:"end,omitempty"`
	Start  Attitude `json:"start,omitempty"`
	// From and To are the flight modes of a change.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// LastJoltS is the offset of the last jolt of the incident, in seconds, so that a
	// caller can say where the incident ends as well as where it begins.
	LastJoltS *float64 `json:"last_jolt_s,omitempty"`
	// ArmS is how long the arm was, for a turtle.
	ArmS *float64 `json:"arm_s,omitempty"`
}

// Event is one thing that happened in a flight, found in the logs. It is a value.
type Event struct {
	Class Class `json:"class"`
	// Kind and Severity are Anam's, from the checked table. They are empty for a
	// class Anam has no kind for, and then Proposable is false and the event is
	// never a facts line.
	Kind       string `json:"kind,omitempty"`
	Severity   string `json:"severity,omitempty"`
	Proposable bool   `json:"proposable"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Source     Source `json:"source"`
	// OffsetS is the time since the blackbox log's first frame, or since the radio
	// log's first row.
	OffsetS float64 `json:"offset_s"`
	// At is the event on the radio clock, as text with the zone when the session
	// has one, and AtMs the same instant as in the placements. Placed is false for
	// an event in a log that has no placement, which has neither.
	Placed bool   `json:"placed"`
	At     string `json:"at,omitempty"`
	AtMs   int64  `json:"at_ms,omitempty"`
	// PlacedBy is the method of the log's placement, Confidence its confidence and
	// UncertaintyMs its bound, for an event in a blackbox log.
	PlacedBy      string `json:"placed_by,omitempty"`
	Confidence    string `json:"confidence,omitempty"`
	UncertaintyMs *int64 `json:"uncertainty_ms,omitempty"`
	Values        Values `json:"values"`
	// Clip is the clip the event is in and the second of it, nil when no clip is.
	Clip *ClipRef `json:"clip"`
	// Method and Thresholds say how it was found, so that a reader of the event can
	// show them and a changed threshold is visible. A radio event has no
	// thresholds.
	Method     string  `json:"method"`
	Thresholds *Params `json:"thresholds,omitempty"`
}

// ArmReport is what was found of one arm, whether or not it had an event.
type ArmReport struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Log    int    `json:"log"`
	Placed bool   `json:"placed"`
	Start  string `json:"start,omitempty"`
	// StartMs is the log's first frame on the radio clock, as in a placement, for a
	// placed arm.
	StartMs   int64    `json:"start_ms,omitempty"`
	DurationS float64  `json:"duration_s"`
	From      Attitude `json:"from"`
	To        Attitude `json:"to"`
	Turtle    bool     `json:"turtle"`
	Mode      string   `json:"mode"`
	Modes     []string `json:"modes,omitempty"`
	EndVolts  float64  `json:"end_volts,omitempty"`
	// Complete is whether the log ended cleanly, nil when the cache does not say.
	Complete *bool `json:"complete,omitempty"`
	Events   int   `json:"events"`
}

// Suggestion is a class the detector found and Anam has no kind for. It is for
// Matt to read and never a facts line.
type Suggestion struct {
	Class Class `json:"class"`
	// Found is how many events of the class the session had.
	Found int    `json:"found"`
	Why   string `json:"why"`
}

// Skipped is an input the run could not use, and why.
type Skipped struct {
	File         string `json:"file"`
	Log          int    `json:"log,omitempty"`
	Reason       string `json:"reason"`
	RetryMayHelp bool   `json:"retry_may_help,omitempty"`
}

// Summary counts the events.
type Summary struct {
	Events int `json:"events"`
	// Classes counts events by class, including classes with none, so that a
	// reader sees a count of zero and not an absence.
	Classes map[Class]int `json:"classes"`
	// Proposable is how many events have a kind, and Unplaced how many are in a log
	// with no placement.
	Proposable int `json:"proposable"`
	Unplaced   int `json:"unplaced"`
	// WithClip is how many events have a clip.
	WithClip int `json:"with_clip"`
	Arms     int `json:"arms"`
}

// Definition says which definition the table was checked against.
type Definition struct {
	Type    string `json:"type"`
	Version int    `json:"version"`
}

// Report is the one JSON document the command writes to stdout.
type Report struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	Session string `json:"session"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	// RadioUTCOffset is the radio's zone from the session file, empty when it has
	// none, and then the times are the radio's own clock.
	RadioUTCOffset string `json:"radio_utc_offset,omitempty"`
	Method         string `json:"method"`
	// Thresholds are the detector's, once; each event carries them too.
	Thresholds Params `json:"thresholds"`
	// Definition and Mappings are the class table and what it was checked against.
	Definition  Definition   `json:"definition"`
	Mappings    []Mapping    `json:"mappings"`
	Suggestions []Suggestion `json:"suggestions"`
	Events      []Event      `json:"events"`
	Arms        []ArmReport  `json:"arms"`
	// Duplicates counts blackbox logs left out because they repeat another log.
	Duplicates int       `json:"duplicates"`
	Skipped    []Skipped `json:"skipped"`
	Summary    Summary   `json:"summary"`
	// Clips are the clips that were placed, for a caller that asks how much of an
	// arm one holds (Covering). They are not in the JSON.
	Clips Clips `json:"-"`

	code int
}

// ExitCode follows the CLI contract: 0 for a whole report, 1 when the data was
// not whole (a log would not read) or the table did not match the definition, 2
// for a usage or config mistake or a step that was missed, and 3 for a
// dependency that did not answer.
func (r Report) ExitCode() int { return r.code }

func newReport(version, session string, p Params) Report {
	return Report{Schema: ReportSchema, Version: version, Session: session, Method: Method, Thresholds: p,
		Mappings: []Mapping{}, Suggestions: []Suggestion{}, Events: []Event{}, Arms: []ArmReport{}, Skipped: []Skipped{}}
}

// StoppedReport is the report of a run that stopped before it began, such as one
// whose config would not load: a whole document with no events and the reason.
func StoppedReport(version, session string, err error) Report {
	r := newReport(version, session, DefaultParams())
	r.Error = err.Error()
	return r
}

// stop records why a run ended without a whole report.
func (r *Report) stop(code int, err error) {
	r.OK, r.Error, r.code = false, err.Error(), code
}

// finish orders the events and counts them. Events with an instant come first, in
// time, and those with none after, by log and offset.
func (r *Report) finish(checked Checked) {
	slices.SortStableFunc(r.Events, func(a, b Event) int {
		switch {
		case a.Placed != b.Placed:
			if a.Placed {
				return -1
			}
			return 1
		case a.Placed && a.AtMs != b.AtMs:
			return cmpInt(a.AtMs, b.AtMs)
		}
		if c := strings.Compare(a.Source.File, b.Source.File); c != 0 {
			return c
		}
		if a.Source.Log != b.Source.Log {
			return cmpInt(int64(a.Source.Log), int64(b.Source.Log))
		}
		return cmpInt(int64(a.OffsetS*1000), int64(b.OffsetS*1000))
	})
	s := Summary{Classes: map[Class]int{}, Arms: len(r.Arms), Events: len(r.Events)}
	for _, c := range Classes() {
		s.Classes[c] = 0
	}
	for _, e := range r.Events {
		s.Classes[e.Class]++
		if e.Proposable {
			s.Proposable++
		}
		if !e.Placed {
			s.Unplaced++
		}
		if e.Clip != nil {
			s.WithClip++
		}
	}
	r.Summary = s
	r.Suggestions = []Suggestion{}
	for _, m := range checked.Mappings() {
		if m.Proposable {
			continue
		}
		r.Suggestions = append(r.Suggestions, Suggestion{Class: m.Class, Found: s.Classes[m.Class], Why: m.Why})
	}
	if r.code == 0 {
		r.OK = true
	}
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// clock is a millisecond of the radio's wall clock, read as UTC, as text with the
// session's zone.
func clock(ms int64, offset string) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000") + offset
}

func g1(v float64) string { return fmt.Sprintf("%.1f", v) }
