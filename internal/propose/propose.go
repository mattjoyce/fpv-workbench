// Package propose turns what align measured into the facts files of the second
// submission: blackbox, radio log, recording and video quality facts and placements,
// in the envelope anam_submit.py takes, with a report of what each would do to
// Anam. It never posts anything. It is a pure function of the evidence, the
// session file, the workbench version and the facts Anam holds, so a rerun gives
// the same bytes (review 1.4 H6) and a resend is a no-op.
package propose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the zone must not depend on the machine

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
	"github.com/mattjoyce/fpv-workbench/internal/writer"
)

// ReportSchema names the propose report in the CLI contract.
const ReportSchema = "workbench.propose/1"

// Errors a caller tells apart. The report carries the text; these carry the
// exit code of the CLI contract.
var (
	// ErrNeedsExtract means align could not place something because extract has
	// not run, which is a step the caller missed (exit 2).
	ErrNeedsExtract = errors.New("a file is not extracted or aligned yet")
	// ErrNotAnswering means the data root, the decoder or Anam did not answer
	// (exit 3). Nothing is written.
	ErrNotAnswering = errors.New("a dependency is not answering")
	// ErrInvalid means the data does not make a fact: a payload does not satisfy
	// the live definition of its type, an id is not what its identity template
	// builds, or a number has no spelling. The proposal stops (exit 1).
	ErrInvalid = errors.New("a payload does not satisfy the live definition")
	// ErrIncomplete means align or extract failed on a file, so the proposal does
	// not stand for the whole session. The files that did read are in the report.
	// Nothing is written, except when ErrPartial is joined to it (exit 1, or 3 when
	// a retry may help).
	ErrIncomplete = errors.New("a file failed, so the proposal is not whole")
	// ErrPartial is joined to ErrIncomplete when the file that failed is a blackbox
	// log or a clip, no retry would help, and the rest of the session is proposed
	// and written all the same. The report is not ok and the exit is 1, so the
	// caller notices (the workbench's own call, for Matt to overrule).
	ErrPartial = errors.New("the rest of the session is proposed")
	// ErrRetryable is joined to ErrIncomplete when a retry, or extract run again,
	// may change the result: the failure is the machine's and not the file's (exit 3).
	ErrRetryable = errors.New("a retry may help")
	// ErrIO means the machine failed under the target folder: it is not there, or
	// a write failed (exit 3).
	ErrIO = errors.New("the target folder could not be used")
	// ErrUsage means the caller asked for something the workbench refuses, such as
	// a target folder under evidence (exit 2).
	ErrUsage = errors.New("the command was used wrongly")
)

// Traces reads the traces extract left for an evidence file: *extract.Traces.
type Traces interface {
	Read(ctx context.Context, ev session.Evidence) (traces.File, error)
	// ReadPicture reads only cached picture-stats and starts no decoder.
	ReadPicture(ctx context.Context, ev session.Evidence) (traces.File, error)
	// DecoderLabel is what a blackbox fact names its decoder by, stable across
	// builds and machines: "blackbox-tools <short revision>". An error says there
	// is none, and the fact leaves the field out.
	DecoderLabel(ctx context.Context) (string, error)
}

// Probed is what the container of a recording says. The file's own modification
// time is not here: it says when a copy was made and not when the picture was
// taken.
type Probed struct {
	Container video.Container
}

// Prober reads a recording's container.
type Prober interface {
	Probe(ctx context.Context, ev session.Evidence) (Probed, error)
}

// Input is everything a proposal is a function of.
type Input struct {
	Session string // the folder name, "2026-12-12-peace-park"
	Version string // the workbench version, named in the file's header
	Folder  session.Folder
	Align   align.Report
	Traces  Traces
	Probe   Prober
	Record  Record
	// Meta, when set, is used instead of the folder's session file: the judgement
	// and the offset of a caller that has them from elsewhere.
	Meta *session.Metadata
}

// Proposal is the file a session's facts make, and the report on it.
type Proposal struct {
	Report Report
	// Rel is the file's path below the target root, <date>/<name>.
	Rel string
	// Bytes is the file, header and lines. Empty when no fact was proposed, and
	// then nothing is written.
	Bytes []byte
	// Records is the second file, of flights and events for the source
	// fpv-records (rung 4.2), nil when there is none. rec is how it was made.
	Records *File
	rec     *recBuild
	// live is what Anam holds for the analysis source, by type and id, as the
	// analysis build read it. explain looks a placement up here, since the records
	// build holds only the record types of its own source.
	live map[string]anam.Entry
}

// Commit writes the file through the writer and records what it did. A proposal
// with no facts writes nothing, since an empty file crashes the submitter.
func (p *Proposal) Commit(w *writer.Writer) error {
	var files []File
	if len(p.Bytes) > 0 {
		files = append(files, File{Rel: p.Rel, Bytes: p.Bytes})
	}
	if p.Records != nil && len(p.Records.Bytes) > 0 {
		files = append(files, *p.Records)
	}
	if len(files) == 0 {
		p.Report.Files = []FileReport{}
		return nil
	}
	for i, f := range files {
		out, err := w.Write(f.Rel, f.Bytes)
		if err != nil {
			return err
		}
		p.Report.Files[i].Outcome = string(out)
	}
	return nil
}

// line is one envelope before it is written.
type line struct {
	typ, id string
	payload []byte // canonical
	hash    string
}

// build is the state of one proposal.
type build struct {
	in     Input
	rep    *Report
	defs   map[string]*definition
	offset string
	zone   *time.Location
	// sessionAt is the placements' anchor, local midnight of the session's date.
	sessionAt string
	evidence  map[string]session.Evidence
	meta      session.Metadata
	lines     []line
	// facets are the live facets of the analysis types at one watermark, read once.
	facets anam.Facets
	// ids are the evidence facts proposed, by Anam type, and placed the placements
	// sent as placed.
	ids    map[string]bool
	placed map[string]bool
	// state says what became of each blackbox or recording id, for the reason an
	// unplaced placement carries.
	state map[string]string
	// radioID is the radio fact id of each radio log, by file.
	radioID map[string]string
	// folderSHA holds the id prefix (twelve hex digits) of every evidence file of
	// this session's folder, which says whether a fact on Anam is this session's.
	folderSHA map[string]bool
	// failures are the files whose align or extract result failed, by file; their
	// facts and placements on Anam are left as they are, and the run is not whole.
	failures []failure
	// failedSHA is the id prefix of each failed file.
	failedSHA map[string]bool
	// live holds each fact of the analysis types that Anam holds, by type and id.
	live map[string]anam.Entry
	// kept says, by recording id, that the time Anam holds stands.
	kept map[string]string
	// carried are the fields the workbench does not measure and took from the fact
	// Anam holds, by type and field, with the ids of the facts.
	carried map[[2]string][]string
	// noCells are the blackbox facts that leave battery.cells out, by reason.
	noCells map[string][]string
	// carryWhy says why each carried field is not measured.
	carryWhy map[[2]string]string
	// decoder is the decoder's label, read once for the blackbox facts, and
	// decoderRead says it was, and noLabel why there is none.
	decoder     string
	decoderRead bool
	noLabel     error
	// retired are the targets of the placements sent as unplaced, with the reason.
	retired map[string]string
	// pairState says why a clip's placement on a log was judged and held in this
	// run, by the placement's id, so that one Anam holds is retired for that reason.
	pairState map[string]string
	// radioFailed says a radio log could not be read, so the pairing of the blackbox
	// logs is not known to be whole and no log is judged to have no partner.
	radioFailed bool
}

// failure is a file that did not give a result.
type failure struct {
	kind, file, reason string
	retry              bool
}

// Propose builds the proposal. It reads Anam first, since it needs the live
// definitions, and returns an error with nothing built when Anam does not
// answer (review 3.3 A3 and Q7, Matt, 2026-12-13).
func Propose(ctx context.Context, in Input) (*Proposal, error) {
	b := &build{in: in, rep: newReport(in), defs: map[string]*definition{}, evidence: map[string]session.Evidence{},
		ids: map[string]bool{}, placed: map[string]bool{}, state: map[string]string{}, radioID: map[string]string{},
		folderSHA: map[string]bool{}, failedSHA: map[string]bool{}, retired: map[string]string{}, pairState: map[string]string{},
		live: map[string]anam.Entry{}, kept: map[string]string{}, carried: map[[2]string][]string{}, noCells: map[string][]string{}, carryWhy: map[[2]string]string{}}
	p := &Proposal{Report: *b.rep}
	err := b.run(ctx)
	p.Report = *b.rep
	p.live = b.live
	if err != nil {
		p.Report.OK, p.Report.Error = false, err.Error()
		if errors.Is(err, ErrPartial) && len(b.lines) > 0 {
			p.Rel = path.Join(in.Session[:10], "workbench-"+in.Session+"-"+Source+".jsonl")
			p.Bytes = b.render()
		}
		return p, err
	}
	p.Report.OK = true
	if len(b.lines) > 0 {
		p.Rel = path.Join(in.Session[:10], "workbench-"+in.Session+"-"+Source+".jsonl")
		p.Bytes = b.render()
	}
	return p, nil
}

func (b *build) run(ctx context.Context) error {
	if err := b.prepare(ctx); err != nil {
		return err
	}
	if err := b.radio(ctx); err != nil {
		return err
	}
	if err := b.blackbox(ctx); err != nil {
		return err
	}
	if err := b.recordings(ctx); err != nil {
		return err
	}
	if err := b.soundRecordings(); err != nil {
		return err
	}
	if err := b.videoQuality(ctx); err != nil {
		return err
	}
	if err := b.retire(); err != nil {
		return err
	}
	b.staleSynced()
	b.carriedReport()
	b.noCellsReport()
	if err := b.validate(); err != nil {
		return err
	}
	if err := b.diff(ctx); err != nil {
		return err
	}
	return b.incomplete()
}

// prepare checks the session's name and the align report, reads the folder, the
// live definitions and the facts Anam holds, and settles the times.
func (b *build) prepare(ctx context.Context) error {
	in := b.in
	if err := checkName(in.Session); err != nil {
		return err
	}
	if err := b.checkAlign(); err != nil {
		return err
	}
	for _, ev := range in.Folder.Evidence() {
		b.evidence[ev.Path] = ev
		b.folderSHA[shaPrefix(ev.SHA256)] = true
	}
	for _, res := range in.Align.Results {
		b.folderSHA[shaPrefix(res.SHA256)] = true
	}
	delete(b.folderSHA, "")
	if m, ok := in.Folder.Metadata(); ok {
		b.meta = m
	}
	if in.Meta != nil {
		b.meta = *in.Meta
	}
	if err := b.definitions(ctx); err != nil {
		return err
	}
	if err := b.times(); err != nil {
		return err
	}
	got, err := in.Record.Facets(ctx, Types...)
	if err != nil {
		return fmt.Errorf("%w: reading the facts Anam holds: %w", ErrNotAnswering, err)
	}
	b.facets = got
	b.live, err = liveIndex(got.Entries, Source)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// checkAlign refuses to go on when align itself did not finish: a dependency that
// is down, or a file extract has not reached. A file that failed is a result and
// is reported.
func (b *build) checkAlign() error {
	r := b.in.Align
	if r.Error != "" {
		if r.ExitCode() == 3 {
			return fmt.Errorf("%w: align: %s", ErrNotAnswering, r.Error)
		}
		if r.ExitCode() == 2 {
			return fmt.Errorf("%w: align: %s", ErrUsage, r.Error)
		}
		return fmt.Errorf("%w: align: %s", ErrInvalid, r.Error)
	}
	for _, res := range r.Results {
		switch {
		case res.DependencyDown():
			return fmt.Errorf("%w: align skipped %s: %s", ErrNotAnswering, res.File, res.Reason)
		case res.NeedsExtract():
			return fmt.Errorf("%w: %s: %s", ErrNeedsExtract, res.File, res.Reason)
		}
	}
	return nil
}

// definitions reads the live definition of every type the proposal sends.
func (b *build) definitions(ctx context.Context) error {
	for _, typ := range Types {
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
	}
	return nil
}

// times settles the zone, the UTC offset of the radio's clock and the anchor of
// the placements.
//
// The anchor is local midnight of the date in the session's id, which never moves
// (review 3.3 H2, open question 5, Matt, 2026-12-13): the fact time of the session
// can be superseded, and a placement must not move with it. The offset is the
// session file's radio_utc_offset, and without one, the zone Anam's definitions
// are read in, through the tz database for the session's date (open question 9;
// Matt decided on 2026-12-13 that 12-12 gets a session.yaml); the report records
// that as an assumption.
func (b *build) times() error {
	zone := b.defs[TypeBlackbox].Zone
	if zone == "" {
		return fmt.Errorf("%w: the live definition of %s names no zone", ErrInvalid, TypeBlackbox)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("%w: zone %s: %w", ErrInvalid, zone, err)
	}
	b.zone = loc
	b.rep.Zone = zone
	date, _ := time.ParseInLocation("2006-01-02", b.in.Session[:10], loc)
	b.sessionAt = date.UTC().Format("2006-01-02T15:04:05Z")
	if off := b.meta.RadioUTCOffset; off != "" {
		b.offset = off
		return nil
	}
	_, secs := time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, loc).Zone()
	sign := '+'
	if secs < 0 {
		sign, secs = '-', -secs
	}
	b.offset = fmt.Sprintf("%c%02d:%02d", sign, secs/3600, secs%3600/60)
	b.rep.Assumptions = append(b.rep.Assumptions,
		fmt.Sprintf("The session has no session.yaml, so the radio's UTC offset is %s, the offset of %s on %s in the tz database. To settle it, add a session.yaml with radio_utc_offset (rung 3.3, question 9).", b.offset, zone, b.in.Session[:10]))
	return nil
}

func (b *build) add(typ, id string, payload any) error {
	raw, err := marshal(payload)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", ErrInvalid, typ, id, err)
	}
	h, err := wire.Hash(raw)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", ErrInvalid, typ, id, err)
	}
	b.lines = append(b.lines, line{typ: typ, id: id, payload: raw, hash: h})
	return nil
}

// note is the author's word for a fact, from the session file's judgement.
func (b *build) note(id string) string { return b.meta.Judgement[id].Note }

// radio proposes every radio log of the session.
func (b *build) radio(ctx context.Context) error {
	for _, res := range b.in.Align.Results {
		if res.Job != align.RadioJob {
			continue
		}
		if res.Status != align.StatusOK {
			b.fail("radio log", res, res.Reason, res.RetryMayHelp)
			continue
		}
		ev := b.evidence[res.File]
		f, err := b.in.Traces.Read(ctx, ev)
		if err != nil {
			b.fail("radio log", res, fmt.Sprintf("its traces could not be read: %v", err), true)
			continue
		}
		if len(f.Logs) != 1 {
			b.fail("radio log", res, fmt.Sprintf("its traces hold %d logs, and a radio log has one", len(f.Logs)), false)
			continue
		}
		lg := f.Logs[0]
		p := Radio{ID: "txlog:" + idPrefix(res.SHA256), File: FileRef{Path: res.File, SHA256: res.SHA256, Bytes: wire.Int(ev.Size), Name: path.Base(res.File)},
			Context: "flight", Model: modelOf(res.File), Note: b.note("txlog:" + idPrefix(res.SHA256))}
		if err := radioFacts(lg, &p); err != nil {
			b.hold("radio log", res.File, "not-measured", err.Error())
			continue
		}
		tc, _ := lg.Column("time_ms")
		p.At = stamp(tc.Data[0], b.offset)
		p.EndedAt = stamp(tc.Data[len(tc.Data)-1], b.offset)
		p.SourceTime = SourceTime{Value: strings.Replace(lg.Info["start"], "T", " ", 1), Zone: b.rep.Zone, Basis: "configuration"}
		b.radioID[res.File] = p.ID
		b.ids[p.ID] = true
		if err := b.add(TypeRadio, p.ID, p); err != nil {
			return err
		}
	}
	return nil
}

// blackbox proposes each blackbox log that has a placement the bars let through,
// and that placement after it.
func (b *build) blackbox(ctx context.Context) error {
	for _, res := range b.in.Align.Results {
		if res.Job != align.BlackboxJob {
			continue
		}
		if res.Status != align.StatusOK && !judged(res) {
			b.fail("blackbox log", res, res.Reason, res.RetryMayHelp)
			continue
		}
		for _, u := range res.Unplaced {
			b.state[boxID(res.SHA256, u.Log)] = ReasonNoPartner
			b.hold("blackbox log", fmt.Sprintf("%s log %d", res.File, u.Log), ReasonNoPartner, u.Reason)
		}
		for _, d := range res.Duplicates {
			b.state[boxID(res.SHA256, d.Log)] = ReasonDuplicate
		}
		if len(res.Placements) == 0 {
			continue
		}
		f, err := b.in.Traces.Read(ctx, b.evidence[res.File])
		if err != nil {
			return fmt.Errorf("%w: the traces of %s: %w", ErrNotAnswering, res.File, err)
		}
		if err := b.readDecoderLabel(ctx); err != nil {
			return err
		}
		for _, pl := range res.Placements {
			if err := b.boxLog(res, f, pl); err != nil {
				return err
			}
		}
	}
	return nil
}

// judged says align reached a verdict on the logs of a file, even when it says
// that some could not be placed: that is a result, held with its reasons. A file
// that failed with no verdict on any log gave no result at all.
func judged(res align.Result) bool {
	return len(res.Placements)+len(res.Duplicates)+len(res.Unplaced) > 0
}

// carry records that a field of a fact is the one Anam holds, because the
// workbench cannot measure it. The report lists these as carried and not measured.
func (b *build) carry(typ, field, id, why string) {
	k := [2]string{typ, field}
	b.carried[k] = append(b.carried[k], id)
	b.carryWhy[k] = why
}

// leaveOutCells records that a blackbox fact has no cell count, for the report:
// the field is left out, and nothing is guessed or carried for it.
func (b *build) leaveOutCells(f Blackbox, lg traces.Log) {
	if f.Battery != nil && !f.Battery.Cells.IsZero() {
		return
	}
	why := "the voltage at the start is more than eight cells could hold at the header's greatest cell voltage"
	if _, ok := lg.Info["vbat_ref"]; !ok {
		why = "the cache holds no cell voltages of the log's header"
	}
	b.noCells[why] = append(b.noCells[why], f.ID)
}

// noCellsReport says which blackbox facts leave battery.cells out, and why.
func (b *build) noCellsReport() {
	for _, why := range slices.Sorted(maps.Keys(b.noCells)) {
		ids := b.noCells[why]
		slices.Sort(ids)
		b.rep.Assumptions = append(b.rep.Assumptions, fmt.Sprintf("battery.cells is left out of %d blackbox facts (%s), since %s.", len(ids), strings.Join(ids, ", "), why))
	}
}

// readDecoderLabel reads the decoder's label once. A git that could not be asked
// stops the run before anything is written, and so does a cancelled context: those
// are the machine's, and a retry may help (exit 3). A decoder that git says is not
// from a checkout has no label, which leaves decoder.version out, unless Anam
// holds a version for a fact that this run proposes, which is a stop that asks for
// blackbox_decode_label (exit 2): see checkLabel.
func (b *build) readDecoderLabel(ctx context.Context) error {
	if b.decoderRead {
		return nil
	}
	label, err := b.in.Traces.DecoderLabel(ctx)
	switch {
	case err == nil:
	case errors.Is(err, blackbox.ErrNotCheckout):
		b.noLabel = err
		b.rep.Assumptions = append(b.rep.Assumptions,
			fmt.Sprintf("The blackbox facts leave out decoder.version, since %v. Set blackbox_decode_label in the machine config to name the decoder.", err))
	default:
		return fmt.Errorf("%w: the decoder's label: %w", ErrNotAnswering, err)
	}
	b.decoderRead, b.decoder = true, label
	return nil
}

// checkLabel stops a run that would take decoder.version away from a fact Anam
// holds it for: the decoder has no label, and a field that is there is not left
// out for want of a name.
func (b *build) checkLabel(f Blackbox) error {
	if b.noLabel == nil {
		return nil
	}
	old, ok := b.live[TypeBlackbox+"\x00"+f.ID]
	if !ok {
		return nil
	}
	var held struct {
		Decoder struct {
			Version string `json:"version"`
		} `json:"decoder"`
	}
	if json.Unmarshal(old.Payload, &held) == nil && held.Decoder.Version != "" {
		return fmt.Errorf("%w: Anam holds decoder.version %q for %s and this run would remove it, since %w; set blackbox_decode_label in the machine config to name the decoder",
			ErrUsage, held.Decoder.Version, f.ID, b.noLabel)
	}
	return nil
}

func boxID(sha string, log int) string { return fmt.Sprintf("bblog:%s/%d", idPrefix(sha), log) }

func (b *build) boxLog(res align.Result, f traces.File, pl align.Placement) error {
	id := boxID(res.SHA256, pl.Log)
	what := fmt.Sprintf("%s log %d", res.File, pl.Log)
	if reason, detail := judgeLog(pl); reason != "" {
		b.state[id] = reason
		b.hold("blackbox log", what, reason, detail)
		return nil
	}
	radioID := b.radioID[pl.RadioFile]
	if radioID == "" {
		b.state[id] = ReasonNoPartner
		b.hold("blackbox log", what, ReasonNoPartner, "its radio log, "+pl.RadioFile+", is not among the facts proposed")
		return nil
	}
	i := slices.IndexFunc(f.Logs, func(l traces.Log) bool { return l.Index == pl.Log })
	if i < 0 {
		return fmt.Errorf("%w: %s: the traces hold no log %d", ErrInvalid, res.File, pl.Log)
	}
	placement := b.placement(id, TypeBlackbox, radioID, TypeRadio, pl)
	fact := Blackbox{ID: id, File: FileRef{Path: res.File, SHA256: res.SHA256, Bytes: wire.Int(b.evidence[res.File].Size)},
		LogIndex: wire.Int(int64(pl.Log)), At: stamp(pl.StartMs, b.offset), Note: b.note(id),
		Timing: b.timing(pl.StartMs, pl.UncertaintyMs, fmt.Sprintf("First frame placed on the radio clock by %s against %s. Placement %s.", pl.Method, path.Base(pl.RadioFile), placement.ID))}
	if err := blackboxFacts(f.Logs[i], &fact, b.decoder); err != nil {
		b.state[id] = "not-measured"
		b.hold("blackbox log", what, "not-measured", err.Error())
		return nil
	}
	if err := b.checkLabel(fact); err != nil {
		return err
	}
	b.leaveOutCells(fact, f.Logs[i])
	b.state[id] = "placed:" + pl.Method
	b.ids[id] = true
	if err := b.add(TypeBlackbox, id, fact); err != nil {
		return err
	}
	b.placed[placement.ID] = true
	return b.add(TypePlacement, placement.ID, placement)
}

// timing is the bounds of a time that was placed with an uncertainty, which are
// absent when it is unknown. The window and the placement come from one value in
// one run, so the fact's time and its placement cannot disagree (review H4).
func (b *build) timing(startMs int64, unc *int64, note string) Timing {
	t := Timing{Basis: "synced", Note: note}
	if unc != nil {
		t.Earliest = stamp(startMs-*unc, b.offset)
		t.Latest = stamp(startMs+*unc, b.offset)
	}
	return t
}

// placement is the analysis.placement payload of a log on its radio log.
func (b *build) placement(targetID, targetType, refID, refType string, pl align.Placement) Placement {
	p := Placement{
		SessionAt: b.sessionAt, Method: pl.Method, Status: StatusPlaced,
		Target: Ref{Source, targetType, targetID}, Reference: Ref{Source, refType, refID},
		OffsetMs: wire.Int(pl.OffsetMs),
	}
	if pl.UncertaintyMs != nil {
		p.UncertaintyMs = wire.Int(*pl.UncertaintyMs)
	}
	if pl.Correlation != nil {
		p.Correlation = wire.Fixed(*pl.Correlation, 3)
	}
	// A log placement carries a throttle fit's residual only. Version 2 has
	// sticks_residual_us, but sending it for a pack-power-on or sticks-fit log would
	// supersede the six pack-power-on placements Anam holds on 12-12 and mix a log
	// change into the clip wave, so the sticks' residual stays in the workbench
	// until a wave of its own (rung 3.4 review; for Matt to say).
	if pl.ResidualUs != nil {
		p.ResidualUs = wire.Fixed(*pl.ResidualUs, 1)
	}
	p.ID = identity(p)
	return p
}

// identity is the placement's id, built as the live definition's template builds
// it: placement:{target source}|{type}|{id}|{reference source}|{type}|{id}|{method}.
func identity(p Placement) string {
	return strings.Join([]string{"placement:" + p.Target.Source, p.Target.Type, p.Target.ID, p.Reference.Source, p.Reference.Type, p.Reference.ID, p.Method}, "|")
}

func (b *build) hold(kind, what, reason, detail string) {
	b.rep.Held = append(b.rep.Held, Held{Kind: kind, What: what, Reason: reason, Detail: detail})
}

// fail holds a file whose align or extract result failed, with its reason. What
// Anam holds of that file is left as it is, since nothing was measured to say
// otherwise, and the run is not whole.
func (b *build) fail(kind string, res align.Result, reason string, retry bool) {
	b.hold(kind, res.File, ReasonFileFailed, reason)
	b.failures = append(b.failures, failure{kind: kind, file: res.File, reason: reason, retry: retry})
	b.failedSHA[shaPrefix(res.SHA256)] = true
	delete(b.failedSHA, "")
	if kind == "radio log" {
		b.radioFailed = true
	}
}

// incomplete is the stop for a run in which a file failed. The report keeps what
// the other files gave. When a retry may help, or a radio log failed (every
// pairing rests on it), nothing is written, and the exit is 3 for a retry and 1
// for the rest. When a blackbox log or a clip failed and no retry would help, the
// rest of the session is proposed and written, and the run is still not ok and
// exits 1. Either way what Anam holds of the failed file is left as it is.
func (b *build) incomplete() error {
	if len(b.failures) == 0 {
		return nil
	}
	retry, blocking := false, false
	var names []string
	for _, f := range b.failures {
		retry = retry || f.retry
		blocking = blocking || f.retry || f.kind == "radio log"
		names = append(names, f.file)
	}
	var err error
	if blocking {
		for i := range b.rep.Files {
			b.rep.Files[i].Outcome = "not written, the proposal is not whole"
		}
		err = fmt.Errorf("%w: %d of the session's files failed (%s), so their facts and placements on Anam are left as they are and nothing is written",
			ErrIncomplete, len(names), strings.Join(names, ", "))
	} else {
		err = fmt.Errorf("%w: %d of the session's files failed (%s) and no retry would help, so their facts and placements on Anam are left as they are and the rest is written: %w",
			ErrIncomplete, len(names), strings.Join(names, ", "), ErrPartial)
	}
	if retry {
		err = fmt.Errorf("%w: %w", ErrRetryable, err)
	}
	return err
}

// render writes the file: a header of // lines and then one envelope a line,
// each in canonical form, so that a line's hash is the SHA-256 of its payload's
// canonical form, which is the hash Anam keeps (the envelope's type is not in it).
func (b *build) render() []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "// source: %s\n// workbench: %s\n// session: session:%s\n", Source, b.in.Version, b.in.Session)
	fmt.Fprintf(&out, "// watermark: %d\n", b.facets.W)
	var defs []string
	for _, typ := range Types {
		defs = append(defs, fmt.Sprintf("%s v%d", typ, b.defs[typ].Version))
	}
	fmt.Fprintf(&out, "// definitions: %s\n", strings.Join(defs, ", "))
	out.WriteString(heldHeaders(b.rep.Facts, Types))
	for _, l := range b.lines {
		fmt.Fprintf(&out, "{\"payload\":%s,\"type\":%q}\n", l.payload, l.typ)
	}
	return out.Bytes()
}
