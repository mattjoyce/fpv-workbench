package propose

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// sessionEvents are the events Anam holds that belong to this session: those of a
// log of its folder, and those that name one of its flights.
func (b *recBuild) sessionEvents(flights map[string]bool) (out []liveAt, entries []anam.Entry) {
	for _, e := range b.facets.Entries {
		if e.Type != TypeEvent {
			continue
		}
		var p struct {
			ID       string   `json:"id"`
			FlightID string   `json:"flight_id"`
			At       string   `json:"at"`
			Kind     string   `json:"kind"`
			LogID    string   `json:"log_id"`
			OffsetS  *float64 `json:"offset_s"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.ID == "" {
			continue
		}
		// An explicit flight in another session outranks a copied log.
		if flight, ok := b.live[TypeFlight+"\x00"+p.FlightID]; ok {
			var owner struct {
				Session string `json:"session_id"`
			}
			if json.Unmarshal(flight.Payload, &owner) != nil || owner.Session != "session:"+b.in.Session {
				continue
			}
		}
		if !flights[p.FlightID] && !b.folder[idSHA(p.LogID)] {
			continue
		}
		l := liveAt{id: p.ID, logID: p.LogID, kind: p.Kind}
		if p.OffsetS != nil {
			l.offsetS, l.hasOffset = *p.OffsetS, true
		}
		if t, err := time.Parse(time.RFC3339Nano, p.At); err == nil {
			l.at, l.hasAt = t, true
		}
		out = append(out, l)
		entries = append(entries, e)
	}
	return out, entries
}

// evCand is an event the detector found that can be proposed: its flight and the
// log it is in.
type evCand struct {
	ev     events.Event
	flight *recPack
	logID  string
	det    detectedAt
}

// eventsOf builds an event for each one the detector found that can be proposed.
func (b *recBuild) eventsOf() {
	b.rr.Events.Detected = len(b.ev.Events)
	b.nameEvents(b.candidates())
}

// candidates are the events that can be proposed: those of a class with a kind,
// in a log that is placed and let through, on the record, in a pack that has a
// flight. The others are held with their reason.
func (b *recBuild) candidates() []*evCand {
	var cands []*evCand
	for i := range b.ev.Events {
		e := b.ev.Events[i]
		if !e.Proposable {
			continue
		}
		b.rr.Events.Proposable++
		c := &evCand{ev: e}
		var k armKey
		what := fmt.Sprintf("%s in %s", e.Class, e.Source.File)
		if e.Source.Type == "blackbox" {
			k = armKey{e.Source.File, e.Source.Log}
			c.logID = logID(e.Source.SHA256, e.Source.Log)
			what = fmt.Sprintf("%s in %s log %d at %.1f s", e.Class, e.Source.File, e.Source.Log, e.OffsetS)
		} else {
			c.logID = "txlog:" + idPrefix(e.Source.SHA256)
		}
		if reason, detail := b.eventHeld(e, k, c.logID); reason != "" {
			b.hold(TypeEvent, what, reason, detail, &e)
			b.heldDets = append(b.heldDets, heldDet{det: detectedAt{logID: c.logID, kind: e.Kind, offsetS: e.OffsetS, lastS: lastJolt(e)}, held: recHeld{Type: TypeEvent, ID: what, Reason: reason, Detail: detail, Detected: &e}})
			continue
		}
		var ok bool
		if e.Source.Type == "blackbox" {
			c.flight, ok = b.flightFor(k)
		} else {
			c.flight, ok = b.flightAt(e.AtMs)
		}
		if !ok {
			b.hold(TypeEvent, what, ReasonNoFlight, "no flight is proposed for the pack the event is in", &e)
			b.heldDets = append(b.heldDets, heldDet{det: detectedAt{logID: c.logID, kind: e.Kind, offsetS: e.OffsetS, lastS: lastJolt(e)}, held: recHeld{Type: TypeEvent, ID: what, Reason: ReasonNoFlight, Detail: "no flight is proposed for the pack the event is in", Detected: &e}})
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, stamp(e.AtMs, b.offset))
		c.det = detectedAt{logID: c.logID, kind: e.Kind, offsetS: e.OffsetS, lastS: lastJolt(e), at: at, placed: true}
		cands = append(cands, c)
	}
	return cands
}

// heldDet is an event the detector found and held back, and where it is.
type heldDet struct {
	det  detectedAt
	held recHeld
}

// lastJolt is where an incident ends: its last jolt, or its only one.
func lastJolt(e events.Event) float64 {
	if e.Values.LastJoltS != nil {
		return *e.Values.LastJoltS
	}
	return e.OffsetS
}

// eventHeld says why an event cannot be proposed, whatever flight it is in: its
// log has no placement, the placement is held by the bars (a log's events rest on
// the time its fact claims, so no more), or the log is not on the record.
func (b *recBuild) eventHeld(e events.Event, k armKey, log string) (reason, detail string) {
	if !e.Placed {
		return ReasonNotPlaced, "its log has no placement, so the event has no instant"
	}
	if pl, ok := b.places[k]; ok && e.Source.Type == "blackbox" {
		if r, d := judgeLog(pl); r != "" {
			return ReasonLogHeld, "the log's placement is held (" + r + "): " + d
		}
	}
	if !b.known[log] {
		return ReasonLogUnknown, log + " is neither on Anam nor in this proposal"
	}
	return "", ""
}

// nameEvents gives each candidate the id of the event Anam holds at its place, or
// one built from its log and offset, and builds the events.
func (b *recBuild) nameEvents(cands []*evCand) {
	flights := map[string]bool{}
	for _, rp := range b.packs {
		if rp.id != "" {
			flights[rp.id] = true
		}
	}
	liveEvs, entries := b.sessionEvents(flights)
	dets := make([]detectedAt, len(cands))
	for i, c := range cands {
		dets[i] = c.det
	}
	pairs := matchEvents(dets, liveEvs, MatchToleranceS)
	used, taken := map[string]bool{}, map[int]bool{}
	for _, p := range pairs {
		taken[p.live] = true
	}
	for i, c := range cands {
		e := c.ev
		fact := &recFact{Type: TypeEvent, Detected: &e, Pack: &c.flight.pack}
		if p, ok := pairs[i]; ok {
			if !p.sameKind {
				// The same place and not the same thing: a leading jolt that is now a pull,
				// say. Giving it the id would make one fact of two events, and minting
				// beside it would make two of one, so it is held for a person.
				id := liveEvs[p.live].id
				b.hold(TypeEvent, id, ReasonKindDiffers, fmt.Sprintf("the detector now finds a %s (kind %s) where Anam holds an event of kind %s, so it is not proposed under that id or another", e.Class, e.Kind, liveEvs[p.live].kind), &e)
				b.heldLive[id] = recHeld{Type: TypeEvent, ID: id, Reason: ReasonKindDiffers, Detail: "the detector finds a " + string(e.Class) + " at its place, not an event of its kind", Detected: &e}
				b.rr.HeldOnAnam = append(b.rr.HeldOnAnam, HeldOnAnam{ID: id, Reason: ReasonKindDiffers, Detail: b.heldLive[id].Detail})
				continue
			}
			fact.ID, fact.Live = liveEvs[p.live].id, &entries[p.live]
			d := math.Round(p.distance*1000) / 1000
			fact.Match = &Match{Type: TypeEvent, ID: fact.ID, Basis: p.basis, DistanceS: &d, Detected: string(e.Class)}
		} else {
			fact.ID = mintEventID(b.in.Session[:10], e.Source, e.Kind, int64(math.Round(e.OffsetS*1000)))
			if _, onAnam := b.live[TypeEvent+"\x00"+fact.ID]; onAnam || used[fact.ID] {
				b.hold(TypeEvent, fact.ID, ReasonIDClash, "another event has this id already: either Anam holds it for something the detector did not match, or two detected events are at the same millisecond of one log", &e)
				continue
			}
		}
		if used[fact.ID] {
			b.hold(TypeEvent, fact.ID, ReasonIDClash, "two detected events took this id", &e)
			continue
		}
		used[fact.ID] = true
		if j, ok := b.meta.Judgement[fact.ID]; ok {
			fact.Judgement = &j
		}
		if err := b.addEvent(fact, c.flight.id, c.logID); err != nil {
			b.hold(TypeEvent, fact.ID, "not-measured", err.Error(), &e)
			continue
		}
		if fact.Match != nil {
			b.rr.Events.Matched++
			b.rr.Matches = append(b.rr.Matches, *fact.Match)
		} else {
			b.rr.Events.Minted++
		}
		b.rr.Events.Proposed++
	}
	b.rr.Events.Held = b.rr.Events.Proposable - b.rr.Events.Proposed
	b.reportUnmatched(liveEvs, entries, taken)
}

func (b *recBuild) reportUnmatched(liveEvs []liveAt, entries []anam.Entry, taken map[int]bool) {
	b.holdLive(liveEvs, taken)
	for j, l := range liveEvs {
		if !taken[j] && b.heldLive[l.id].ID == "" {
			if l.logID == "" {
				h := recHeld{Type: TypeEvent, ID: l.id, Reason: ReasonLogNotNamed, Detail: "the event names no log and cannot be matched to a measured event in this run"}
				b.heldLive[l.id] = h
				b.rr.HeldOnAnam = append(b.rr.HeldOnAnam, HeldOnAnam{ID: l.id, Reason: h.Reason, Detail: h.Detail})
				continue
			}
			var p struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(entries[j].Payload, &p)
			b.rr.NotFound = append(b.rr.NotFound, NotFound{ID: l.id, Kind: l.kind, Title: p.Title})
		}
	}
}

// holdLive says which of the events Anam holds, that nothing proposed took, stand
// where the detector found an event and held it back: they are held, and not
// events the detector no longer finds.
func (b *recBuild) holdLive(liveEvs []liveAt, taken map[int]bool) {
	var rest []liveAt
	for j, l := range liveEvs {
		if !taken[j] && b.heldLive[l.id].ID == "" {
			rest = append(rest, l)
		}
	}
	dets := make([]detectedAt, len(b.heldDets))
	for i, h := range b.heldDets {
		dets[i] = h.det
	}
	for i, p := range matchEvents(dets, rest, MatchToleranceS) {
		l := rest[p.live]
		h := b.heldDets[i].held
		h.ID = l.id
		b.heldLive[l.id] = h
		b.rr.HeldOnAnam = append(b.rr.HeldOnAnam, HeldOnAnam{ID: l.id, Reason: h.Reason, Detail: h.Detail})
	}
}

// mintEventID names a new event for its log and its offset in the log's own
// clock, which no better alignment and no better classifier can change (review Q3,
// Matt, 2026-12-13): event:<date>-<12 hex of the log>-<offset in ms>. A log after
// the first of its file carries its number too, since the twelve digits are the
// file's and two turtles at the start of two logs of one file would be one id.
// An arm, a disarm and a turtle flip carry their kind after the offset, since an
// arm is at the same millisecond as the turtle that started on its back. The id of
// every other kind is what it was, so events already on Anam keep theirs when a
// class is added, and no id depends on what else was found or in what order.
func mintEventID(date string, src events.Source, kind string, offsetMs int64) string {
	id := fmt.Sprintf("event:%s-%s-%d", date, idPrefix(src.SHA256), offsetMs)
	if src.Type == "blackbox" && src.Log > 1 {
		id = fmt.Sprintf("event:%s-%s-%d-%d", date, idPrefix(src.SHA256), src.Log, offsetMs)
	}
	if events.SeparateKind(kind) {
		id += "-" + kind
	}
	return id
}

// eventValues are the numbers of an event as Anam spells them: a pull's strength
// is `g` and every other impact's is `peak_g`, as the 12-12 events have them.
func eventValues(e events.Event) map[string]wire.Num {
	var v map[string]wire.Num
	switch e.Class {
	case events.Crash, events.Landing, events.Knock, events.Takeoff:
		v = map[string]wire.Num{"jolts": wire.Int(int64(e.Values.Jolts)), "peak_g": wire.Fixed(e.Values.PeakG, 1)}
	case events.Pull:
		v = map[string]wire.Num{"g": wire.Fixed(e.Values.PeakG, 1)}
	default:
		return nil
	}
	if e.Values.WidthMs != nil {
		v["width_ms"] = wire.Int(int64(*e.Values.WidthMs))
	}
	if r := e.Values.Rest; r != nil {
		v["ended_s"] = wire.Fixed(*e.Values.EndedS, 1)
		v["rest_start_s"] = wire.Fixed(r.StartS, 3)
		v["rest_s"] = wire.Fixed(r.DurationS, 3)
		v["rest_z_min_g"] = wire.Fixed(r.ZMinG, 3)
		v["rest_z_max_g"] = wire.Fixed(r.ZMaxG, 3)
		v["rest_throttle_max"] = wire.Int(int64(r.ThrottleMax))
		if r.GyroMaxDPS != nil {
			v["rest_gyro_max_dps"] = wire.Fixed(*r.GyroMaxDPS, 1)
		}
	}
	return v
}

// measureEvent is what the evidence says of an event, and the detector's default
// for the fields a person may judge.
func (b *recBuild) measureEvent(id, flightID, log string, e events.Event) FlightEvent {
	ev := FlightEvent{ID: id, FlightID: flightID, At: stamp(e.AtMs, b.offset), LogID: log, OffsetS: wire.Fixed(e.OffsetS, 1),
		Kind: e.Kind, Severity: e.Severity, Title: cmpOr(e.Title, strings.ReplaceAll(e.Kind, "-", " ")), Detail: e.Detail, Values: eventValues(e)}
	if e.Source.Type == "blackbox" {
		ev.Timing = Timing{Basis: "inherited"}
		ev.Evidence = []string{"blackbox"}
	} else {
		ev.Timing = Timing{Basis: "device-clock", Note: "Radio log first row."}
		ev.Evidence = []string{"radio-log"}
	}
	// What the workbench found in the accelerometer is read into the evidence, and
	// not seen in it (review Q4: it goes to Anam marked inferred, for Matt to correct
	// by supersession). A radio log that logged the arm refused is the record's own,
	// and an arm or a disarm is the first or last frame of a log, read and not classed.
	if e.Class != events.Blocked && e.Class != events.Armed && e.Class != events.Disarmed {
		yes := true
		ev.Inferred, ev.Note = &yes, inferredNote()
	}
	if e.Values.ArmS != nil {
		ev.DurationS = wire.Fixed(*e.Values.ArmS, 1)
	}
	if e.Clip != nil {
		if rec := "rec:" + idPrefix(e.Clip.SHA256); b.known[rec] {
			ev.RecordingID, ev.VideoTimeS = rec, wire.Fixed(e.Clip.TimeS, 1)
		}
	}
	return ev
}

func (b *recBuild) addEvent(f *recFact, flightID, log string) error {
	m, err := toFields(b.measureEvent(f.ID, flightID, log, *f.Detected))
	if err != nil {
		return err
	}
	defaults := fields{}
	for _, k := range eventJudged {
		if v, ok := m[k]; ok {
			defaults[k] = v
		}
	}
	words := func(j session.Judgement) map[string]string {
		return map[string]string{"title": j.Title, "detail": j.Summary, "note": j.Note}
	}
	if err := b.settle(f, m, defaults, fieldLists{eventMeasured, eventJudged, eventLinks}, func(live fields) {
		if refreshLateCrash(*f.Detected, live) {
			for _, k := range []string{"severity", "title", "detail", "note"} {
				live[k] = defaults[k]
			}
		}
	}, words); err != nil {
		return err
	}
	if f.Live != nil {
		f.Kept = b.kept(f, defaults)
	}
	b.facts[f.ID] = f
	b.order = append(b.order, f)
	return nil
}

// kept lists what Anam holds in the judged fields that the detector would have
// said otherwise, so that a reader sees where a person's word stood against the
// evidence, and what the identity-bearing ones (kind, severity, title) are. It
// compares what Anam holds, and not what the session file then says.
func (b *recBuild) kept(f *recFact, defaults fields) *Kept {
	var live fields
	if json.Unmarshal(f.Live.Payload, &live) != nil {
		return nil
	}
	k := &Kept{Type: f.Type, ID: f.ID, Fields: []string{}}
	for _, name := range eventJudged {
		held, hasHeld := live[name]
		if final, ok := f.Fields[name]; ok != hasHeld || !bytes.Equal(final, held) {
			continue
		}
		def, hasDef := defaults[name]
		if hasHeld == hasDef && bytes.Equal(held, def) {
			continue
		}
		if name == "note" && hasHeld && hasDef && inferredByWorkbench(jtext(held)) && inferredByWorkbench(jtext(def)) {
			// The workbench's own untouched note under an earlier detector method.
			// Nobody's word stands in it, so it is not kept against the detector.
			continue
		}
		k.Fields = append(k.Fields, name)
		if name == "kind" || name == "severity" || name == "title" {
			k.Differ = append(k.Differ, Differ{Field: name, Held: string(unquote(held)), Detector: string(unquote(def))})
		}
	}
	if len(k.Fields) == 0 {
		return nil
	}
	return k
}

func unquote(raw json.RawMessage) []byte {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []byte(s)
	}
	return raw
}

// refreshLateCrash replaces only an inferred v1 knock's exact machine defaults.
// A human note, title, detail, severity or evidence blocks the refresh. Its id
// has already been matched by evidence and never changes with the class.
func refreshLateCrash(e events.Event, live fields) bool {
	if e.Class != events.Crash || e.Values.Rest == nil {
		return false
	}
	prefix, _, ok := strings.Cut(e.Detail, ", then stayed down")
	if !ok {
		return false
	}
	expected := map[string]string{
		"kind": "crash", "severity": "minor", "title": "knock, flew on",
		"detail": prefix + ", then flying went on.",
		"note":   "Classed from the accelerometer by workbench events (accelerometer-jolts/1); not yet checked on video.",
	}
	for k, v := range expected {
		if jtext(live[k]) != v {
			return false
		}
	}
	var inferred bool
	var evidence []string
	return json.Unmarshal(live["inferred"], &inferred) == nil && inferred &&
		json.Unmarshal(live["evidence"], &evidence) == nil && len(evidence) == 1 && evidence[0] == "blackbox"
}

// inferredByWorkbench says a note is the default the workbench writes on an event
// nobody has looked at, under any version of its detector method. The 12-12
// script's notes do not match, so they are still listed as kept.
func inferredByWorkbench(note string) bool {
	return inferredNotePattern.MatchString(note)
}

var inferredNotePattern = regexp.MustCompile(`^Classed from the accelerometer by workbench events \(accelerometer-jolts/[0-9]+\); not yet checked on video\.$`)
