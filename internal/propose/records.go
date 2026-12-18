package propose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the zone must not depend on the machine

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// The reasons an event or a flight is held and not proposed.
const (
	ReasonNotPlaced     = "not-placed"
	ReasonLogHeld       = "log-held"
	ReasonNoFlight      = "no-flight"
	ReasonLogUnknown    = "log-not-on-record"
	ReasonLogNotNamed   = "log-not-named"
	ReasonIDClash       = "id-clash"
	ReasonFlightIDTaken = "flight-id-taken"
	ReasonPacksDisagree = "packs-disagree"
	// ReasonKindDiffers holds a detected event that stands where Anam holds an event
	// of another kind.
	ReasonKindDiffers = "kind-differs"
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
	Kept *Kept
	// Applied are the fields whose text the session file changed.
	Applied []string
	Fields  fields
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
	// heldDets are the events the detector found and did not propose, with where they
	// are, so that an event Anam holds at one is held and not "not found".
	heldDets []heldDet
	// heldLive is what became of the events Anam holds that a held event stands at.
	heldLive map[string]recHeld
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
		if b != nil {
			p.Report.Records = b.rr
		}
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
		folder: map[string]bool{}, heldLive: map[string]recHeld{}, arms: map[armKey]events.ArmReport{}, places: map[armKey]align.Placement{}, facts: map[string]*recFact{},
		rr: &RecordsReport{Source: SourceRecords, Method: events.Method, Thresholds: events.DefaultParams(), MatchToleranceS: MatchToleranceS,
			Matches: []Match{}, Kept: []Kept{}, NotFound: []NotFound{}, NeedsOK: []string{}, Conflicts: []Conflict{}, HeldOnAnam: []HeldOnAnam{}, UnusedJudgement: []string{}, Suggestions: []events.Suggestion{}}}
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
	for _, step := range []func(context.Context) error{b.definitions, b.clock, b.readRecord, b.detect} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

// definitions reads the live definition of the two types, and holds the class
// table to the event's.
func (b *recBuild) definitions(ctx context.Context) error {
	for _, typ := range RecordTypes {
		d, err := b.in.Record.Definition(ctx, typ)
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
	return nil
}

// clock settles the session file and the offset of the radio's clock.
func (b *recBuild) clock(context.Context) error {
	zone := b.rep.Zone
	if zone == "" {
		return fmt.Errorf("%w: the analysis proposal names no zone", ErrInvalid)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("%w: zone %s: %w", ErrInvalid, zone, err)
	}
	if m, ok := b.in.Folder.Metadata(); ok {
		b.meta = m
	}
	if b.in.Meta != nil {
		b.meta = *b.in.Meta
	}
	b.offset = radioOffset(b.meta, loc, b.in.Session)
	return nil
}

// readRecord reads the facts Anam holds that the proposal is made against, and
// which logs and recordings are on the record or in the analysis proposal.
func (b *recBuild) readRecord(ctx context.Context) error {
	got, err := b.in.Record.Facets(ctx, TypeFlight, TypeEvent, TypeBlackbox, TypeRadio, TypeRecording)
	if err != nil {
		return fmt.Errorf("%w: reading the facts Anam holds: %w", ErrNotAnswering, err)
	}
	b.facets, b.rr.W = got, got.W
	b.live, err = liveIndex(got.Entries, SourceRecords)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	for _, e := range got.Entries {
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.ID == "" {
			continue
		}
		if e.Type != TypeFlight && e.Type != TypeEvent {
			b.known[p.ID] = true
		}
	}
	for _, f := range b.rep.Facts {
		b.known[f.ID] = true
	}
	return nil
}

// detect has the detector read the cache for what align placed.
func (b *recBuild) detect(ctx context.Context) error {
	in := b.in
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

// Digest is the digest of the evidence file as it was handed over.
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
	kind := "flight"
	if typ == TypeEvent {
		kind = "event"
	}
	b.rep.Held = append(b.rep.Held, Held{Kind: kind, What: id, Reason: reason, Detail: detail})
}

// fieldLists says which fields of a type are measured, which are judged and which
// are links that are kept from Anam when this run could not make them.
type fieldLists struct{ measured, judged, links []string }

// settle puts a fact together from what was measured, what a person wrote and,
// for a fact Anam holds, what Anam holds. The measured fields are the evidence's
// and are written as measured. The judged fields of a fact that is on Anam stand
// as Anam has them, absent where Anam has none: somebody may have confirmed an
// event, or reclassed it, or written what they saw, and the detector has seen
// only the accelerometer. A field neither list names stays too, and a link that
// this run could not make (no clip was found) is kept from Anam. The session
// file's words then apply, where they do not undo what a person wrote on Anam
// (applyJudgement). rearm is called when the fact is on Anam, to put right
// measured parts that hold judged members of their own. defaults are the
// detector's words for the judged fields.
func (b *recBuild) settle(f *recFact, measured, defaults fields, l fieldLists, rearm func(live fields), words func(session.Judgement) map[string]string) error {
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
		for _, k := range l.judged {
			if v, ok := live[k]; ok {
				final[k] = v
			} else {
				delete(final, k)
			}
		}
		for _, k := range l.links {
			if _, has := final[k]; !has {
				if v, ok := live[k]; ok {
					final[k] = v
					carried = append(carried, k)
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(live)) {
			if !slices.Contains(l.measured, k) && !slices.Contains(l.judged, k) {
				final[k] = live[k]
				carried = append(carried, k)
			}
		}
		for _, k := range carried {
			b.carry(f.Type, k, f.ID)
		}
	}
	if f.Judgement != nil {
		b.applyJudgement(f, final, defaults, words(*f.Judgement))
	}
	f.Fields = final
	return nil
}

// jtext is the text of a JSON string, and empty for anything else.
func jtext(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// machineWritten says a judged text is the workbench's own, or its predecessor's:
// the detector's default for the field, or the note the 12-12 script put on what it
// classed. Nobody has written it, so the session file's words may replace it.
func machineWritten(field, text, def string) bool {
	if text == def {
		return true
	}
	return field == "note" && (strings.HasPrefix(text, "Classed from the accelerometer") || text == "Not yet checked on video.")
}

// applyJudgement lays the session file's words on a fact. They fill what is empty
// and replace what the workbench wrote, and the fact is then listed as needing
// Matt's word before it is sent (review Q4). They never replace what a person
// wrote on Anam: that is a conflict, which is reported, and what Anam holds stands,
// since the report cannot tell whether the session file's text or Anam's is the
// newer. Whoever submits settles it, by correcting the session file or Anam.
func (b *recBuild) applyJudgement(f *recFact, final, defaults fields, words map[string]string) {
	for _, k := range slices.Sorted(maps.Keys(words)) {
		v := words[k]
		raw, has := final[k]
		switch {
		case v == "" || has && jtext(raw) == v:
			continue
		case f.Live != nil && has && !machineWritten(k, jtext(raw), jtext(defaults[k])):
			b.rr.Conflicts = append(b.rr.Conflicts, Conflict{Type: f.Type, ID: f.ID, Field: k, Anam: jtext(raw), Session: v})
			continue
		}
		final.set(k, v)
		f.Applied = append(f.Applied, k)
	}
}

// carry records, as the analysis proposal does, a field that the workbench did
// not measure and took from the fact Anam holds.
func (b *recBuild) carry(typ, field, id string) {
	why := "the workbench found no clip for it in this run, so the link Anam holds stands"
	switch {
	case field == "arms" || field == "recordings":
		why = "Anam holds some that this run did not find, and a log or a clip not read this time has not left, so they stand"
	case !slices.Contains(eventLinks, field):
		why = "the workbench does not know this field, so the fact Anam holds keeps it"
	}
	for i, c := range b.rep.Carried {
		if c.Type == typ && c.Field == field {
			b.rep.Carried[i].Facts = append(slices.Clone(c.Facts), id)
			return
		}
	}
	b.rep.Carried = append(b.rep.Carried, Carried{Type: typ, Field: field, Why: why, Facts: []string{id}})
}
