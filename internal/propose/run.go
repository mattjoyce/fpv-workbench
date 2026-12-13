package propose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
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
// happened, and an error that says which kind of stop it was (ErrNotAnswering,
// ErrNeedsExtract, ErrInvalid), or nil. Nothing is written unless the proposal
// is whole: Anam not answering is an error before any file is made.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) (*Proposal, error) {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	name = extract.SessionName(name)
	fail := func(err error) (*Proposal, error) {
		in := Input{Session: name, Version: opt.Version}
		r := newReport(in)
		r.Error = err.Error()
		return &Proposal{Report: *r}, err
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
		return fail(err)
	}
	defer client.Close()
	rec, err := openRecord(ctx, client)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrNotAnswering, err))
	}
	p, err := proposeSession(ctx, cfg, name, rec, opt)
	if err != nil {
		return p, err
	}
	if opt.DryRun {
		for i := range p.Report.Files {
			p.Report.Files[i].Outcome = "dry-run"
		}
		return p, nil
	}
	if err := p.Commit(w); err != nil {
		err = fmt.Errorf("%w: %w", ErrIO, err)
		p.Report.OK, p.Report.Error = false, err.Error()
		return p, err
	}
	return p, nil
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
		r := newReport(Input{Session: name, Version: opt.Version})
		r.Error = err.Error()
		return &Proposal{Report: *r}, err
	}
	folder, _, err := extract.ReadFolder(cfg.DataRoot, name, opt.Deadline)
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) || errors.Is(err, session.ErrUnreadable) {
			err = fmt.Errorf("%w: %w", ErrNotAnswering, err)
		}
		return fail(err)
	}
	tr, err := extract.OpenTraces(cfg)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrNotAnswering, err))
	}
	defer func() { _ = tr.Close() }()
	opt.Log.Info("aligning", "session", name)
	report := align.RunReader(ctx, cfg, name, tr, align.Options{Version: opt.Version, Log: opt.Log, Deadline: opt.Deadline})
	return Propose(ctx, Input{Session: name, Version: opt.Version, Folder: folder, Align: report, Traces: tr, Record: rec,
		Probe: FileProber{DataRoot: cfg.DataRoot, FFprobe: cfg.FFprobe, Timeout: cfg.JobTimeout}})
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
// ffprobe reads the container's index, not the picture. A hung mount blocks a
// stat that no context reaches, so the stat is abandoned after the timeout.
type FileProber struct {
	DataRoot, FFprobe string
	Timeout           time.Duration
}

// Probe implements Prober.
func (f FileProber) Probe(ctx context.Context, ev session.Evidence) (Probed, error) {
	full := filepath.Join(f.DataRoot, filepath.FromSlash(ev.Path))
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	info, err := config.Within("stat "+ev.Path, timeout, func() (os.FileInfo, error) { return os.Stat(full) })
	if err != nil {
		return Probed{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := video.ProbeContainer(pctx, f.FFprobe, full)
	if err != nil {
		return Probed{}, err
	}
	return Probed{Container: c, ModTime: info.ModTime()}, nil
}
