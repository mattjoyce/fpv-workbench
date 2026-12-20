package propose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"github.com/mattjoyce/fpv-workbench/internal/writer"
)

// Subject is the record propose reads. The submitter refuses any other, and so
// does this, since a diff against another person's record says nothing.
const Subject = "matt-fpv"

// Options are the caller's choices.
type Options struct {
	// Version is the workbench version named in the file's header and the report.
	Version string
	// Out is the root folder the file is written under, as <Out>/<date>/<name>.
	// Empty is the fpv folder's own anam/out, the real target of the rung. Every
	// test and every run while Matt's questions are open names a scratch folder.
	Out string
	// DryRun reports what would be written and writes nothing.
	DryRun bool
	// Log receives progress lines. Nil discards them.
	Log *slog.Logger
	// Deadline bounds the data root probe and the folder read. Zero is 30 seconds.
	Deadline time.Duration
}

// Run does the whole command: it reads the folder, the cache and Anam, aligns,
// proposes and writes. It always returns a proposal whose report says what
// happened, and an error that says which kind of stop it was (ErrUsage,
// ErrNotAnswering, ErrNeedsExtract, ErrInvalid, ErrIncomplete, ErrIO), or nil. An
// error writes nothing, except ErrPartial: a blackbox log or a clip that failed
// with no retry to help leaves the rest of the session written, and the error is
// still returned. Anam not answering is an error before any file is made.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) (*Proposal, error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	name = extract.SessionName(name)
	fail := func(err error) (*Proposal, error) {
		return &Proposal{Report: StoppedReport(opt.Version, name, err)}, err
	}
	// The name is judged before any read: a bad one is the caller's.
	if err := checkName(name); err != nil {
		return fail(err)
	}
	if err := sessionFolderExists(cfg.DataRoot, name, opt.Deadline); err != nil {
		return fail(err)
	}
	out := opt.Out
	if out == "" {
		out = filepath.Join(cfg.DataRoot, "anam", "out")
	}
	var w *writer.Writer
	if !opt.DryRun {
		var err error
		if w, err = writer.New(out, opt.Deadline); err != nil {
			return fail(targetError(err))
		}
	}
	client, err := anam.New(cfg.AnamURL, cfg.TokenFile, 0)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrUsage, err))
	}
	defer client.Close()
	rec, err := openRecord(ctx, client)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrNotAnswering, err))
	}
	p, err := proposeSession(ctx, cfg, name, rec, opt)
	// A proposal that is partial, because a file failed that no retry would help,
	// carries its file: the rest is written and the error is still returned, so the
	// caller notices. Any other error leaves nothing to write.
	if err != nil && !errors.Is(err, ErrPartial) {
		markStale(out, name, p, false, opt.Deadline)
		return p, err
	}
	if opt.DryRun {
		for i := range p.Report.Files {
			p.Report.Files[i].Outcome = "dry-run"
		}
		markStale(out, name, p, p.Records != nil, opt.Deadline)
		return p, err
	}
	if cerr := p.Commit(w); cerr != nil {
		cerr = targetError(cerr)
		p.Report.OK, p.Report.Error = false, cerr.Error()
		markStale(out, name, p, false, opt.Deadline)
		return p, cerr
	}
	markStale(out, name, p, p.Records != nil, opt.Deadline)
	return p, err
}

// sessionFolderExists says whether the session's folder is in the data root,
// under the deadline: one that is not there is the caller's mistake, and one that
// cannot be asked is the machine's.
func sessionFolderExists(dataRoot, name string, deadline time.Duration) error {
	full := filepath.Join(dataRoot, "flights", name)
	_, err := config.Within("stat "+name, deadline, func() (os.FileInfo, error) { return os.Stat(full) })
	switch {
	case err == nil:
		return nil
	case errors.Is(err, config.ErrNotAnswering):
		return fmt.Errorf("%w: %w", ErrNotAnswering, err)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: there is no session folder %s in the data root", ErrUsage, name)
	}
	return fmt.Errorf("%w: %w", ErrNotAnswering, err)
}

// checkName judges a session's name before anything is read. A session name is
// YYYY-MM-DD, a dash and a name, such as 2026-12-12-peace-park, with no slash.
func checkName(name string) error {
	if len(name) < 11 || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("%w: %q is not a session name, which is a date and a name as in 2026-12-12-peace-park", ErrUsage, name)
	}
	if _, err := time.Parse("2006-01-02", name[:10]); err != nil || name[10] != '-' {
		return fmt.Errorf("%w: %q is not a session name, which is a date and a name as in 2026-12-12-peace-park", ErrUsage, name)
	}
	return nil
}

// targetError says which kind of stop a target folder that could not be used is:
// one the caller named wrongly, one that did not answer, or one the machine
// could not read.
func targetError(err error) error {
	switch {
	case errors.Is(err, writer.ErrRefused):
		return fmt.Errorf("%w: %w", ErrUsage, err)
	case errors.Is(err, config.ErrNotAnswering):
		return fmt.Errorf("%w: %w", ErrNotAnswering, err)
	}
	return fmt.Errorf("%w: %w", ErrIO, err)
}

// proposeSession reads the folder and the cache, aligns, and proposes.
func proposeSession(ctx context.Context, cfg config.Config, name string, rec Record, opt Options) (*Proposal, error) {
	fail := func(err error) (*Proposal, error) {
		return &Proposal{Report: StoppedReport(opt.Version, name, err)}, err
	}
	folder, code, err := extract.ReadFolder(cfg.DataRoot, name, opt.Deadline)
	if err != nil {
		switch {
		case errors.Is(err, config.ErrNotAnswering), errors.Is(err, session.ErrUnreadable), code == 3:
			err = fmt.Errorf("%w: %w", ErrNotAnswering, err)
		default: // a session that is not there, or is not valid evidence
			err = fmt.Errorf("%w: %w", ErrUsage, err)
		}
		return fail(err)
	}
	tr, err := extract.OpenTraces(cfg)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrNotAnswering, err))
	}
	defer func() { _ = tr.Close() }()
	opt.Log.Info("aligning", "session", name)
	// A recording is fitted only when the live definition could take it. Until then
	// it is held from what the folder lists, with no hash of a gigabyte and no fit.
	report := align.RunReader(ctx, cfg, name, tr, align.Options{Version: opt.Version, Log: opt.Log, Deadline: opt.Deadline, WithoutAudio: !admitsSound(ctx, rec)})
	in := Input{Session: name, Version: opt.Version, Folder: folder, Align: report, Traces: tr, Record: rec,
		Probe: FileProber{DataRoot: cfg.DataRoot, FFprobe: cfg.FFprobe, Timeout: cfg.JobTimeout}}
	p, err := Propose(ctx, in)
	return WithRecords(ctx, in, p, err)
}

// admitsSound says whether the live media.recording lists a kind for a sound file.
// An Anam that does not answer admits none here, and Propose says it did not answer.
func admitsSound(ctx context.Context, rec Record) bool {
	d, err := rec.Definition(ctx, TypeRecording)
	if err != nil {
		return false
	}
	def, err := compile(d)
	return err == nil && soundKindOf(def) != ""
}

// liveRecord is Anam as propose reads it: the client's definitions and the
// reader's facets.
type liveRecord struct {
	*anam.Client
	*anam.Reader
}

// openRecord checks that Anam answers and holds the fpv record. A daemon that
// holds another subject is refused.
func openRecord(ctx context.Context, c *anam.Client) (Record, error) {
	st, err := c.Status(ctx)
	if err != nil {
		return nil, err
	}
	if subject := st.Subject; subject == "" && st.Person != Subject || subject != "" && subject != Subject {
		return nil, errors.New("the daemon does not hold the fpv record")
	}
	return liveRecord{c, anam.NewReader(c)}, nil
}

// FileProber probes a recording where it lies in the data root, one at a time.
// ffprobe reads the container's index, not the picture, and runs as a supervised
// tool that stops at the timeout.
type FileProber struct {
	DataRoot, FFprobe string
	Timeout           time.Duration
}

// Probe implements Prober.
func (f FileProber) Probe(ctx context.Context, ev session.Evidence) (Probed, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := video.ProbeContainer(pctx, f.FFprobe, filepath.Join(f.DataRoot, filepath.FromSlash(ev.Path)))
	if err != nil {
		return Probed{}, err
	}
	return Probed{Container: c}, nil
}
