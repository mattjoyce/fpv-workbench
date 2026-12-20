package propose

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/events"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// ExplainSchema names the explain report in the CLI contract.
const ExplainSchema = "workbench.explain/1"

// ErrNotFound means nothing the proposal or the record holds has the id asked for
// (exit 1: the data, not the machine or the command).
var ErrNotFound = errors.New("no such fact")

// ExplainReport is the evidence behind one placement, flight or event: what the
// workbench would propose for it now and why, what Anam holds, and the
// measurements the proposal rests on. It writes nothing and posts nothing.
type ExplainReport struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	ID      string `json:"id"`
	Session string `json:"session,omitempty"`
	// Kind is "event", "flight" or "placement".
	Kind  string    `json:"kind,omitempty"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
	Anam  *AnamInfo `json:"anam,omitempty"`
	// Stopped says why the proposal did not stand, when it did not.
	Stopped string `json:"stopped,omitempty"`
	// Status is "proposed" for a fact that is a line of the file, "held" for one the
	// workbench found and did not propose (Reason says why), and "left" for an event
	// that Anam holds and the detector no longer finds.
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Outcome is what a submission of the line would do: new, supersede or
	// unchanged, with the fields it changes.
	Outcome string   `json:"outcome,omitempty"`
	Changes []Change `json:"changes,omitempty"`
	// Why says in sentences how the id and the fields came to be what they are.
	Why []string `json:"why"`
	// Proposed is the payload the file would carry, OnAnam the one Anam holds.
	Proposed json.RawMessage `json:"proposed,omitempty"`
	OnAnam   json.RawMessage `json:"on_anam,omitempty"`

	// For an event: what the detector found, the row of the class table that gave
	// its kind, how its id was matched, what Anam holds that the detector would
	// have said otherwise, and what the session file says.
	Detected  *events.Event         `json:"detected,omitempty"`
	Mapping   *events.Mapping       `json:"mapping,omitempty"`
	Match     *Match                `json:"match,omitempty"`
	Kept      *Kept                 `json:"kept,omitempty"`
	Judgement *session.Judgement    `json:"judgement,omitempty"`
	Pack      *align.Pack           `json:"pack,omitempty"`
	Log       *align.Placement      `json:"log_placement,omitempty"`
	Verdict   *Verdict              `json:"verdict,omitempty"`
	Clips     []align.ClipPlacement `json:"clip_placements,omitempty"`
	Clip      *events.ClipRef       `json:"clip,omitempty"`
	Arms      []align.Placement     `json:"arm_placements,omitempty"`
	Target    string                `json:"target,omitempty"`
	Reference string                `json:"reference,omitempty"`
	Bar       *Bar                  `json:"bar,omitempty"`
	ClipFit   *align.ClipPlacement  `json:"clip_placement,omitempty"`
	ClipRes   *align.ClipSummary    `json:"clip_result,omitempty"`
}

// Verdict is what the bars say of a placement.
type Verdict struct {
	Sent   bool   `json:"sent"`
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
}

var (
	eventIDPattern     = regexp.MustCompile(`^event:\d{4}-\d{2}-\d{2}-[a-z0-9-]+$`)
	flightIDPattern    = regexp.MustCompile(`^flight:\d{4}-\d{2}-\d{2}-[a-z0-9-]+$`)
	placementIDPattern = regexp.MustCompile(`^placement:[^|]+\|[^|]+\|[^|]+\|[^|]+\|[^|]+\|[^|]+\|[^|]+$`)
	sessionInPath      = regexp.MustCompile(`^flights/([^/]+)/`)
)

// Explain says what is behind one fact of the proposal: an event, a flight or a
// placement. It needs Anam, as propose does, since what it says of an id depends
// on what Anam holds. It reads what propose reads and writes nothing, and it
// returns a report that says what happened and an error that says which kind of
// stop it was (ErrUsage, ErrNotAnswering and the others of Run), or nil. A fact it
// finds nowhere is ErrNotFound, the data's exit. When the records proposal stopped
// for a reason of the data (a payload that fails its definition, say), explain
// still says what it can of the id, and the report's Stopped says why the
// proposal did not stand.
//
// The session is the caller's, or is read from Anam: an event's flight's session,
// or a placement's target's folder; for an id that is not on Anam yet, the one
// folder of the data root whose name begins with the id's date.
func Explain(ctx context.Context, cfg config.Config, id, sessionName string, opt Options) (*ExplainReport, error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	rep := &ExplainReport{Schema: ExplainSchema, Version: opt.Version, ID: id, Why: []string{}}
	stop := func(err error) (*ExplainReport, error) {
		rep.Error = err.Error()
		return rep, err
	}
	switch {
	case eventIDPattern.MatchString(id):
		rep.Kind = "event"
	case flightIDPattern.MatchString(id):
		rep.Kind = "flight"
	case placementIDPattern.MatchString(id):
		rep.Kind = "placement"
	default:
		return stop(fmt.Errorf("%w: %q is not the id of an event, a flight or a placement (event:..., flight:..., placement:...)", ErrUsage, id))
	}
	client, err := anam.New(cfg.AnamURL, cfg.TokenFile, 0)
	if err != nil {
		return stop(fmt.Errorf("%w: %w", ErrUsage, err))
	}
	defer client.Close()
	rec, err := openRecord(ctx, client)
	if err != nil {
		return stop(fmt.Errorf("%w: %w", ErrNotAnswering, err))
	}
	if sessionName == "" {
		if sessionName, err = findSession(ctx, rec, cfg.DataRoot, id, rep.Kind, opt.Deadline); err != nil {
			return stop(err)
		}
	}
	rep.Session = sessionName
	if err := checkName(sessionName); err != nil {
		return stop(err)
	}
	if err := sessionFolderExists(cfg.DataRoot, sessionName, opt.Deadline); err != nil {
		return stop(err)
	}
	p, err := proposeSession(ctx, cfg, sessionName, rec, opt)
	if p == nil || p.rec == nil {
		if err == nil {
			err = fmt.Errorf("%w: the records proposal was not made", ErrInvalid)
		}
		return stop(err)
	}
	if err != nil && !errors.Is(err, ErrPartial) {
		// The proposal stopped, but what it found before it stopped is still the
		// evidence behind the id.
		rep.Stopped = err.Error()
	}
	rep.Anam = p.Report.Anam
	if err := p.rec.explain(p, id, rep); err != nil {
		return stop(err)
	}
	rep.OK = true
	return rep, nil
}

// findSession names the session an id belongs to.
func findSession(ctx context.Context, rec Record, dataRoot, id, kind string, deadline time.Duration) (string, error) {
	types := []string{TypeEvent, TypeFlight}
	if kind == "placement" {
		types = []string{TypePlacement, TypeBlackbox, TypeRecording, TypeRadio}
	}
	got, err := rec.Facets(ctx, types...)
	if err != nil {
		return "", fmt.Errorf("%w: reading the facts Anam holds: %w", ErrNotAnswering, err)
	}
	byID := map[string]json.RawMessage{}
	for _, e := range got.Entries {
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Payload, &p) == nil {
			byID[p.ID] = e.Payload
		}
	}
	if name, ok := sessionOnAnam(byID, id, kind); ok {
		return name, nil
	}
	return sessionByDate(dataRoot, id, deadline)
}

// sessionOnAnam reads a session from what Anam holds of the id: an event's flight's
// session, a flight's own, or the folder a placement's target was read from.
func sessionOnAnam(byID map[string]json.RawMessage, id, kind string) (string, bool) {
	if kind == "event" {
		var p struct {
			FlightID string `json:"flight_id"`
		}
		if raw, ok := byID[id]; ok && json.Unmarshal(raw, &p) == nil {
			id, kind = p.FlightID, "flight"
		}
	}
	if kind == "placement" {
		id = strings.Split(id, "|")[2]
	}
	raw, ok := byID[id]
	if !ok {
		return "", false
	}
	var p struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
		File      struct {
			Path string `json:"path"`
		} `json:"file"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return "", false
	}
	if name, ok := strings.CutPrefix(p.SessionID, "session:"); ok && name != "" {
		return name, true
	}
	for _, path := range []string{p.File.Path, p.Path} {
		if m := sessionInPath.FindStringSubmatch(path); m != nil {
			return m[1], true
		}
	}
	return "", false
}

var idDate = regexp.MustCompile(`^(?:event|flight):(\d{4}-\d{2}-\d{2})-`)

// sessionByDate is the one folder of the data root whose name begins with the
// date in an id that Anam does not hold.
func sessionByDate(dataRoot, id string, deadline time.Duration) (string, error) {
	m := idDate.FindStringSubmatch(id)
	if m == nil {
		return "", fmt.Errorf("%w: %s is not on Anam and names no date, so say which session it is of with --session", ErrUsage, id)
	}
	date := m[1]
	dirs, err := config.Within("list flights", deadline, func() ([]os.DirEntry, error) { return os.ReadDir(filepath.Join(dataRoot, "flights")) })
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotAnswering, err)
	}
	var names []string
	for _, d := range dirs {
		if d.IsDir() && strings.HasPrefix(d.Name(), date+"-") {
			names = append(names, d.Name())
		}
	}
	if len(names) != 1 {
		return "", fmt.Errorf("%w: %s is not on Anam, and %d sessions of the data root begin with %s, so say which with --session", ErrUsage, id, len(names), date)
	}
	return names[0], nil
}

// explain fills the report for one id from what the proposals made.
func (b *recBuild) explain(p *Proposal, id string, rep *ExplainReport) error {
	if rep.Kind == "placement" {
		return explainPlacement(p, b, id, rep)
	}
	f := b.facts[id]
	if f == nil {
		for _, h := range b.held {
			if h.ID == id {
				rep.Status, rep.Reason = "held", h.Reason
				rep.Detected = h.Detected
				rep.Why = append(rep.Why, "The workbench found this and did not propose it: "+h.Detail)
				return nil
			}
		}
		if h, ok := b.heldLive[id]; ok {
			rep.Status, rep.Reason = "held", h.Reason
			rep.OnAnam = b.liveRaw(TypeEvent, id)
			rep.Detected = h.Detected
			rep.Why = append(rep.Why, "Anam holds this event and the proposal leaves it as it is: "+h.Detail)
			return nil
		}
		for _, n := range b.rr.NotFound {
			if n.ID == id {
				rep.Status = "left"
				rep.OnAnam = b.liveRaw(TypeEvent, id)
				rep.Why = append(rep.Why, fmt.Sprintf("Anam holds this %s, and the detector finds nothing it can propose within %.1f s of its log and offset now (or it finds one and holds it: see the held list), so the proposal does not touch it. A retraction is Matt's to make, not the workbench's.", n.Kind, MatchToleranceS))
				return nil
			}
		}
		return fmt.Errorf("%w: neither the proposal nor the record holds %s for this session", ErrNotFound, id)
	}
	rep.Status = "proposed"
	for _, l := range b.lines {
		if l.id == id {
			rep.Proposed = l.payload
		}
	}
	if f.Live != nil {
		rep.OnAnam = f.Live.Payload
	}
	for _, fr := range b.rep.Facts {
		if fr.ID == id {
			rep.Outcome, rep.Changes = fr.Outcome, fr.Changes
		}
	}
	rep.Match, rep.Kept, rep.Judgement, rep.Pack = f.Match, f.Kept, f.Judgement, f.Pack
	if f.Type == TypeFlight {
		b.explainFlight(f, rep)
		return nil
	}
	b.explainEvent(f, rep)
	return nil
}

func (b *recBuild) liveRaw(typ, id string) json.RawMessage {
	if e, ok := b.live[typ+"\x00"+id]; ok {
		return e.Payload
	}
	return nil
}

func (b *recBuild) explainEvent(f *recFact, rep *ExplainReport) {
	e := f.Detected
	rep.Detected = e
	for _, m := range b.checked.Mappings() {
		if m.Class == e.Class {
			m := m
			rep.Mapping = &m
		}
	}
	if rep.Mapping != nil {
		rep.Why = append(rep.Why, fmt.Sprintf("The detector (%s) calls it a %s, which the class table gives kind %s and severity %s: %s.", e.Method, e.Class, rep.Mapping.Kind, rep.Mapping.Severity, rep.Mapping.Why))
	}
	switch {
	case f.Match != nil:
		rep.Why = append(rep.Why, fmt.Sprintf("Its id is the one Anam already holds: the detected event is %.3f s from it, by %s (the tolerance is %.1f s). An id names no clock (and no class, but for an arm, a disarm or a turtle flip, which sit beside other events at one place and carry their kind), so a better alignment or a better classifier does not move it.", *f.Match.DistanceS, f.Match.Basis, MatchToleranceS))
		var live fields
		_ = json.Unmarshal(f.Live.Payload, &live)
		if refreshLateCrash(*e, live) {
			rep.Why = append(rep.Why, "Continuous post-impact rest at zero throttle corrects the inferred v1 knock. Its exact machine defaults are refreshed under the existing id. Human edits would block this refresh.")
		} else {
			rep.Why = append(rep.Why, "The measured fields (time, log, offset, clip, values, flight) are the evidence's now. The judged fields (kind, severity, title, detail, note, evidence, inferred) are what Anam holds, so what a person wrote or confirmed stands.")
		}
	default:
		rep.Why = append(rep.Why, "Its id is new: it names the log's twelve digits and the event's offset in the log's own clock (and, for an arm, a disarm or a turtle flip, its kind), which nothing the workbench improves can change. It goes to Anam marked inferred, with a note that nobody has checked it on video (review Q4).")
	}
	if f.Judgement != nil {
		rep.Why = append(rep.Why, "The session file's judgement for this id is applied last.")
	}
	k := armKey{e.Source.File, e.Source.Log}
	if pl, ok := b.places[k]; ok && e.Source.Type == "blackbox" {
		rep.Log = &pl
		reason, detail := judgeLog(pl)
		rep.Verdict = &Verdict{Sent: reason == "", Reason: reason, Detail: detail}
		if bar, ok := Bars[pl.Method]; ok {
			rep.Bar = &bar
		}
	}
	rep.Clip = e.Clip
	if e.Clip != nil {
		for _, res := range b.in.Align.Results {
			if res.Job == align.VideoJob && res.File == e.Clip.File {
				rep.Clips = res.ClipPlacements
				rep.ClipRes = res.Clip
			}
		}
		rep.Why = append(rep.Why, fmt.Sprintf("It is at %.1f s of %s, by the %s (uncertainty %s).", e.Clip.TimeS, e.Clip.File, e.Clip.Basis, msText(e.Clip.UncertaintyMs)))
	}
}

func msText(v *int64) string {
	if v == nil {
		return "not known"
	}
	return fmt.Sprintf("%d ms", *v)
}

func (b *recBuild) explainFlight(f *recFact, rep *ExplainReport) {
	if f.Match != nil {
		rep.Why = append(rep.Why, fmt.Sprintf("Its id is the flight Anam holds that shares %d arms with the pack, so it keeps it.", f.Match.Shared))
	} else {
		rep.Why = append(rep.Why, "Its id is new, as the pilot counts packs: flight:<session>-pack-<n>.")
	}
	rep.Why = append(rep.Why, "The arms, their lengths and the first and last instant are measured; craft, battery, outcome, summary and the rest are what Anam holds or the session file says.")
	for _, rp := range b.packs {
		if rp.id != f.ID {
			continue
		}
		for _, a := range rp.arms {
			rep.Arms = append(rep.Arms, b.places[a.key])
		}
	}
}

// placementLine is the payload of an analysis.placement line of the analysis
// file, or nil.
func placementLine(file []byte, id string) json.RawMessage {
	sc := bufio.NewScanner(bytes.NewReader(file))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &env) != nil || env.Type != TypePlacement {
			continue
		}
		var q struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(env.Payload, &q) == nil && q.ID == id {
			return env.Payload
		}
	}
	return nil
}

// explainPlacement says what is behind an analysis.placement of the analysis
// proposal: the fit, the bars it was held to and what the line would do.
func explainPlacement(p *Proposal, b *recBuild, id string, rep *ExplainReport) error {
	line := placementLine(p.Bytes, id)
	parts := strings.Split(id, "|")
	rep.Target, rep.Reference = parts[2], parts[5]
	method := parts[6]
	if line != nil {
		rep.Status, rep.Proposed = "proposed", line
		for _, fr := range p.Report.Facts {
			if fr.ID == id {
				rep.Outcome, rep.Changes = fr.Outcome, fr.Changes
			}
		}
		if e, ok := p.live[TypePlacement+"\x00"+id]; ok {
			rep.OnAnam = e.Payload
		}
	}
	found := b.explainFit(rep, method)
	if bar, ok := Bars[method]; ok {
		rep.Bar = &bar
	}
	if line == nil && !found {
		return fmt.Errorf("%w: neither the proposal nor align holds the placement %s for this session", ErrNotFound, id)
	}
	if line == nil {
		rep.Status = "held"
		if rep.Verdict != nil {
			rep.Reason = rep.Verdict.Reason
		}
		rep.Why = append(rep.Why, "It is not a line of the analysis file: see the report's held list.")
	}
	return nil
}

// explainFit finds the placement of the target by the method in align's report,
// a log's or a clip's, and says what the bars make of it.
func (b *recBuild) explainFit(rep *ExplainReport, method string) (found bool) {
	for _, res := range b.in.Align.Results {
		for _, pl := range res.Placements {
			if boxID(pl.SHA256, pl.Log) == rep.Target && pl.Method == method {
				pl := pl
				rep.Log, found = &pl, true
				reason, detail := judgeLog(pl)
				rep.Verdict = &Verdict{Sent: reason == "", Reason: reason, Detail: detail}
				rep.Why = append(rep.Why, fmt.Sprintf("The log was placed on the radio clock by %s with correlation %s, and %s.", method, floatText(pl.Correlation), verdictText(rep.Verdict)))
			}
		}
		for _, cp := range res.ClipPlacements {
			if "rec:"+idPrefix(cp.SHA256) == rep.Target && cp.Method == method && boxID(cp.ReferenceSHA256, cp.ReferenceLog) == rep.Reference {
				cp := cp
				rep.ClipFit, found = &cp, true
				rep.ClipRes = res.Clip
				reason, detail := judgeClip(cp)
				rep.Verdict = &Verdict{Sent: reason == "", Reason: reason, Detail: detail}
				rep.Why = append(rep.Why, fmt.Sprintf("The clip was placed on %s by %s with correlation %.3f and a picture residual of %.2f px, and %s.", rep.Reference, method, cp.Correlation, cp.ResidualPx, verdictText(rep.Verdict)))
			}
		}
	}
	return found
}

func floatText(v *float64) string {
	if v == nil {
		return "none measured"
	}
	return fmt.Sprintf("%.3f", *v)
}

func verdictText(v *Verdict) string {
	if v.Sent {
		return "it clears the bars"
	}
	return "it is held (" + v.Reason + "): " + v.Detail
}
