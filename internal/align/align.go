// Package align places each blackbox log on the radio's clock. It reads only the
// traces extract left in the cache and the session folder, so it runs with Anam
// down, and it is not a heavy job: the one tool it starts is blackbox_decode
// --help, which prints the decoder's version that names a blackbox log's cache
// entry and returns at once, and it never takes the heavy slot. A ReadOnly run, which status makes, opens the cache without claiming it, and with a DecoderVersion to hand starts no tool at all.
package align

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// ReportSchema names the align report in the CLI contract.
const ReportSchema = "workbench.align/1"

// PlacementSchema names the placement value in the contract. Version 2 added
// offset_ms and uncertainty_ms, and moved the residual of the sticks out of
// residual_us, which now holds the throttle's only, into sticks_residual_us. A
// reader of version 1 would have taken a sticks residual for a throttle one, so
// the change is not one a reader can ignore.
const PlacementSchema = "workbench.placement/2"

// The job names of the results.
const (
	BlackboxJob = "blackbox-align"
	RadioJob    = "radio-read"
)

// Statuses of one result, as in the extract report.
const (
	StatusOK      = extract.StatusOK
	StatusFailed  = extract.StatusFailed
	StatusSkipped = extract.StatusSkipped
)

// Placement is where one blackbox log sits on the radio's clock, and the
// evidence for it. It is a value: aligning again with a better method gives a
// new one, and nothing edits an old one.
type Placement struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	// File is the evidence file, relative to the data root, and Log the log in it
	// counted from one.
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Log    int    `json:"log"`
	// RadioFile is the armed radio log it was paired with.
	RadioFile string `json:"radio_file"`
	// Start is the log's first frame on the radio clock, and PowerOn the FC's
	// power-on, which is Start less the first frame's time since power-on. The
	// Ms fields are the same instants as milliseconds of the radio's local wall
	// clock, read as if it were UTC, as the radio traces have it; they are not
	// UTC. The strings carry the zone when the session file gives it.
	Start     string `json:"start"`
	StartMs   int64  `json:"start_ms"`
	PowerOn   string `json:"power_on"`
	PowerOnMs int64  `json:"power_on_ms"`
	// OffsetMs is Start less the first row of the radio log it was paired with,
	// the reference of the placement. It is the offset analysis.placement carries.
	OffsetMs int64 `json:"offset_ms"`
	// UncertaintyMs bounds how far Start may be from the log's true first frame,
	// in whole milliseconds rounded up, by the method's own reckoning. It is
	// absent when unknown, as for a first-row placement.
	UncertaintyMs *int64 `json:"uncertainty_ms,omitempty"`
	// Method says what placed it.
	Method string `json:"method"`
	// Correlation is Pearson's correlation of the fitted sticks at the placement:
	// the throttle for a throttle fit, the mean over the sticks that moved
	// otherwise, and null when nothing moved. ResidualUs is the RMS difference of
	// the throttle in microseconds of pulse width, set for a throttle fit only.
	// SticksResidualUs is the same over the sticks that moved, for the other
	// methods. They keep full precision; the fixed scale Anam wants is applied
	// when a placement becomes a fact (rung 3.3).
	Correlation      *float64 `json:"correlation"`
	ResidualUs       *float64 `json:"residual_us,omitempty"`
	SticksResidualUs *float64 `json:"sticks_residual_us,omitempty"`
	// CrossChecks compare all four sticks at the placement.
	CrossChecks []Agreement `json:"cross_checks"`
	Confidence  string      `json:"confidence"`
	// Pack is the number of the pack the log belongs to, from one in time order,
	// and Battery its name when the session file names it.
	Pack    int      `json:"pack"`
	Battery string   `json:"battery,omitempty"`
	Notes   []string `json:"notes"`
}

// Report is the one JSON document the command writes to stdout.
type Report struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	Session string `json:"session"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	// RadioUTCOffset is the radio's zone from the session file, empty when the
	// session has none, and then the times are the radio's own clock.
	RadioUTCOffset string     `json:"radio_utc_offset,omitempty"`
	Search         Search     `json:"search"`
	Results        []Result   `json:"results"`
	Radio          []RadioLog `json:"radio_logs"`
	Packs          Packs      `json:"packs"`
	Summary        Summary    `json:"summary"`

	code int
}

// Search says how a log was looked for on the radio clock.
type Search struct {
	SpanS  float64 `json:"span_s"`
	StepMs int     `json:"step_ms"`
}

// ExitCode follows the CLI contract, as extract's does.
func (r Report) ExitCode() int { return r.code }

// Summary counts the results and the placements.
type Summary struct {
	OK         int `json:"ok"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
	Placed     int `json:"placed"`
	Duplicates int `json:"duplicates"`
}

// Result is the outcome of the job on one file. A blackbox file's result lists
// the placements of its logs, the logs it dropped as duplicates and the logs it
// could not place.
type Result struct {
	Job          string      `json:"job"`
	File         string      `json:"file"`
	SHA256       string      `json:"sha256,omitempty"`
	Status       string      `json:"status"`
	Reason       string      `json:"reason,omitempty"`
	RetryMayHelp bool        `json:"retry_may_help,omitempty"`
	Placements   []Placement `json:"placements,omitempty"`
	Duplicates   []Duplicate `json:"duplicates,omitempty"`
	Unplaced     []Unplaced  `json:"unplaced,omitempty"`
	// Warnings say what a reader of the result must know, such as that a file
	// repeats logs of other files.
	Warnings []string `json:"warnings,omitempty"`

	code int // the exit code a skipped result asks for
}

// NeedsExtract says the file was skipped because extract has not run on it, or
// on a radio log it would be paired with.
func (r Result) NeedsExtract() bool { return r.Status == StatusSkipped && r.code == exitMissedStep }

// DependencyDown says the file was skipped because something it needs did not
// answer: the data root or the decoder.
func (r Result) DependencyDown() bool { return r.Status == StatusSkipped && r.code == exitDependency }

// Options are the caller's choices.
type Options struct {
	// Version is the workbench version named in the report.
	Version string
	// Log receives progress lines. Nil discards them.
	Log *slog.Logger
	// Deadline bounds the data root probe and the folder read. Zero is 30 seconds.
	Deadline time.Duration
	// ReadOnly reads the cache as jobs.OpenReader does, so the run makes no
	// directory, writes no marker and claims nothing: it is how status looks.
	// A cache that is not there holds nothing, and every log is skipped as not
	// extracted. A run that is not ReadOnly opens the cache as extract does.
	ReadOnly bool
	// DecoderVersion, when set, gives the decoder's version in place of starting
	// blackbox_decode --help to ask, so a caller that has asked already starts
	// no tool here. It applies to a ReadOnly run.
	DecoderVersion func(ctx context.Context) (string, error)
}

// Run aligns the blackbox logs of a session. It always returns a report. A
// problem that stops the whole run is in Error and in the exit code.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	r := Report{Schema: ReportSchema, Version: opt.Version, Session: extract.SessionName(name), Results: []Result{},
		Search: Search{SpanS: searchSpan, StepMs: int(searchStep * 1000)}, Radio: []RadioLog{}, Packs: Packs{List: []Pack{}}}
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	folder, code, err := extract.ReadFolder(cfg.DataRoot, r.Session, opt.Deadline)
	if err != nil {
		r.Error, r.code = err.Error(), code
		return r
	}
	tr, closeTraces, err := openTraces(cfg, opt)
	if err != nil {
		r.Error, r.code = err.Error(), 3
		return r
	}
	defer func() { _ = closeTraces() }()

	in := input{}
	if meta, ok := folder.Metadata(); ok {
		in.offset = meta.RadioUTCOffset
		in.names = meta.BatteryNames
		in.order = meta.PackOrder
		r.RadioUTCOffset = meta.RadioUTCOffset
	}
	l := &loader{ctx: ctx, tr: tr, log: opt.Log}
	var files []loaded
	for _, ev := range folder.Evidence() {
		kind, ok := extract.Kind(ev)
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			r.Error, r.code = "interrupted before the last file was read", 3
			break
		}
		files = append(files, l.load(ev, kind))
	}
	if r.code == 0 {
		r.assemble(in, files)
	}
	r.finish()
	return r
}

// openTraces opens the cache for the run, and the function that closes it.
func openTraces(cfg config.Config, opt Options) (cachedTraces, func() error, error) {
	if !opt.ReadOnly {
		tr, err := extract.OpenTraces(cfg)
		if err != nil {
			return nil, nil, err
		}
		return tr, tr.Close, nil
	}
	tr, err := extract.OpenTracesReader(cfg, opt.DecoderVersion)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Nothing was ever extracted on this machine.
		return emptyCache{}, func() error { return nil }, nil
	case err != nil:
		return nil, nil, err
	}
	return tr, tr.Close, nil
}

// emptyCache is a cache with nothing in it: every log is not extracted.
type emptyCache struct{}

// Read finds nothing.
func (emptyCache) Read(context.Context, session.Evidence) (traces.File, error) {
	return traces.File{}, extract.ErrNotExtracted
}

// Digest is the one the manifest declares, if any; nothing is read, since no log
// is looked up.
func (emptyCache) Digest(_ context.Context, ev session.Evidence) (string, error) {
	return ev.SHA256, nil
}

// loaded is one evidence file as align read it, or why it could not.
type loaded struct {
	ev     session.Evidence
	kind   string
	radio  *radio
	boxes  []*box
	status string // empty when the traces were read
	reason string
	retry  bool
	// code is the exit code a skip asks for: exitMissedStep when extract has not
	// run, and exitDependency when something is not answering.
	code int
}

// Exit codes of the CLI contract that a skipped file can ask for. A file with
// no cached traces is a step the caller missed, a usage problem; a decoder or
// data root that does not answer is a dependency.
const (
	exitMissedStep = 2
	exitDependency = 3
)

// cachedTraces is what align reads traces through: extract.Traces.
type cachedTraces interface {
	Read(ctx context.Context, ev session.Evidence) (traces.File, error)
	Digest(ctx context.Context, ev session.Evidence) (string, error)
}

type loader struct {
	ctx context.Context
	tr  cachedTraces
	log *slog.Logger
	// down is the first time the data root did not answer. A read that hangs
	// is abandoned, not stopped, so after one, every file that would need the
	// share again is skipped rather than given a timeout and a stuck reader of
	// its own. A file whose digest is declared needs only the cache.
	down error
}

func (l *loader) load(ev session.Evidence, kind string) loaded {
	out := loaded{ev: ev, kind: kind}
	if l.down != nil && ev.SHA256 == "" {
		out.status, out.retry, out.code = StatusSkipped, true, exitDependency
		out.reason = "not read, as the data root stopped answering for an earlier file: " + l.down.Error()
		return out
	}
	return l.read(out)
}

// notAnswering keeps the first error that says the data root did not answer.
func (l *loader) notAnswering(err error) {
	if l.down == nil && errors.Is(err, config.ErrNotAnswering) {
		l.down = err
	}
}

func (l *loader) read(out loaded) loaded {
	ev, kind := out.ev, out.kind
	f, err := l.tr.Read(l.ctx, ev)
	var failed *extract.FailedError
	switch {
	case err == nil:
	case errors.Is(err, extract.ErrNotExtracted):
		out.status, out.reason, out.retry, out.code = StatusSkipped, "no cached traces; run `workbench extract` on the session first", true, exitMissedStep
		return out
	case errors.Is(err, extract.ErrNoDecoder), errors.Is(err, config.ErrNotAnswering):
		out.status, out.reason, out.retry, out.code = StatusSkipped, err.Error(), true, exitDependency
		l.notAnswering(err)
		return out
	case errors.As(err, &failed):
		out.status, out.reason, out.retry = StatusFailed, failed.Error(), failed.RetryMayHelp
		return out
	default:
		out.status, out.reason, out.retry = StatusFailed, err.Error(), true
		return out
	}
	if out.ev.SHA256, err = l.tr.Digest(l.ctx, ev); err != nil {
		out.status, out.reason, out.retry = StatusFailed, err.Error(), true
		if errors.Is(err, config.ErrNotAnswering) {
			out.status, out.code = StatusSkipped, exitDependency
			l.notAnswering(err)
		}
		return out
	}
	switch kind {
	case traces.KindRadio:
		if out.radio, err = readRadio(ev.Path, out.ev.SHA256, f); err != nil {
			out.status, out.reason = StatusFailed, err.Error()
		}
	default:
		for _, lg := range f.Logs {
			out.boxes = append(out.boxes, &box{file: ev.Path, sha: out.ev.SHA256, index: lg.Index, digest: contentDigest(lg),
				log: slim(lg), single: len(f.Logs) == 1, duration: float64(lg.DurationUs) / 1e6})
		}
	}
	return out
}

// readRadio takes the one log of a radio log's traces. Extract writes exactly
// one, so any other count is traces that cannot be trusted, and is said so
// rather than leaving the radio log out unremarked.
func readRadio(file, sha string, f traces.File) (*radio, error) {
	if len(f.Logs) != 1 {
		return nil, fmt.Errorf("the cached traces of a radio log hold %d logs, not one", len(f.Logs))
	}
	lg := f.Logs[0]
	rd := &radio{file: file, sha: sha, log: lg, armed: armed(lg), duration: float64(lg.DurationUs) / 1e6}
	if c, ok := lg.Column("time_ms"); ok && len(c.Data) > 0 {
		rd.startMs = c.Data[0]
	}
	return rd, nil
}

// slim keeps the columns the fit reads, so the rest can be freed.
func slim(l traces.Log) traces.Log {
	keep := []string{"time_us", "rc_roll", "rc_pitch", "rc_yaw", "rc_throttle"}
	out := traces.Log{Index: l.Index, Rows: l.Rows, DurationUs: l.DurationUs}
	for _, name := range keep {
		if c, ok := l.Column(name); ok {
			out.Columns = append(out.Columns, c)
		}
	}
	return out
}

// contentDigest identifies a log by what it holds, so the same log in two files
// is the same. It covers every column's name, type, scale, labels and values,
// except energy. The decoder adds up energy from the current as it goes, and does
// not start again at each log of a file, so a log inside btfl_all.bbl carries the
// energy of every log before it and differs from the same log on its own.
func contentDigest(l traces.Log) string {
	h := sha256.New()
	var buf [8]byte
	for _, c := range l.Columns {
		if c.Name == "energy" {
			continue
		}
		_, _ = fmt.Fprintf(h, "%s|%s|%d|%s\n", c.Name, c.Type, c.Decimals, strings.Join(c.Strings, "\x00"))
		for _, v := range c.Data {
			binary.LittleEndian.PutUint64(buf[:], uint64(v)) //nolint:gosec,nolintlint // two's complement is the point
			_, _ = h.Write(buf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// assemble places the logs and writes the results, one per file in path order.
func (r *Report) assemble(in input, files []loaded) {
	// A radio log with no traces yet could be any of the pairs, so nothing is
	// placed until extract has run on it. A radio log that failed is left out.
	blocked, blockedCode := "", 0
	for _, f := range files {
		if f.kind == traces.KindRadio {
			switch f.status {
			case StatusSkipped:
				blocked, blockedCode = f.ev.Path+": "+f.reason, max(blockedCode, f.code)
			case StatusFailed:
				// Its result says so, and the others are still paired.
			default:
				if f.radio != nil {
					in.radios = append(in.radios, f.radio)
				}
			}
			continue
		}
		in.boxes = append(in.boxes, f.boxes...)
	}
	var out outcome
	if blocked == "" {
		out = compute(in)
		r.Radio, r.Packs = out.radios, out.packs
	}
	for _, f := range files {
		res := Result{Job: BlackboxJob, File: f.ev.Path, SHA256: f.ev.SHA256, Status: f.status, Reason: f.reason, RetryMayHelp: f.retry, code: f.code}
		if f.kind == traces.KindRadio {
			res.Job = RadioJob
		}
		switch {
		case f.status != "":
		case blocked != "" && f.kind != traces.KindRadio:
			res.Status, res.Reason, res.RetryMayHelp, res.code = StatusSkipped, "a radio log was skipped, so nothing can be paired: "+blocked, true, blockedCode
		case f.kind == traces.KindRadio:
			res.Status = StatusOK
		default:
			res.Status = StatusOK
			for _, b := range f.boxes {
				switch {
				case out.placements[b.key()].Schema != "":
					res.Placements = append(res.Placements, out.placements[b.key()])
				case out.dups[b.key()].Of != "":
					res.Duplicates = append(res.Duplicates, out.dups[b.key()])
				default:
					res.Unplaced = append(res.Unplaced, Unplaced{Log: b.index, Reason: out.unplaced[b.key()]})
				}
			}
			if n := len(res.Duplicates); n > 0 {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%d of %d logs repeat the content of logs in %s, so they are not placed again", n, len(f.boxes), duplicateSources(res.Duplicates)))
			}
			if len(res.Unplaced) > 0 {
				res.Status = StatusFailed
				res.Reason = fmt.Sprintf("%d of %d logs could not be placed", len(res.Unplaced), len(f.boxes)-len(res.Duplicates))
			}
		}
		r.Results = append(r.Results, res)
	}
}

func (r *Report) finish() {
	for _, res := range r.Results {
		switch res.Status {
		case StatusOK:
			r.Summary.OK++
		case StatusFailed:
			r.Summary.Failed++
		default:
			r.Summary.Skipped++
		}
		r.Summary.Placed += len(res.Placements)
		r.Summary.Duplicates += len(res.Duplicates)
	}
	r.OK = r.Error == "" && r.Summary.Failed == 0 && r.Summary.Skipped == 0
	skip := 0
	for _, res := range r.Results {
		if res.Status == StatusSkipped {
			skip = max(skip, cmp.Or(res.code, exitDependency))
		}
	}
	// A dependency has to answer first, then a missed step has to be taken,
	// and only then do failures say anything.
	switch {
	case r.code != 0: // set when the run stopped early
	case skip > 0:
		r.code = skip
	case r.Summary.Failed > 0:
		r.code = 1
	}
}

// duplicateSources names the files a result's duplicates repeat.
func duplicateSources(dups []Duplicate) string {
	var names []string
	for _, d := range dups {
		if !slices.Contains(names, d.Of) {
			names = append(names, d.Of)
		}
	}
	if len(names) > 3 {
		return fmt.Sprintf("%d other files", len(names))
	}
	return strings.Join(names, ", ")
}
