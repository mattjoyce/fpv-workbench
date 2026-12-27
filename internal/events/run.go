package events

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// Exit codes of the CLI contract, as align has them.
const (
	exitData       = 1
	exitUsage      = 2
	exitDependency = 3
)

// Definer is what Run asks of Anam: the live definition of a type. It is the one
// thing it needs from Anam, and without it nothing is reported (the kinds could
// not be said to be valid).
type Definer interface {
	Definition(ctx context.Context, typ string) (anam.Definition, error)
}

// Reader is what Run reads the cache through: *extract.Traces, which can read what
// extract left and cannot write.
type Reader = align.TraceReader

// Options are the caller's choices.
type Options struct {
	// Version is the workbench version named in the report.
	Version string
	// Log receives progress lines. Nil discards them.
	Log *slog.Logger
	// Deadline bounds the data root probe and the folder read. Zero is 30 seconds.
	Deadline time.Duration
	// Params are the thresholds. The zero value is DefaultParams.
	Params Params
	// Record answers for the live definition. Nil reads it from the Anam the config
	// names.
	Record Definer
	// Traces reads the cache. Nil opens it to read, as status does: it makes no
	// directory, writes no marker and takes no slot.
	Traces Reader
}

// Run finds the events of a session. It reads the cache, the placements align
// makes from it and the live definition of the event type, and writes nothing. It
// always returns a report, and a problem that stops the run is in Error and in the
// exit code.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	if opt.Params == (Params{}) {
		opt.Params = DefaultParams()
	}
	r := newReport(opt.Version, extract.SessionName(name), opt.Params)
	if err := opt.Params.valid(); err != nil {
		r.stop(exitUsage, err)
		return r
	}
	checked, code, err := checkTable(ctx, cfg, opt)
	if err != nil {
		r.stop(code, err)
		return r
	}
	r.Definition = Definition{Type: Type, Version: checked.Definition}
	r.Mappings = checked.Mappings()

	folder, code, err := extract.ReadFolder(cfg.DataRoot, r.Session, opt.Deadline)
	if err != nil {
		r.stop(code, err)
		return r
	}
	tr := opt.Traces
	if tr == nil {
		t, err := extract.OpenTracesReader(cfg, nil)
		if err != nil {
			r.stop(exitDependency, err)
			return r
		}
		defer func() { _ = t.Close() }()
		tr = t
	}
	rep := align.RunReader(ctx, cfg, r.Session, tr, align.Options{Version: opt.Version, Log: opt.Log, Deadline: opt.Deadline, WithoutAudio: true})
	if code, err := alignStop(rep); err != nil {
		r.stop(code, err)
		return r
	}
	evidence := map[string]session.Evidence{}
	for _, ev := range folder.Evidence() {
		evidence[ev.Path] = ev
	}
	return Assemble(ctx, r.Session, opt.Version, rep, tr, evidence, checked, opt)
}

// Assemble is the part of Run that reads the cache: it finds the events of the
// logs align placed and of the radio logs, for a caller that already holds align's
// report, the cache and the class table checked against the live definition (as
// `propose` does, which reads align once for both of its files). It reads and
// writes nothing else. Its report is what Run's is for the same inputs.
func Assemble(ctx context.Context, name, version string, rep align.Report, tr Reader, evidence map[string]session.Evidence, checked Checked, opt Options) Report {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Params == (Params{}) {
		opt.Params = DefaultParams()
	}
	r := newReport(version, name, opt.Params)
	r.Definition = Definition{Type: Type, Version: checked.Definition}
	r.Mappings = checked.Mappings()
	r.RadioUTCOffset = rep.RadioUTCOffset
	assemble(ctx, &r, rep, tr, evidence, checked, opt)
	return r
}

// assemble reads the cache for the logs align placed and the clips it fitted, and
// fills the report. It is a function of align's report and the cache, so a test
// can hand it both.
func assemble(ctx context.Context, r *Report, rep align.Report, tr Reader, evidence map[string]session.Evidence, checked Checked, opt Options) {
	w := &worker{ctx: ctx, tr: tr, ev: evidence, r: r, log: opt.Log, zone: rep.RadioUTCOffset}
	w.clips = NewClips(rep.Results, w.clipLengths(rep.Results))
	r.Clips = w.clips
	w.b = builder{checked: checked, params: opt.Params, clips: w.clips}
	for _, res := range rep.Results {
		if ctx.Err() != nil {
			cancelled(r)
			return
		}
		switch res.Job {
		case align.BlackboxJob:
			w.blackbox(res)
		case align.RadioJob:
			w.radio(res)
		case align.VideoJob:
			// A clip that failed leaves events with no clip and no reason, so it is said.
			// A clip that was not placed is an answer and not a failure.
			if res.Status != align.StatusOK {
				w.skip(exitData, res.File, 0, res.Reason, res.RetryMayHelp)
			}
		}
	}
	// A cancel during the last file's read leaves no later file to notice it.
	if ctx.Err() != nil {
		cancelled(r)
		return
	}
	r.finish(checked)
}

// cancelled drops what a run found before it was stopped, since a half read
// session is not a report, and says why.
func cancelled(r *Report) {
	r.Events, r.Arms, r.Skipped, r.Duplicates = []Event{}, []ArmReport{}, []Skipped{}, 0
	r.stop(exitDependency, errors.New("interrupted before the last file was read"))
}

// checkTable reads the live definition and holds the class table to it.
func checkTable(ctx context.Context, cfg config.Config, opt Options) (Checked, int, error) {
	rec := opt.Record
	if rec == nil {
		client, err := anam.New(cfg.AnamURL, cfg.TokenFile, 0)
		if err != nil {
			return Checked{}, exitUsage, err
		}
		defer client.Close()
		rec = client
	}
	d, err := rec.Definition(ctx, Type)
	if err != nil {
		return Checked{}, exitDependency, fmt.Errorf("reading the live definition of %s: %w", Type, err)
	}
	c, err := Check(d.Version, d.Schema)
	if err != nil {
		return Checked{}, exitData, err
	}
	return c, 0, nil
}

// alignStop says why align's report cannot be built on: it stopped, or a file it
// needs was not extracted or did not answer. A file that failed is not a stop; it
// is left out and said so.
func alignStop(r align.Report) (int, error) {
	if r.Error != "" {
		code := r.ExitCode()
		if code == 0 {
			code = exitData
		}
		return code, fmt.Errorf("align: %s", r.Error)
	}
	for _, res := range r.Results {
		switch {
		case res.DependencyDown():
			return exitDependency, fmt.Errorf("align skipped %s: %s", res.File, res.Reason)
		case res.NeedsExtract():
			return exitUsage, fmt.Errorf("%s: %s", res.File, res.Reason)
		}
	}
	return 0, nil
}

// worker holds what one run reads as it goes. It is used by one goroutine, one
// file at a time.
type worker struct {
	ctx   context.Context
	tr    Reader
	ev    map[string]session.Evidence
	r     *Report
	log   *slog.Logger
	zone  string
	clips Clips
	b     builder
}

// skip leaves an input out and says why. The run's exit code rises to the code of
// the worst skip. A skip that a retry may fix is the machine's and exits 3, as in
// propose, whatever else it is; one that no retry would fix is data and exits 1,
// and one that needs a step the caller missed exits 2.
func (w *worker) skip(code int, file string, logIndex int, reason string, retry bool) {
	if retry && code == exitData {
		code = exitDependency
	}
	w.r.Skipped = append(w.r.Skipped, Skipped{File: file, Log: logIndex, Reason: reason, RetryMayHelp: retry})
	w.r.code = max(w.r.code, code)
}

// read gets the traces of a file of the session, or says why it could not.
func (w *worker) read(file string) (traces.File, bool) {
	ev, ok := w.ev[file]
	if !ok {
		w.skip(exitData, file, 0, "the file is not in the session folder", false)
		return traces.File{}, false
	}
	f, err := w.tr.Read(w.ctx, ev)
	if err != nil {
		if errors.Is(err, extract.ErrNotExtracted) || errors.Is(err, extract.ErrUnverified) {
			w.skip(exitUsage, file, 0, err.Error()+"; run `workbench extract` on the session first", false)
			return traces.File{}, false
		}
		down := errors.Is(err, config.ErrNotAnswering) || errors.Is(err, extract.ErrCache) || errors.Is(err, extract.ErrNoDecoder) || errors.Is(err, extract.ErrNoFFmpeg)
		// A failure extract stored says whether a retry could help, and that is kept.
		var failed *extract.FailedError
		if errors.As(err, &failed) {
			down = down || failed.RetryMayHelp
		}
		w.skip(exitData, file, 0, err.Error(), down)
		return traces.File{}, false
	}
	return f, true
}

// clipLengths reads each placed clip's length from its cached camera motion, one
// clip at a time.
func (w *worker) clipLengths(results []align.Result) map[string]float64 {
	out := map[string]float64{}
	for _, res := range results {
		if res.Job != align.VideoJob || res.Clip == nil || res.Clip.Outcome != "placed" {
			continue
		}
		f, ok := w.read(res.File)
		if !ok {
			continue
		}
		if s, err := video.FromFile(f); err == nil {
			out[res.File] = s.DurationS()
		} else {
			w.skip(exitData, res.File, 0, "cached camera motion unreadable: "+err.Error(), true)
		}
	}
	return out
}

// blackbox finds the events of every log of one file that align placed or could
// not place. A log that repeats another is not read.
func (w *worker) blackbox(res align.Result) {
	w.r.Duplicates += len(res.Duplicates)
	if len(res.Placements) == 0 && len(res.Unplaced) == 0 {
		// Nothing of the file was placed or left unplaced. A file that failed has
		// no logs to read and is said so; one that is all repeats has none to read.
		if res.Status != align.StatusOK {
			w.skip(exitData, res.File, 0, res.Reason, res.RetryMayHelp)
		}
		return
	}
	// Align marks a file failed when any of its logs could not be placed, but the
	// logs it did place are good, and the ones it did not are still read for their
	// offsets, so a file with logs to read is read whatever its status.
	f, ok := w.read(res.File)
	if !ok {
		return
	}
	byIndex := map[int]traces.Log{}
	for _, l := range f.Logs {
		byIndex[l.Index] = l
	}
	for _, p := range res.Placements {
		w.arm(res, p.Log, byIndex, place{placed: true, startMs: p.StartMs, zone: w.zone, by: p.Method, confidence: p.Confidence, uncertaintyMs: p.UncertaintyMs}, p.Start)
	}
	for _, u := range res.Unplaced {
		w.arm(res, u.Log, byIndex, place{}, "")
	}
}

func (w *worker) arm(res align.Result, index int, logs map[int]traces.Log, pl place, start string) {
	l, ok := logs[index]
	if !ok {
		w.skip(exitData, res.File, index, "the cached traces of the file have no such log", false)
		return
	}
	arm, err := Detect(l, w.b.params)
	if err != nil {
		w.skip(exitData, res.File, index, err.Error(), false)
		return
	}
	src := Source{Type: "blackbox", File: res.File, SHA256: res.SHA256, Log: index}
	evs := w.b.armEvents(src, arm, pl)
	w.r.Events = append(w.r.Events, evs...)
	w.r.Arms = append(w.r.Arms, ArmReport{File: res.File, SHA256: res.SHA256, Log: index, Placed: pl.placed, Start: start, StartMs: pl.startMs, DurationS: ms(arm.DurationS),
		From: arm.Start, To: arm.End, Turtle: arm.Turtle, Mode: arm.Mode, Modes: arm.Modes, EndVolts: arm.EndVolts, Complete: arm.Complete, Events: len(evs)})
	w.log.Info("arm read", "file", res.File, "log", index, "events", len(evs))
}

// radio finds the blocked arm and the mode changes of one radio log.
func (w *worker) radio(res align.Result) {
	if res.Status != align.StatusOK {
		w.skip(exitData, res.File, 0, res.Reason, res.RetryMayHelp)
		return
	}
	f, ok := w.read(res.File)
	if !ok {
		return
	}
	if len(f.Logs) != 1 {
		w.skip(exitData, res.File, 0, fmt.Sprintf("the cached traces of a radio log hold %d logs, not one", len(f.Logs)), false)
		return
	}
	l := f.Logs[0]
	clock, okClock := l.Column("time_ms")
	if !okClock || len(clock.Data) == 0 {
		w.skip(exitData, res.File, 0, "the radio log has no clock", false)
		return
	}
	src := Source{Type: "radio", File: res.File, SHA256: res.SHA256}
	first := clock.Data[0]
	if radiolog.NeverArmed(l) {
		w.r.Events = append(w.r.Events, w.b.radioEvent(Blocked, src, first, first, w.zone, "arming blocked",
			"The radio log never armed: every flight mode in it was marked arming-disabled.", Values{}))
	}
	for _, c := range FMChanges(l) {
		detail := fmt.Sprintf("The flight mode changed from %s to %s while armed.", c.From, c.To)
		w.r.Events = append(w.r.Events, w.b.radioEvent(ModeChange, src, first, c.AtMs, w.zone, "mode "+c.From+" to "+c.To, detail, Values{From: c.From, To: c.To}))
	}
}

// radioEvent makes an event found in a radio log, which is on the radio clock to
// begin with.
func (b builder) radioEvent(class Class, src Source, firstMs, atMs int64, zone, title, detail string, v Values) Event {
	kind, sev, ok := b.checked.Kind(class)
	e := Event{Class: class, Kind: kind, Severity: sev, Proposable: ok, Title: title, Detail: detail, Source: src,
		OffsetS: ms(float64(atMs-firstMs) / 1000), Placed: true, At: clock(atMs, zone), AtMs: atMs, Values: v, Method: MethodRadio}
	e.Clip = b.clips.Locate(At{InstantMs: atMs, HasInstant: true})
	return e
}
