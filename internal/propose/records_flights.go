package propose

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// usable says a log can be in a flight: align placed it, the bars let its
// placement through, and its fact is on the record or in this proposal.
func (b *recBuild) usable(k armKey, a events.ArmReport) (reason, detail string) {
	pl, ok := b.places[k]
	if !ok || !a.Placed {
		return ReasonNotPlaced, "align did not place the log"
	}
	if r, d := judgeLog(pl); r != "" {
		return ReasonLogHeld, "the log's placement is held (" + r + "): " + d
	}
	if !b.known[logID(pl.SHA256, pl.Log)] {
		return ReasonLogUnknown, "the log's fact is neither on Anam nor in this proposal"
	}
	return "", ""
}

// heldFlight is a flight Anam holds, by its arms.
type heldFlight struct {
	entry anam.Entry
	id    string
	arms  map[string]bool
}

// flights builds a flight for each pack and matches it to the flights Anam holds
// by the arms they share.
func (b *recBuild) flights() {
	packs := b.in.Align.Packs
	if packs.Status == "disagree" {
		b.hold(TypeFlight, "all packs", ReasonPacksDisagree, packs.Reason, nil)
		b.rr.Flights.Packs, b.rr.Flights.Held = len(packs.List), len(packs.List)
		return
	}
	sets := b.packsOf()
	b.rr.Flights.Packs = len(b.packs)
	b.nameFlights(sets, b.heldFlights())
	for _, rp := range b.packs {
		if rp.id == "" {
			continue
		}
		if err := b.addFlight(rp); err != nil {
			b.hold(TypeFlight, rp.id, "not-measured", err.Error(), nil)
			b.rr.Flights.Held++
			rp.id = ""
			continue
		}
		b.rr.Flights.Proposed++
	}
}

// packsOf reads each pack's arms that can be in a flight, in time order, and
// returns the log ids of each, for the match.
func (b *recBuild) packsOf() []map[string]bool {
	var sets []map[string]bool
	for _, pk := range b.in.Align.Packs.List {
		rp := &recPack{pack: pk}
		set := map[string]bool{}
		for _, ref := range pk.Arms {
			k := armKey{ref.File, ref.Log}
			a, ok := b.arms[k]
			if !ok {
				rp.odd++
				continue
			}
			if reason, _ := b.usable(k, a); reason != "" {
				rp.odd++
				continue
			}
			rp.arms = append(rp.arms, recArm{key: k, logID: logID(b.places[k].SHA256, ref.Log), report: a})
			set[rp.arms[len(rp.arms)-1].logID] = true
		}
		slices.SortStableFunc(rp.arms, func(x, y recArm) int { return cmpInt(x.report.StartMs, y.report.StartMs) })
		b.packs = append(b.packs, rp)
		sets = append(sets, set)
	}
	return sets
}

// heldFlights lists the flights Anam holds, by their arms.
func (b *recBuild) heldFlights() []heldFlight {
	var live []heldFlight
	for _, e := range b.facets.Entries {
		if e.Type != TypeFlight {
			continue
		}
		var p struct {
			ID      string `json:"id"`
			Session string `json:"session_id"`
			Arms    []struct {
				LogID string `json:"log_id"`
			} `json:"arms"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.Session != "session:"+b.in.Session {
			continue
		}
		h := heldFlight{entry: e, id: p.ID, arms: map[string]bool{}}
		for _, a := range p.Arms {
			h.arms[a.LogID] = true
		}
		live = append(live, h)
	}
	return live
}

// nameFlights gives each pack the id of the flight that shares its arms, or one
// built from its number. A name Anam holds for a flight of other arms is not taken
// over, and the pack is held.
func (b *recBuild) nameFlights(sets []map[string]bool, live []heldFlight) {
	liveSets := make([]map[string]bool, len(live))
	liveIDs := make([]string, len(live))
	for i, h := range live {
		liveSets[i], liveIDs[i] = h.arms, h.id
	}
	matched := matchFlights(sets, liveSets, liveIDs)
	for i, rp := range b.packs {
		if len(rp.arms) == 0 {
			rp.why = "no arm of the pack has a placement that is on the record"
			b.hold(TypeFlight, fmt.Sprintf("pack %d", rp.pack.Number), ReasonNoFlight, rp.why, nil)
			b.rr.Flights.Held++
			continue
		}
		if j, ok := matched[i]; ok {
			e := live[j].entry
			rp.id, rp.live = live[j].id, &e
			for a := range sets[i] {
				if live[j].arms[a] {
					rp.share++
				}
			}
			b.rr.Flights.Matched++
			continue
		}
		// The name carries the session, since two sessions of one day each have a pack 1.
		rp.id = fmt.Sprintf("flight:%s-pack-%d", b.in.Session, rp.pack.Number)
		if _, taken := b.live[TypeFlight+"\x00"+rp.id]; taken {
			rp.why = fmt.Sprintf("%s is on Anam for a flight that shares no arm with this pack", rp.id)
			b.hold(TypeFlight, rp.id, ReasonFlightIDTaken, rp.why, nil)
			b.rr.Flights.Held++
			rp.id = ""
			continue
		}
		b.rr.Flights.Minted++
	}
}

// flightFor is the flight of the pack that holds an arm, and false for an arm in
// no pack of a flight that is proposed.
func (b *recBuild) flightFor(k armKey) (*recPack, bool) {
	for _, rp := range b.packs {
		if rp.id == "" {
			continue
		}
		for _, a := range rp.arms {
			if a.key == k {
				return rp, true
			}
		}
	}
	return nil, false
}

// flightAt is the flight a radio event is in: the pack whose power-on is the
// latest not after the instant.
func (b *recBuild) flightAt(atMs int64) (*recPack, bool) {
	var best *recPack
	for _, rp := range b.packs {
		if rp.id == "" || rp.pack.PowerOnMs > atMs {
			continue
		}
		if best == nil || rp.pack.PowerOnMs > best.pack.PowerOnMs {
			best = rp
		}
	}
	return best, best != nil
}

// measureFlight is what the evidence says of a pack: its arms and their roles,
// the first and last instant, the time armed, and the clips the arms fall on.
func (b *recBuild) measureFlight(rp *recPack) Flight {
	var starts, durs []float64
	var end int64
	complete, unknown := true, false
	modes := map[string]bool{}
	fl := Flight{ID: rp.id, SessionID: "session:" + b.in.Session, Pack: wire.Int(int64(rp.pack.Number)),
		Timing: Timing{Basis: "synced", Note: "First arm and last disarm from the blackbox placed on the radio clock."}}
	for _, a := range rp.arms {
		starts = append(starts, float64(a.report.StartMs))
		// The arms are summed as the legacy facts summed them, each to a tenth of a second first.
		durs = append(durs, wire.Round(a.report.DurationS, 1))
		end = max(end, a.report.StartMs+int64(math.Round(a.report.DurationS*1000)))
		switch {
		case a.report.Complete == nil:
			unknown = true
		case !*a.report.Complete:
			complete = false
		}
		if len(a.report.Modes) > 0 {
			for _, m := range a.report.Modes {
				if m != "" && m != "unknown" {
					modes[m] = true
				}
			}
		} else if a.report.Mode != "" && a.report.Mode != "unknown" {
			modes[a.report.Mode] = true
		}
		role := "flight"
		if a.report.Turtle {
			role = "turtle"
		}
		fl.Arms = append(fl.Arms, FlightArm{LogID: a.logID, Role: role})
		fl.Recordings = b.recordingsOf(fl.Recordings, a)
	}
	fl.At = stamp(int64(slices.Min(starts)), b.offset)
	fl.EndedAt = stamp(end, b.offset)
	fl.ArmedS = wire.Fixed(wire.FSum(durs), 1)
	switch {
	case !complete || rp.odd > 0 || b.hasUnplacedArm():
		f := false
		fl.ArmedComplete = &f
	case !unknown:
		t := true
		fl.ArmedComplete = &t
	}
	fl.FlightModes = slices.Sorted(maps.Keys(modes))
	return fl
}

// recordingsOf adds the clips an arm falls on to a flight's recordings, each once,
// at the first arm of the pack it holds.
func (b *recBuild) recordingsOf(have []FlightRecording, a recArm) []FlightRecording {
	for _, c := range b.ev.Clips.Covering(a.key.file, a.key.log, a.report.StartMs, true, a.report.DurationS) {
		rec := "rec:" + idPrefix(c.SHA256)
		if c.Covers == "no-arm" || !b.known[rec] || slices.ContainsFunc(have, func(r FlightRecording) bool { return r.RecordingID == rec }) {
			continue
		}
		have = append(have, FlightRecording{RecordingID: rec, LogID: a.logID, ArmAtS: wire.Fixed(c.ArmAtS, 1), Covers: c.Covers})
	}
	return have
}

func (b *recBuild) addFlight(rp *recPack) error {
	fl := b.measureFlight(rp)
	f, err := toFields(fl)
	if err != nil {
		return err
	}
	fact := &recFact{Type: TypeFlight, ID: rp.id, Pack: &rp.pack, Live: rp.live}
	if rp.live != nil {
		fact.Match = &Match{Type: TypeFlight, ID: rp.id, Basis: "shared arms", Shared: rp.share}
		b.rr.Matches = append(b.rr.Matches, *fact.Match)
	}
	if j, ok := b.meta.Judgement[rp.id]; ok {
		fact.Judgement = &j
	}
	rearm := func(live fields) { b.carryFlightParts(rp.id, &fl, live, f) }
	words := func(j session.Judgement) map[string]string {
		return map[string]string{"summary": j.Summary, "outcome": j.Outcome, "note": j.Note}
	}
	if err := b.settle(fact, f, nil, fieldLists{flightMeasured, flightJudged, nil}, rearm, words); err != nil {
		return err
	}
	b.facts[rp.id] = fact
	b.order = append(b.order, fact)
	return nil
}

// carryFlightParts lets a flight Anam holds keep what a person gave its arms and
// what this run did not measure of them: an arm keeps its role and inference, and
// an arm stays when its log was not read, and a recording stays when its clip
// was not placed in this run. Missing evidence does not mean a link has left.
func (b *recBuild) carryFlightParts(id string, fl *Flight, live, f fields) {
	var held []FlightArm
	_ = json.Unmarshal(live["arms"], &held)
	for i, a := range fl.Arms {
		for _, h := range held {
			if h.LogID == a.LogID {
				fl.Arms[i].Role, fl.Arms[i].Inferred = cmpOr(h.Role, a.Role), h.Inferred
			}
		}
	}
	for _, h := range held {
		if !b.readLog(h.LogID) && !slices.ContainsFunc(fl.Arms, func(a FlightArm) bool { return a.LogID == h.LogID }) {
			fl.Arms = append(fl.Arms, h)
			f.set("armed_s_complete", false)
			b.carry(TypeFlight, "arms", id)
		}
	}
	var recs []FlightRecording
	_ = json.Unmarshal(live["recordings"], &recs)
	for _, r := range recs {
		if !b.placedRecording(r.RecordingID) && !slices.ContainsFunc(fl.Recordings, func(x FlightRecording) bool { return x.RecordingID == r.RecordingID }) {
			fl.Recordings = append(fl.Recordings, r)
			b.carry(TypeFlight, "recordings", id)
		}
	}
	f.set("arms", fl.Arms)
	if len(fl.Recordings) > 0 {
		f.set("recordings", fl.Recordings)
	}
}

func (b *recBuild) placedRecording(id string) bool {
	for _, res := range b.in.Align.Results {
		if "rec:"+idPrefix(res.SHA256) == id && b.ev.Clips.Placed(res.SHA256) {
			return true
		}
	}
	return false
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// hasUnplacedArm says whether align left any blackbox log of the session out of
// the packs, either unplaced or unreadable. While an arm of the session has no
// pack, no pack can claim its armed time is complete.
func (b *recBuild) hasUnplacedArm() bool {
	for _, res := range b.in.Align.Results {
		if res.Job != align.BlackboxJob {
			continue
		}
		if len(res.Unplaced) > 0 {
			return true
		}
		if res.Status != "" && res.Status != align.StatusOK && len(res.Placements) == 0 && len(res.Duplicates) == 0 {
			return true
		}
	}
	return false
}

// readLog includes unplaced arms that the detector read successfully. A read log
// can move packs or fail the placement bars, but its old membership cannot carry.
func (b *recBuild) readLog(id string) bool {
	for _, a := range b.arms {
		if logID(a.SHA256, a.Log) == id {
			return true
		}
	}
	return false
}
