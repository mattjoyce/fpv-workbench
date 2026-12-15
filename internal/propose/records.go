package propose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the zone must not depend on the machine

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// The reasons an event or a flight is held and not proposed.
const (
	ReasonNotPlaced     = "not-placed"
	ReasonLogHeld       = "log-held"
	ReasonNoFlight      = "no-flight"
	ReasonLogUnknown    = "log-not-on-record"
	ReasonIDClash       = "id-clash"
	ReasonFlightIDTaken = "flight-id-taken"
	ReasonPacksDisagree = "packs-disagree"
)

// The default note of an event the workbench found and nobody has looked at.
func inferredNote() string {
	return "Classed from the accelerometer by workbench events (" + events.Method + "); not yet checked on video."
}

// fields is a payload as a map of raw members: the lexeme of every number stays
// as it was written, which is what the hash is of.
type fields map[string]json.RawMessage

func toFields(v any) (fields, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var f fields
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	return f, nil
}

func (f fields) text(k string) string {
	var s string
	_ = json.Unmarshal(f[k], &s)
	return s
}

func (f fields) set(k string, v any) {
	raw, _ := json.Marshal(v)
	f[k] = raw
}

// recFact is what one line of the records file rests on: the reasoning `explain`
// prints and the report summarises.
type recFact struct {
	Type, ID string
	// Detected is the event the detector found, for an event, and Pack the pack the
	// flight is of, or the event's.
	Detected *events.Event
	Pack     *align.Pack
	// Live is what Anam holds under the id, nil for a new fact.
	Live *anam.Entry
	// Match says how the id was kept, nil for a fact whose id was minted.
	Match *Match
	// Judgement is the session file's word for the id, when it has one.
	Judgement *session.Judgement
	// Kept is what Anam holds that the detector would have said otherwise.
	Kept   *Kept
	Fields fields
}

// recHeld is something found and not proposed.
type recHeld struct {
	Type, ID, Reason, Detail string
	Detected                 *events.Event
}

// recBuild is the state of one records proposal.
type recBuild struct {
	in      Input
	rep     *Report
	rr      *RecordsReport
	defs    map[string]*definition
	checked events.Checked
	ev      events.Report
	zone    *time.Location
	offset  string
	meta    session.Metadata
	facets  anam.Facets
	live    map[string]anam.Entry
	known   map[string]bool
	folder  map[string]bool

	arms   map[armKey]events.ArmReport
	places map[armKey]align.Placement
	packs  []*recPack

	lines []line
	// facts are the lines' reasoning by id, and order the ids in the order of the file.
	facts map[string]*recFact
	order []*recFact
	held  []recHeld
	// failed are the inputs the detector could not read.
	failed []events.Skipped
	// recs is the file as it renders, and its path.
	rel   string
	bytes []byte
}

type armKey struct {
	file string
	log  int
}

// recPack is a pack as the flight is built from it.
type recPack struct {
	pack  align.Pack
	arms  []recArm
	odd   int // arms of the pack that cannot be in the flight
	id    string
	live  *anam.Entry
	share int
	why   string // set when the flight is held
}

type recArm struct {
	key    armKey
	logID  string
	report events.ArmReport
}

func logID(sha string, index int) string { return fmt.Sprintf("bblog:%s/%d", idPrefix(sha), index) }

// WithRecords adds the records file to an analysis proposal. The two files are
// one command's output: when the records cannot be made, neither is written, so
// an event never lands on Anam naming a recording or a flight that did not. An
// analysis proposal that is itself a stop (anything but a partial one) is left as
// it is.
func WithRecords(ctx context.Context, in Input, p *Proposal, err error) (*Proposal, error) {
	if err != nil && !errors.Is(err, ErrPartial) {
		return p, err
	}
	b, rerr := buildRecords(ctx, in, &p.Report)
	if b != nil {
		p.rec = b
	}
	if rerr != nil && !errors.Is(rerr, ErrPartial) {
		p.Bytes, p.Records = nil, nil
		for i := range p.Report.Files {
			p.Report.Files[i].Outcome = "not written, the records proposal is not whole"
		}
		p.Report.OK = false
		p.Report.Error = rerr.Error()
		return p, rerr
	}
	if b != nil && len(b.bytes) > 0 {
		p.Records = &File{Rel: b.rel, Bytes: b.bytes}
	}
	switch {
	case rerr == nil:
		return p, err
	case err == nil:
		p.Report.OK = false
		p.Report.Error = rerr.Error()
		return p, rerr
	}
	return p, errors.Join(err, rerr)
}

// buildRecords builds the records proposal and merges what it has to say into the
// report. A nil build comes back with an error that stopped it before it began.
func buildRecords(ctx context.Context, in Input, rep *Report) (*recBuild, error) {
	b := &recBuild{in: in, rep: rep, defs: map[string]*definition{}, live: map[string]anam.Entry{}, known: map[string]bool{},
		folder: map[string]bool{}, arms: map[armKey]events.ArmReport{}, places: map[armKey]align.Placement{}, facts: map[string]*recFact{},
		rr: &RecordsReport{Source: SourceRecords, Method: events.Method, Thresholds: events.DefaultParams(), MatchToleranceS: MatchToleranceS,
			Matches: []Match{}, Kept: []Kept{}, NotFound: []NotFound{}, UnusedJudgement: []string{}, Suggestions: []events.Suggestion{}}}
	if err := b.prepare(ctx); err != nil {
		return b, err
	}
	b.flights()
	b.eventsOf()
	if err := b.finish(); err != nil {
		return b, err
	}
	return b, b.incomplete()
}

// prepare reads the live definitions and facts, settles the clock, and has the
// detector read what align placed.
func (b *recBuild) prepare(ctx context.Context) error {
	in := b.in
	for _, typ := range RecordTypes {
		d, err := in.Record.Definition(ctx, typ)
		if err != nil {
			return fmt.Errorf("%w: reading the live definition of %s: %w", ErrNotAnswering, typ, err)
		}
		def, err := compile(d)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		b.defs[typ] = def
		b.rep.Definitions[typ] = def.Version
		if typ == TypeEvent {
			if b.checked, err = events.Check(d.Version, d.Schema); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalid, err)
			}
		}
	}
	zone := b.rep.Zone
	if zone == "" {
		return fmt.Errorf("%w: the analysis proposal names no zone", ErrInvalid)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("%w: zone %s: %w", ErrInvalid, zone, err)
	}
	b.zone = loc
	if m, ok := in.Folder.Metadata(); ok {
		b.meta = m
	}
	if in.Meta != nil {
		b.meta = *in.Meta
	}
	b.offset = radioOffset(b.meta, loc, in.Session)

	got, err := in.Record.Facets(ctx, TypeFlight, TypeEvent, TypeBlackbox, TypeRadio, TypeRecording)
	if err != nil {
		return fmt.Errorf("%w: reading the facts Anam holds: %w", ErrNotAnswering, err)
	}
	b.facets = got
	for _, e := range got.Entries {
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.ID == "" {
			continue
		}
		b.live[e.Type+"\x00"+p.ID] = e
		if e.Type != TypeFlight && e.Type != TypeEvent {
			b.known[p.ID] = true
		}
	}
	for _, f := range b.rep.Facts {
		b.known[f.ID] = true
	}
	evidence := map[string]session.Evidence{}
	for _, ev := range in.Folder.Evidence() {
		evidence[ev.Path] = ev
		b.folder[shaPrefix(ev.SHA256)] = true
	}
	for _, res := range in.Align.Results {
		b.folder[shaPrefix(res.SHA256)] = true
		for _, pl := range res.Placements {
			b.places[armKey{res.File, pl.Log}] = pl
		}
	}
	delete(b.folder, "")
	b.ev = events.Assemble(ctx, in.Session, in.Version, in.Align, digests{in.Traces}, evidence, b.checked, events.Options{Log: slog.New(slog.DiscardHandler)})
	if b.ev.Error != "" {
		switch b.ev.ExitCode() {
		case 3:
			return fmt.Errorf("%w: events: %s", ErrNotAnswering, b.ev.Error)
		case 2:
			return fmt.Errorf("%w: events: %s", ErrUsage, b.ev.Error)
		}
		return fmt.Errorf("%w: events: %s", ErrInvalid, b.ev.Error)
	}
	for _, a := range b.ev.Arms {
		b.arms[armKey{a.File, a.Log}] = a
	}
	b.failed = b.ev.Skipped
	b.rr.Suggestions = b.ev.Suggestions
	return nil
}

// digests lets the traces propose reads serve the detector, which asks only for
// them: the digest of a file it was handed is the digest it was handed.
type digests struct{ Traces }

func (d digests) Digest(_ context.Context, ev session.Evidence) (string, error) {
	return ev.SHA256, nil
}

var _ events.Reader = digests{}

// radioOffset is the UTC offset of the radio's clock: the session file's, and
// without one the tz database's for the zone on the session's date, as the
// analysis proposal has it.
func radioOffset(meta session.Metadata, loc *time.Location, name string) string {
	if meta.RadioUTCOffset != "" {
		return meta.RadioUTCOffset
	}
	date, _ := time.ParseInLocation("2006-01-02", name[:10], loc)
	_, secs := time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, loc).Zone()
	sign := '+'
	if secs < 0 {
		sign, secs = '-', -secs
	}
	return fmt.Sprintf("%c%02d:%02d", sign, secs/3600, secs%3600/60)
}

func (b *recBuild) hold(typ, id, reason, detail string, e *events.Event) {
	b.held = append(b.held, recHeld{Type: typ, ID: id, Reason: reason, Detail: detail, Detected: e})
	b.rep.Held = append(b.rep.Held, Held{Kind: strings.TrimPrefix(typ, "activity.flight-"), What: id, Reason: reason, Detail: detail})
}

// usable says a log can be in a flight: align placed it, the bars let its
// placement through, and its fact is on the record or in this proposal.
func (b *recBuild) usable(k armKey, a events.ArmReport) (reason, detail string) {
	pl, ok := b.places[k]
	switch {
	case !ok || !a.Placed:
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

// flights builds a flight for each pack and matches it to the flights Anam holds
// by the arms they share.
func (b *recBuild) flights() {
	packs := b.in.Align.Packs
	if packs.Status == "disagree" {
		b.hold(TypeFlight, "all packs", ReasonPacksDisagree, packs.Reason, nil)
		b.rr.Flights.Packs = len(packs.List)
		b.rr.Flights.Held = len(packs.List)
		return
	}
	var sets []map[string]bool
	for _, pk := range packs.List {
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
	b.rr.Flights.Packs = len(b.packs)

	// The flights Anam holds of this session, by their arms.
	type heldFlight struct {
		entry anam.Entry
		id    string
		arms  map[string]bool
	}
	var live []heldFlight
	for _, e := range b.facets.Entries {
		if e.Type != TypeFlight {
			continue
		}
		var p struct {
			ID   string `json:"id"`
			Arms []struct {
				LogID string `json:"log_id"`
			} `json:"arms"`
		}
		if json.Unmarshal(e.Payload, &p) != nil {
			continue
		}
		h := heldFlight{entry: e, id: p.ID, arms: map[string]bool{}}
		for _, a := range p.Arms {
			h.arms[a.LogID] = true
		}
		live = append(live, h)
	}
	liveSets := make([]map[string]bool, len(live))
	liveIDs := make([]string, len(live))
	for i, h := range live {
		liveSets[i], liveIDs[i] = h.arms, h.id
	}
	matched := matchFlights(sets, liveSets, liveIDs)
	date := b.in.Session[:10]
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
		rp.id = fmt.Sprintf("flight:%s-pack-%d", date, rp.pack.Number)
		if _, taken := b.live[TypeFlight+"\x00"+rp.id]; taken {
			rp.why = fmt.Sprintf("%s is on Anam for a flight that shares no arm with this pack", rp.id)
			b.hold(TypeFlight, rp.id, ReasonFlightIDTaken, rp.why, nil)
			b.rr.Flights.Held++
			rp.id = ""
			continue
		}
		b.rr.Flights.Minted++
	}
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

func (b *recBuild) addFlight(rp *recPack) error {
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
		if a.report.Mode != "" && a.report.Mode != "unknown" {
			modes[a.report.Mode] = true
		}
		role := "flight"
		if a.report.Turtle {
			role = "turtle"
		}
		fl.Arms = append(fl.Arms, FlightArm{LogID: a.logID, Role: role})
		for _, c := range b.ev.Clips.Covering(a.key.file, a.key.log, a.report.StartMs, true, a.report.DurationS) {
			rec := "rec:" + idPrefix(c.SHA256)
			if c.Covers == "no-arm" || !b.known[rec] || slices.ContainsFunc(fl.Recordings, func(r FlightRecording) bool { return r.RecordingID == rec }) {
				continue
			}
			fl.Recordings = append(fl.Recordings, FlightRecording{RecordingID: rec, LogID: a.logID, ArmAtS: wire.Fixed(c.ArmAtS, 1), Covers: c.Covers})
		}
	}
	fl.At = stamp(int64(slices.Min(starts)), b.offset)
	fl.EndedAt = stamp(end, b.offset)
	fl.ArmedS = wire.Fixed(wire.FSum(durs), 1)
	switch {
	case !complete || rp.odd > 0:
		f := false
		fl.ArmedComplete = &f
	case !unknown:
		t := true
		fl.ArmedComplete = &t
	}
	fl.FlightModes = slices.Sorted(maps.Keys(modes))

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
	if err := b.settle(fact, f, flightMeasured, flightJudged, []string{"recordings"}, func(live fields) {
		// An arm Anam already holds keeps the role and the inference a person gave it.
		var held []FlightArm
		_ = json.Unmarshal(live["arms"], &held)
		for i, a := range fl.Arms {
			for _, h := range held {
				if h.LogID == a.LogID {
					fl.Arms[i].Role, fl.Arms[i].Inferred = cmpOr(h.Role, a.Role), h.Inferred
				}
			}
		}
		f.set("arms", fl.Arms)
	}, func(j session.Judgement, f fields) {
		if j.Summary != "" {
			f.set("summary", j.Summary)
		}
		if j.Outcome != "" {
			f.set("outcome", j.Outcome)
		}
		if j.Note != "" {
			f.set("note", j.Note)
		}
	}); err != nil {
		return err
	}
	b.facts[rp.id] = fact
	b.order = append(b.order, fact)
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// settle puts a fact together from what was measured, what a person wrote and,
// for a fact Anam holds, what Anam holds. The measured fields are the evidence's
// and are written as measured. The judged fields of a fact that is on Anam stand
// as Anam has them, absent where Anam has none: somebody may have confirmed an
// event, or reclassed it, or written what they saw, and the detector has seen
// only the accelerometer. A field neither list names stays too, and a link that
// this run could not make (no clip was found) is kept from Anam. The session
// file's judgement then speaks last. rearm is called when the fact is on Anam,
// to put right measured parts that hold judged members of their own.
func (b *recBuild) settle(f *recFact, measured fields, mlist, jlist, links []string, rearm func(live fields), overlay func(session.Judgement, fields)) error {
	final := fields{}
	maps.Copy(final, measured)
	if f.Live != nil {
		var live fields
		if err := json.Unmarshal(f.Live.Payload, &live); err != nil {
			return fmt.Errorf("%s %s: what Anam holds is not an object: %w", f.Type, f.ID, err)
		}
		rearm(live)
		maps.Copy(final, measured)
		var carried []string
		for _, k := range jlist {
			if v, ok := live[k]; ok {
				final[k] = v
			} else {
				delete(final, k)
			}
		}
		for _, k := range links {
			if _, has := final[k]; !has {
				if v, ok := live[k]; ok {
					final[k] = v
					carried = append(carried, k)
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(live)) {
			if !slices.Contains(mlist, k) && !slices.Contains(jlist, k) {
				final[k] = live[k]
				carried = append(carried, k)
			}
		}
		for _, k := range carried {
			b.carry(f.Type, k, f.ID)
		}
	}
	if f.Judgement != nil {
		overlay(*f.Judgement, final)
	}
	f.Fields = final
	return nil
}

// carry records, as the analysis proposal does, a field that the workbench did
// not measure and took from the fact Anam holds.
func (b *recBuild) carry(typ, field, id string) {
	why := "the workbench found no clip for it in this run, so the link Anam holds stands"
	if !slices.Contains(eventLinks, field) && field != "recordings" {
		why = "the workbench does not know this field, so the fact Anam holds keeps it"
	}
	for i, c := range b.rep.Carried {
		if c.Type == typ && c.Field == field {
			b.rep.Carried[i].Facts = append(c.Facts, id)
			return
		}
	}
	b.rep.Carried = append(b.rep.Carried, Carried{Type: typ, Field: field, Why: why, Facts: []string{id}})
}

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

// eventsOf builds an event for each one the detector found that can be proposed.
func (b *recBuild) eventsOf() {
	type cand struct {
		ev       events.Event
		flight   *recPack
		logID    string
		det      detectedAt
		recorded bool
	}
	var cands []*cand
	b.rr.Events.Detected = len(b.ev.Events)
	for i := range b.ev.Events {
		e := b.ev.Events[i]
		if !e.Proposable {
			continue
		}
		b.rr.Events.Proposable++
		what := fmt.Sprintf("%s in %s log %d at %.1f s", e.Class, e.Source.File, e.Source.Log, e.OffsetS)
		if e.Source.Type == "radio" {
			what = fmt.Sprintf("%s in %s", e.Class, e.Source.File)
		}
		c := &cand{ev: e}
		var k armKey
		if e.Source.Type == "blackbox" {
			k = armKey{e.Source.File, e.Source.Log}
			c.logID = logID(e.Source.SHA256, e.Source.Log)
		} else {
			c.logID = "txlog:" + idPrefix(e.Source.SHA256)
		}
		switch {
		case !e.Placed:
			b.hold(TypeEvent, what, ReasonNotPlaced, "its log has no placement, so the event has no instant", &e)
			continue
		case e.Source.Type == "blackbox":
			if pl, ok := b.places[k]; ok {
				if r, d := judgeLog(pl); r != "" {
					b.hold(TypeEvent, what, ReasonLogHeld, "the log's placement is held ("+r+"): "+d, &e)
					continue
				}
			}
		}
		if !b.known[c.logID] {
			b.hold(TypeEvent, what, ReasonLogUnknown, c.logID+" is neither on Anam nor in this proposal", &e)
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
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, stamp(e.AtMs, b.offset))
		c.det = detectedAt{logID: c.logID, kind: e.Kind, offsetS: e.OffsetS, at: at, placed: true}
		cands = append(cands, c)
	}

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
	used := map[string]bool{}
	taken := map[int]bool{}
	for _, p := range pairs {
		taken[p.live] = true
	}
	for i, c := range cands {
		e := c.ev
		id := ""
		var live *anam.Entry
		var match *Match
		if p, ok := pairs[i]; ok {
			id = liveEvs[p.live].id
			live = &entries[p.live]
			d := math.Round(p.distance*1000) / 1000
			match = &Match{Type: TypeEvent, ID: id, Basis: p.basis, DistanceS: &d, Detected: string(e.Class)}
		} else {
			id = mintEventID(b.in.Session[:10], e.Source, int64(math.Round(e.OffsetS*1000)))
			_, onAnam := b.live[TypeEvent+"\x00"+id]
			if onAnam || used[id] {
				b.hold(TypeEvent, id, ReasonIDClash, "another event has this id already: either Anam holds it for something the detector did not match, or two detected events are at the same millisecond of one log", &e)
				continue
			}
		}
		if used[id] {
			b.hold(TypeEvent, id, ReasonIDClash, "two detected events took this id", &e)
			continue
		}
		used[id] = true
		fact := &recFact{Type: TypeEvent, ID: id, Detected: &e, Pack: &c.flight.pack, Live: live, Match: match}
		if j, ok := b.meta.Judgement[id]; ok {
			fact.Judgement = &j
		}
		if err := b.addEvent(fact, c.flight.id, c.logID); err != nil {
			b.hold(TypeEvent, id, "not-measured", err.Error(), &e)
			continue
		}
		if match != nil {
			b.rr.Events.Matched++
			b.rr.Matches = append(b.rr.Matches, *match)
		} else {
			b.rr.Events.Minted++
		}
		b.rr.Events.Proposed++
	}
	b.rr.Events.Held = b.rr.Events.Proposable - b.rr.Events.Proposed
	for j, l := range liveEvs {
		if !taken[j] {
			var p struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(entries[j].Payload, &p)
			b.rr.NotFound = append(b.rr.NotFound, NotFound{ID: l.id, Kind: l.kind, Title: p.Title})
		}
	}
}

// mintEventID names a new event for its log and its offset in the log's own
// clock, which no better alignment and no better classifier can change (review Q3,
// Matt, 2026-12-13): event:<date>-<12 hex of the log>-<offset in ms>. A log after
// the first of its file carries its number too, since the twelve digits are the
// file's and two turtles at the start of two logs of one file would be one id.
func mintEventID(date string, src events.Source, offsetMs int64) string {
	if src.Type == "blackbox" && src.Log > 1 {
		return fmt.Sprintf("event:%s-%s-%d-%d", date, idPrefix(src.SHA256), src.Log, offsetMs)
	}
	return fmt.Sprintf("event:%s-%s-%d", date, idPrefix(src.SHA256), offsetMs)
}

// eventValues are the numbers of an event as Anam spells them: a pull's strength
// is `g` and every other impact's is `peak_g`, as the 12-12 events have them.
func eventValues(e events.Event) map[string]wire.Num {
	switch e.Class {
	case events.Crash, events.Landing, events.Knock, events.Takeoff:
		v := map[string]wire.Num{"jolts": wire.Int(int64(e.Values.Jolts)), "peak_g": wire.Fixed(e.Values.PeakG, 1)}
		if e.Values.WidthMs != nil {
			v["width_ms"] = wire.Int(int64(*e.Values.WidthMs))
		}
		return v
	case events.Pull:
		v := map[string]wire.Num{"g": wire.Fixed(e.Values.PeakG, 1)}
		if e.Values.WidthMs != nil {
			v["width_ms"] = wire.Int(int64(*e.Values.WidthMs))
		}
		return v
	}
	return nil
}

func (b *recBuild) addEvent(f *recFact, flightID, log string) error {
	e := *f.Detected
	ev := FlightEvent{ID: f.ID, FlightID: flightID, At: stamp(e.AtMs, b.offset), LogID: log, OffsetS: wire.Fixed(e.OffsetS, 1),
		Kind: e.Kind, Severity: e.Severity, Title: e.Title, Detail: e.Detail, Values: eventValues(e)}
	if e.Source.Type == "blackbox" {
		ev.Timing = Timing{Basis: "inherited"}
		ev.Evidence = []string{"blackbox"}
	} else {
		ev.Timing = Timing{Basis: "device-clock", Note: "Radio log first row."}
		ev.Evidence = []string{"radio-log"}
	}
	// What the workbench found in the accelerometer is read into the evidence, and
	// not seen in it (review Q4: it goes to Anam marked inferred, for Matt to correct
	// by supersession). A radio log that logged the arm refused is the record's own.
	if e.Class != events.Blocked {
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
	m, err := toFields(ev)
	if err != nil {
		return err
	}
	defaults := fields{}
	for _, k := range eventJudged {
		if v, ok := m[k]; ok {
			defaults[k] = v
		}
	}
	if err := b.settle(f, m, eventMeasured, eventJudged, eventLinks, func(fields) {}, func(j session.Judgement, o fields) {
		if j.Title != "" {
			o.set("title", j.Title)
		}
		if j.Summary != "" {
			o.set("detail", j.Summary)
		}
		if j.Note != "" {
			o.set("note", j.Note)
		}
	}); err != nil {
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
// evidence, and what the identity-bearing ones (kind, severity, title) are.
func (b *recBuild) kept(f *recFact, defaults fields) *Kept {
	k := &Kept{Type: f.Type, ID: f.ID, Fields: []string{}}
	for _, name := range eventJudged {
		held, hasHeld := f.Fields[name]
		def, hasDef := defaults[name]
		if hasHeld == hasDef && bytes.Equal(held, def) {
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
