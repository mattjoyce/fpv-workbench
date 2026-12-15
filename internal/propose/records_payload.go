package propose

import "github.com/mattjoyce/fpv-workbench/internal/wire"

// The records file. Flights and events are facts of the source `fpv-records`,
// not of `fpv-analysis`, and a facet's source is part of its identity, so they
// are a second file beside the analysis file (review 1.4 H5). Both are written by
// the one writer, with the same header and the same number spelling.

// SourceRecords is the Anam source of the flights and events. Read live at
// W 498: every one of the 5 flights and 39 events of 12-12 carries it.
const SourceRecords = "fpv-records"

// The Anam types of the records file.
const (
	TypeFlight = "activity.flight"
	TypeEvent  = "activity.flight-event"
)

// RecordTypes lists what the records file holds, in the order it lists them:
// the flights first, since an event names one.
var RecordTypes = []string{TypeFlight, TypeEvent}

// MatchToleranceS is how far apart, in seconds of a log's own clock (or of the
// radio clock for an event that has no log on Anam), a detected event and an
// event on Anam may be for the detector to be taken as seeing the same thing.
// On a log the live offset is compared with the incident's whole span, from its
// first jolt less the tolerance to its last jolt plus it. The risk is regrouping:
// the detector joins jolts within 2 s, so a change of its rules, or of a jolt that
// becomes a pull, moves where an incident begins by more than any placement
// moves it (a better placement moves an instant by milliseconds, and the offsets
// on Anam are rounded to a tenth of a second).
const MatchToleranceS = 0.5

// The fields of an event, by who writes them. A measured field is the evidence's
// and is written every run. A judged field is a person's, or the fact's own when
// it is on Anam: for an event that Anam holds, whatever Anam holds stands, and
// for a new one it starts as the detector's default; in both cases the session
// file's judgement section wins when it names the id. A field that is in neither
// list is a field the workbench does not know, and an event on Anam keeps it.
var (
	eventMeasured = []string{"id", "flight_id", "at", "timing", "log_id", "offset_s", "recording_id", "video_time_s", "duration_s", "values"}
	eventJudged   = []string{"kind", "severity", "title", "detail", "note", "evidence", "inferred"}
	// eventLinks are measured when there is a clip and kept from Anam when there is
	// none this run, since a clip that was not extracted is not a clip that left.
	eventLinks = []string{"recording_id", "video_time_s"}

	flightMeasured = []string{"id", "session_id", "pack", "at", "ended_at", "timing", "armed_s", "armed_s_complete", "arms", "recordings"}
	flightJudged   = []string{"craft", "battery", "flight_modes", "purpose", "outcome", "manoeuvres", "summary", "note", "sync"}
)

// FlightEvent is an activity.flight-event payload as the workbench measures it.
// The judged fields are in it as the detector's default; for an event Anam holds
// they are replaced before the line is written.
type FlightEvent struct {
	ID          string              `json:"id"`
	FlightID    string              `json:"flight_id"`
	At          string              `json:"at"`
	Timing      Timing              `json:"timing"`
	LogID       string              `json:"log_id,omitempty"`
	OffsetS     wire.Num            `json:"offset_s,omitzero"`
	RecordingID string              `json:"recording_id,omitempty"`
	VideoTimeS  wire.Num            `json:"video_time_s,omitzero"`
	DurationS   wire.Num            `json:"duration_s,omitzero"`
	Kind        string              `json:"kind"`
	Severity    string              `json:"severity,omitempty"`
	Title       string              `json:"title"`
	Detail      string              `json:"detail,omitempty"`
	Values      map[string]wire.Num `json:"values,omitempty"`
	Evidence    []string            `json:"evidence,omitempty"`
	Inferred    *bool               `json:"inferred,omitempty"`
	Note        string              `json:"note,omitempty"`
}

// FlightArm is one arm of a pack: a log, and the part it played.
type FlightArm struct {
	LogID    string `json:"log_id"`
	Role     string `json:"role,omitempty"`
	Inferred *bool  `json:"inferred,omitempty"`
}

// FlightRecording is a clip of a pack and where the pack's arm falls on it.
type FlightRecording struct {
	RecordingID string   `json:"recording_id"`
	LogID       string   `json:"log_id,omitempty"`
	ArmAtS      wire.Num `json:"arm_at_s,omitzero"`
	Covers      string   `json:"covers,omitempty"`
}

// Flight is an activity.flight payload as the workbench measures it: one battery
// flown, its arms, and how long they were armed.
type Flight struct {
	ID            string            `json:"id"`
	SessionID     string            `json:"session_id"`
	Pack          wire.Num          `json:"pack,omitzero"`
	At            string            `json:"at"`
	EndedAt       string            `json:"ended_at,omitempty"`
	Timing        Timing            `json:"timing"`
	ArmedS        wire.Num          `json:"armed_s,omitzero"`
	ArmedComplete *bool             `json:"armed_s_complete,omitempty"`
	FlightModes   []string          `json:"flight_modes,omitempty"`
	Arms          []FlightArm       `json:"arms,omitempty"`
	Recordings    []FlightRecording `json:"recordings,omitempty"`
}
