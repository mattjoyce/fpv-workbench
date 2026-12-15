package propose

import "github.com/mattjoyce/fpv-workbench/internal/events"

// RecordsReport is the part of the propose report that is about the records file:
// what the detector found, which of it Anam already holds under an id of its own,
// and what was kept of what a person had changed. The facts of the file are in
// the report's own Summary and Facts, by type, with the analysis facts.
type RecordsReport struct {
	// Source is the Anam source of the file, and File its path below the target
	// root, empty when nothing was proposed.
	Source string `json:"source"`
	// W is the watermark of the read of Anam that the records were matched against.
	W uint64 `json:"anam_w"`
	// Method and Thresholds are the detector's, as in `workbench events`.
	Method          string        `json:"method"`
	Thresholds      events.Params `json:"thresholds"`
	MatchToleranceS float64       `json:"match_tolerance_s"`
	// Definitions are the versions of the two types the payloads were checked
	// against, and the class table was checked against the event's.
	Events  EventCounts  `json:"events"`
	Flights FlightCounts `json:"flights"`
	// Matches lists every event that took an id Anam already holds, and every
	// flight: why an id was kept.
	Matches []Match `json:"matches"`
	// Kept lists the judged fields of events and flights on Anam where the
	// detector's view differs from what Anam holds, which stand (the field, what
	// Anam holds, and what the detector would have said). Nothing here is a
	// supersession: it is the record of what the proposal declined to change.
	Kept []Kept `json:"kept"`
	// NotFound lists the events Anam holds for this session that the detector does
	// not find now. They are left as they are: a retraction is Matt's to make.
	NotFound []NotFound `json:"not_found"`
	// NeedsOK lists the facts where the session file's words change what would
	// be on Anam: a title or summary, new or replacing a default.
	// Review Q4 lets measured facts and events marked inferred go to Anam as they
	// surface, and asks for Matt's word first on a judged title or summary in his
	// name. The records file names each of them in a `// needs-ok:` header line, and
	// the submitter refuses the file without a flag that says Matt agreed.
	NeedsOK []string `json:"needs_ok"`
	// Conflicts are the session file's words that differ from what a person wrote on
	// Anam. Anam's stand and the session file's are not applied.
	Conflicts []Conflict `json:"conflicts"`
	// HeldOnAnam are the events Anam holds that the detector finds and holds back
	// for want of a placement, or a log on the record. They are not "not found".
	HeldOnAnam []HeldOnAnam `json:"held_on_anam"`
	// StaleFile is the path of a records file left from an earlier run, when this run
	// writes no records file (it had no lines, or the write failed). It is left as it
	// is, since the writer never removes a file.
	StaleFile string `json:"stale_file,omitempty"`
	// UnusedJudgement lists the ids in the session file's judgement section that
	// begin `event:` or `flight:` and name no fact of this proposal, so a typo or an
	// id that moved is seen and not silently ignored.
	UnusedJudgement []string `json:"unused_judgement"`
	// Suggestions are the classes the detector found that Anam has no kind for. They
	// are for Matt and are never a facts line.
	Suggestions []events.Suggestion `json:"suggestions"`
}

// EventCounts counts the events of the run.
type EventCounts struct {
	// Detected is every event the detector found, Proposable those of a class with
	// a kind, Proposed those that are lines of the file, and Held those that are
	// not, each with its reason in the report's held list.
	Detected   int `json:"detected"`
	Proposable int `json:"proposable"`
	Proposed   int `json:"proposed"`
	Held       int `json:"held"`
	// Matched took an id Anam holds; Minted were named for their log and offset.
	Matched int `json:"matched"`
	Minted  int `json:"minted"`
}

// FlightCounts counts the packs of the run.
type FlightCounts struct {
	Packs    int `json:"packs"`
	Proposed int `json:"proposed"`
	Held     int `json:"held"`
	Matched  int `json:"matched"`
	Minted   int `json:"minted"`
}

// Match says which id a detected event or a pack took, and why.
type Match struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	// Basis is how the pair was found: "log and offset", "instant and kind" for an
	// event, "shared arms" for a flight. DistanceS is how far apart the event and
	// the one Anam holds are, and Shared how many arms a flight and a pack have in
	// common.
	Basis     string   `json:"basis"`
	DistanceS *float64 `json:"distance_s,omitempty"`
	Shared    int      `json:"shared_arms,omitempty"`
	// Detected names what the detector called the event.
	Detected string `json:"detected,omitempty"`
}

// Kept is the judged fields of one fact that Anam holds where the detector would
// have said otherwise. Fields names them all, and Differ spells out the three that
// say what the event is: its kind, its severity and its title.
type Kept struct {
	Type   string   `json:"type"`
	ID     string   `json:"id"`
	Fields []string `json:"fields"`
	Differ []Differ `json:"differ,omitempty"`
}

// Differ is one field where what Anam holds is not what the detector says.
type Differ struct {
	Field    string `json:"field"`
	Held     string `json:"held"`
	Detector string `json:"detector"`
}

// Conflict is a judged text where the session file and Anam say different things,
// and Anam's was written by a person.
type Conflict struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Field   string `json:"field"`
	Anam    string `json:"anam"`
	Session string `json:"session"`
}

// HeldOnAnam is an event Anam holds that the detector found and did not propose.
type HeldOnAnam struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

// NotFound is an event on Anam that has no detected event now.
type NotFound struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
}
