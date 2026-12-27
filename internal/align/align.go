// Package align places each blackbox log on the radio's clock. It reads only the
// traces extract left in the cache and the session folder, so it runs with Anam
// down, and it is not a heavy job: the one tool it starts is blackbox_decode
// --help, which prints the decoder's version that names a blackbox log's cache
// entry and returns at once, and it never takes the heavy slot. RunReader, which status uses, reads through a trace reader that cannot write, and with the decoder's version handed in starts no tool at all.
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
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// ReportSchema names the align report in the CLI contract.
const ReportSchema = "workbench.align/1"

// PlacementSchema names the placement value in the contract. Version 2 added
// offset_ms and uncertainty_ms, and moved the residual of the sticks out of
// residual_us, which now holds the throttle's only, into sticks_residual_us. A
// reader of version 1 would have taken a sticks residual for a throttle one, so
// the change is not one a reader can ignore. Version 3 added a second kind of
// placement, a clip placed on a blackbox log (Kind "clip"), with fields of its
// own: the reference, the chain to the radio clock, the correlation's margin,
// the residual in pixels and the clip's clock rate. A reader of version 2 takes
// every placement for a blackbox log's, so it must not be handed a clip's. A
// blackbox placement is unchanged but for the number. Version 4 added a third
// kind, a Zoom recording placed on a blackbox log by the tone of its motors
// (Kind "audio"), whose offset is the recording's first sample less the log's
// first frame and which carries the sound's travel time in it, as no clip's
// does. A reader of version 3 would take its offset for a picture's, so the
// number changed again, and log and clip placements are unchanged but for it.
const PlacementSchema = "workbench.placement/4"

// The job names of the results.
const (
	BlackboxJob = "blackbox-align"
	RadioJob    = "radio-read"
	VideoJob    = "video-align"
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
	// ClipsPlaced and ClipsUnplaced count the clips, and ClipPlacements their
	// placements on blackbox logs.
	ClipsPlaced    int `json:"clips_placed"`
	ClipsUnplaced  int `json:"clips_unplaced"`
	ClipPlacements int `json:"clip_placements"`
	// AudioPlaced and AudioUnplaced count the recordings, and AudioPlacements
	// their placements on blackbox logs.
	AudioPlaced     int `json:"audio_placed"`
	AudioUnplaced   int `json:"audio_unplaced"`
	AudioPlacements int `json:"audio_placements"`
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
	// ClipPlacements and Clip are a clip's result (job video-align): every
	// placement of it on a blackbox log, and what became of it.
	ClipPlacements []ClipPlacement `json:"clip_placements,omitempty"`
	Clip           *ClipSummary    `json:"clip,omitempty"`
	// AudioPlacements and Audio are a recording's result (job audio-align): every
	// placement of it on a blackbox log, and what became of it.
	AudioPlacements []AudioPlacement `json:"audio_placements,omitempty"`
	Audio           *AudioSummary    `json:"audio,omitempty"`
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
	// WithoutVideo leaves the clips out, for a caller that wants the logs only.
	WithoutVideo bool
	// WithoutAudio leaves the recordings out.
	WithoutAudio bool
}

// Run aligns the blackbox logs of a session, reading the traces through the
// cache as extract opens it. It always returns a report. A problem that stops
// the whole run is in Error and in the exit code.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	return run(ctx, cfg, name, opt, func() (TraceReader, func() error, error) {
		tr, err := extract.OpenTraces(cfg)
		if err != nil {
			return nil, nil, err
		}
		return tr, tr.Close, nil
	})
}

// RunReader is Run for a caller that only looks, as status does. It takes
// nothing but a trace reader, which can read and cannot write, so it cannot
// claim, make or change a cache however it is called. The caller opens and
// closes the reader.
func RunReader(ctx context.Context, cfg config.Config, name string, tr TraceReader, opt Options) Report {
	return run(ctx, cfg, name, opt, func() (TraceReader, func() error, error) {
		return tr, func() error { return nil }, nil
	})
}

func run(ctx context.Context, cfg config.Config, name string, opt Options, open func() (TraceReader, func() error, error)) Report {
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
	tr, closeTraces, err := open()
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
		if !ok || (kind == traces.KindVideo && opt.WithoutVideo) || (kind == extract.KindAudio && opt.WithoutAudio) {
			continue
		}
		if ctx.Err() != nil {
			r.Error, r.code = "interrupted before the last file was read", 3
			break
		}
		files = append(files, l.load(ev, kind))
	}
	// A cancel during the last file's read leaves no later file to notice it, and
	// that read failed because of the cancel, not because of the file.
	if r.code == 0 && ctx.Err() != nil {
		r.Error, r.code = "interrupted before the last file was read", 3
	}
	if r.code == 0 {
		r.assemble(ctx, in, files)
	}
	r.finish()
	return r
}

// loaded is one evidence file as align read it, or why it could not.
type loaded struct {
	ev     session.Evidence
	kind   string
	radio  *radio
	boxes  []*box
	series *video.Series
	// spec is a recording's spectrum.
	spec   *spectrum.File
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

// TraceReader is what align reads traces through: *extract.Traces. It can read
// what extract left in the cache and nothing else.
type TraceReader interface {
	Read(ctx context.Context, ev session.Evidence) (traces.File, error)
	Digest(ctx context.Context, ev session.Evidence) (string, error)
}

// SpectrumReader is what align reads a recording's spectrum through, when the
// trace reader it was given can: *extract.Traces can. A reader that cannot
// leaves the recordings unread, with that said.
type SpectrumReader interface {
	ReadSpectrum(ctx context.Context, ev session.Evidence) (spectrum.File, error)
}

type loader struct {
	ctx context.Context
	tr  TraceReader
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

// readEither reads a recording's spectrum or another file's traces, and says why
// the reader cannot when it cannot.
func (l *loader) readEither(ev session.Evidence, kind string) (f traces.File, sf spectrum.File, unreadable string, err error) {
	if kind != extract.KindAudio {
		f, err = l.tr.Read(l.ctx, ev)
		return f, sf, "", err
	}
	sr, ok := l.tr.(SpectrumReader)
	if !ok {
		return f, sf, "this trace reader cannot read a recording's spectrum", nil
	}
	sf, err = sr.ReadSpectrum(l.ctx, ev)
	return f, sf, "", err
}

func (l *loader) read(out loaded) loaded {
	ev, kind := out.ev, out.kind
	f, sf, unreadable, err := l.readEither(ev, kind)
	if unreadable != "" {
		out.status, out.reason, out.retry, out.code = StatusSkipped, unreadable, false, exitDependency
		return out
	}
	var failed *extract.FailedError
	switch {
	case err == nil:
	case errors.Is(err, extract.ErrNotExtracted), errors.Is(err, extract.ErrUnverified):
		out.status, out.reason, out.retry, out.code = StatusSkipped, "no cached traces; run `workbench extract` on the session first", true, exitMissedStep
		if err.Error() != extract.ErrNotExtracted.Error() { // it says which entry is unusable and why
			out.reason = err.Error() + "; run `workbench extract` on the session first"
		}
		return out
	// A cache the disk will not read says nothing of the file, so the file, and
	// every log a radio log it would pair with, is not known.
	case errors.Is(err, extract.ErrNoDecoder), errors.Is(err, extract.ErrNoFFmpeg), errors.Is(err, config.ErrNotAnswering), errors.Is(err, extract.ErrCache):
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
	case extract.KindAudio:
		out.spec = &sf
	case traces.KindRadio:
		if out.radio, err = readRadio(ev.Path, out.ev.SHA256, f); err != nil {
			out.status, out.reason = StatusFailed, err.Error()
		}
	case traces.KindVideo:
		s, err := video.FromFile(f)
		if err != nil {
			out.status, out.reason, out.retry = StatusFailed, "cached camera motion unreadable: "+err.Error(), true
			return out
		}
		out.series = &s
	default:
		for _, lg := range f.Logs {
			g, gerr := newGyro(lg)
			out.boxes = append(out.boxes, &box{file: ev.Path, sha: out.ev.SHA256, index: lg.Index, digest: contentDigest(lg),
				log: slim(lg), single: len(f.Logs) == 1, duration: float64(lg.DurationUs) / 1e6, gyro: g, gyroErr: gerr, armGapMs: armGap(lg)})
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
	rd := &radio{file: file, sha: sha, log: lg, armed: armed(lg), duration: radioArmedDuration(lg)}
	if c, ok := lg.Column("time_ms"); ok && len(c.Data) > 0 {
		rd.startMs = c.Data[0]
	}
	return rd, nil
}

// radioArmedDuration is the span of the radio log's armed rows in seconds, so a
// long arming-blocked tail or prefix ("!") does not keep the log from pairing
// with its blackbox arm. It falls back to the full log length when no armed
// window or clock column is present.
func radioArmedDuration(lg traces.Log) float64 {
	if lo, hi, ok := radiolog.ArmedWindow(lg); ok {
		if tc, okT := lg.Column("time_ms"); okT && hi <= len(tc.Data) {
			return float64(tc.Data[hi-1]-tc.Data[lo]) / 1000
		}
	}
	return float64(lg.DurationUs) / 1e6
}

// slim keeps the columns the fit reads, so the rest can be freed.
func slim(l traces.Log) traces.Log {
	keep := []string{"time_us", "rc_roll", "rc_pitch", "rc_yaw", "rc_throttle", "erpm_0", "erpm_1", "erpm_2", "erpm_3"}
	out := traces.Log{Index: l.Index, Rows: l.Rows, DurationUs: l.DurationUs}
	for _, key := range []string{"motor_poles", "thr_mid", "thr_expo", "thr_hover"} {
		if v, ok := l.Info[key]; ok {
			if out.Info == nil {
				out.Info = map[string]string{}
			}
			out.Info[key] = v
		}
	}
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
// collect adds the radio logs and blackbox logs that were read to in, and says
// what keeps the logs from being paired, if anything.
func (in *input) collect(files []loaded) (blocked string, blockedCode int) {
	// A radio log with no traces yet could be any of the pairs, so nothing is
	// placed until extract has run on it. A radio log that failed is left out.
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
	return blocked, blockedCode
}

func (r *Report) assemble(ctx context.Context, in input, files []loaded) {
	blocked, blockedCode := in.collect(files)
	var out outcome
	if blocked == "" {
		out = compute(in)
		r.Radio, r.Packs = out.radios, out.packs
	}
	logs := in.clipLogs(out)
	fits, shared := fitClips(files, logs, blocked != "")
	for _, f := range files {
		res := Result{Job: BlackboxJob, File: f.ev.Path, SHA256: f.ev.SHA256, Status: f.status, Reason: f.reason, RetryMayHelp: f.retry, code: f.code}
		switch f.kind {
		case traces.KindRadio:
			res.Job = RadioJob
		case traces.KindVideo:
			res.Job = VideoJob
		case extract.KindAudio:
			res.Job = AudioJob
		}
		switch {
		case f.status != "":
		case blocked != "" && f.kind != traces.KindRadio:
			res.Status, res.Reason, res.RetryMayHelp, res.code = StatusSkipped, "a radio log was skipped, so nothing can be paired: "+blocked, true, blockedCode
		case f.kind == traces.KindRadio:
			res.Status = StatusOK
		case f.kind == traces.KindVideo:
			in.placeClipResult(&res, f, logs, fits[f.ev.Path], shared[f.ev.Path])
		case f.kind == extract.KindAudio:
			in.placeAudioResult(ctx, &res, f, logs)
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
		r.Summary.ClipPlacements += len(res.ClipPlacements)
		r.Summary.AudioPlacements += len(res.AudioPlacements)
		if res.Audio != nil {
			if res.Audio.Outcome == "placed" {
				r.Summary.AudioPlaced++
			} else {
				r.Summary.AudioUnplaced++
			}
		}
		if res.Clip != nil {
			if res.Clip.Outcome == "placed" {
				r.Summary.ClipsPlaced++
			} else {
				r.Summary.ClipsUnplaced++
			}
		}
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

// armGap is how long before a log's first frame the flight controller armed, in
// milliseconds, from the sync beep extract kept in the log's info. It is nil when
// the log has none.
func armGap(l traces.Log) *int64 {
	beep, err := strconv.ParseInt(l.Info[blackbox.SyncBeepKey], 10, 64)
	tc, ok := l.Column("time_us")
	if err != nil || !ok || len(tc.Data) == 0 {
		return nil
	}
	gap := (tc.Data[0] - beep) / 1000
	return &gap
}
