package extract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/sha256sidecar"
	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

// AudioSummary describes a recording's spectrum in the extract report. The
// header start is the recorder's own clock and is not trusted: align reports it
// beside the placement and never uses it.
type AudioSummary struct {
	DurationS  float64 `json:"duration_s"`
	SampleRate int     `json:"sample_rate"`
	Channels   int     `json:"channels"`
	Bits       int     `json:"bits_per_sample"`
	Frames     int     `json:"spectrum_frames"`
	Bins       int     `json:"spectrum_bins"`
	// HeaderStart is the recorder's date and the time reference of its first
	// sample, as "2006-01-02T15:04:05.000", on the recorder's clock.
	HeaderStart string `json:"header_start,omitempty"`
	MicPosition string `json:"mic_position,omitempty"`
	RecMode     string `json:"rec_mode,omitempty"`
}

// hashSource returns the sha256 of a file the opener reads, hashing the bytes as
// they stream past and keeping none of them.
func hashSource(dataRoot, rel string, open evidenceOpener) (string, error) {
	in, err := open(dataRoot, rel)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, in)
	if err = errors.Join(err, in.Close()); err != nil {
		return "", fmt.Errorf("reading %s: %w", rel, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// oneAudio extracts the spectrum of one recording. Unlike a log or a clip, a
// recording is not staged: a gigabyte of sound would cost a gigabyte of the
// cache's disk to be read once, so the job reads the share once, in order,
// hashing and transforming the same bytes. With a declared digest the key is
// known without a read, and a cached result costs none. Without one the file is
// read whole to learn its key, and again, in the job, only when the cache has
// no result.
func (e *extractor) oneAudio(ctx context.Context, t target) Result {
	res := Result{File: t.ev.Path, Declared: t.ev.SHA256 != "", Job: AudioJob}
	if e.blocked != nil {
		return skipped(res, e.blocked.reason, e.blocked.retry)
	}
	digest := t.ev.SHA256
	if digest == "" && e.cfg.SHA256Dir != "" && e.openSource == nil {
		if sd, ok, _ := sha256sidecar.Lookup(e.cfg.SHA256Dir, e.cfg.DataRoot, t.ev.Path); ok {
			digest = sd
		}
	}
	if digest == "" {
		var err error
		open := e.openSource
		if open == nil {
			open = openEvidence
		}
		digest, err = bounded(ctx, e.cfg.JobTimeout, t.ev.Path, func() (string, error) { return hashSource(e.cfg.DataRoot, t.ev.Path, open) }, nil)
		if err != nil {
			if errors.Is(err, config.ErrNotAnswering) || errors.Is(err, context.Canceled) {
				return e.refused(res, err)
			}
			res.Status, res.Reason, res.RetryMayHelp = StatusFailed, err.Error(), true
			return res
		}
		if e.cfg.SHA256Dir != "" && e.openSource == nil {
			_, _ = sha256sidecar.Write(e.cfg.SHA256Dir, e.cfg.DataRoot, t.ev.Path, digest)
		}
	}
	res.SHA256 = digest
	job, ran := e.audioJob(t, digest)
	start := time.Now()
	m, err := e.queue.Do(ctx, job, e.opt.Retry)
	switch {
	case jobs.IsRefused(err):
		// Nothing is stored for a file that is not the one named, so every run
		// reads it again and says so again, until the file or its manifest is put right.
		res.Status, res.Reason = StatusFailed, err.Error()
		e.log.Warn("refused", "file", t.ev.Path, "reason", res.Reason)
		return res
	case err != nil:
		return e.refused(res, err)
	}
	res.Cached = !ran.Load()
	res.Entry = entryPath(job.Key)
	if m.Result != StatusOK {
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, m.Reason, m.Retryable
		e.log.Warn("failed", "file", t.ev.Path, "cached", res.Cached, "reason", m.Reason)
		return res
	}
	res.Status = StatusOK
	if err := e.summarizeAudio(&res, job.Key); err != nil {
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, "cached output unreadable: "+err.Error(), true
		return res
	}
	e.log.Info("ok", "file", t.ev.Path, "cached", res.Cached, "took", time.Since(start).Round(time.Millisecond))
	return res
}

// audioJob builds the supervised job for one recording, keyed by the digest the
// file is supposed to have.
func (e *extractor) audioJob(t target, digest string) (jobs.Job, *atomic.Bool) {
	ran := &atomic.Bool{}
	return jobs.Job{Key: AudioKey(digest), Run: func(ctx context.Context, out *os.File) error {
		ran.Store(true)
		return e.spectrum(ctx, t.ev, digest, out)
	}}, ran
}

// spectrum reads the recording once and writes its spectrum to out. The bytes
// are hashed as they go, and the result stands only if their digest is the one
// that names the entry. A file that is not the one named is refused whatever
// else is found in it, so no failure that is the file's is remembered against
// the digest of another file. A read that the share broke is the share's.
func (e *extractor) spectrum(ctx context.Context, ev session.Evidence, digest string, out *os.File) error {
	open := e.openSource
	if open == nil {
		open = openEvidence
	}
	in, err := open(e.cfg.DataRoot, ev.Path)
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { _ = in.Close() }()
	h := sha256.New()
	var read int64
	cr := &countRead{r: in, n: &read}
	src := io.TeeReader(cr, h)
	// The length clamps a data size that runs past the end of the file. A size
	// the inventory did not record is not known, and nothing is clamped to it.
	size := ev.Size
	if size <= 0 {
		size = -1
	}
	_, _, cerr := spectrum.Compute(ctx, src, size, out)
	if err := ctx.Err(); err != nil {
		return err
	}
	// The rest of the file is read for its digest, whether or not the spectrum
	// came out, so a file's own failure is told from another file's.
	if _, err := io.Copy(io.Discard, src); err != nil {
		return jobs.Transient(fmt.Errorf("reading %s after %d bytes: %w", ev.Path, read, err))
	}
	if cr.err != nil {
		// A read the share failed is the share's, whatever the rest of the file
		// gave: the failure is not the file's and a retry may well do.
		return jobs.Transient(fmt.Errorf("reading %s after %d bytes: %w", ev.Path, read, cr.err))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != digest {
		return jobs.Refuse(digestMismatch(ev.Path, got, digest))
	}
	if cerr != nil {
		return fmt.Errorf("%s: %w", ev.Path, cerr)
	}
	return nil
}

type countRead struct {
	r   io.Reader
	n   *int64
	err error // the first read error that was not the end of the file
}

func (c *countRead) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) && c.err == nil {
		c.err = err
	}
	return n, err
}

// summarizeAudio reads the header of the spectrum a job left.
func (e *extractor) summarizeAudio(res *Result, key resolver.Key) error {
	f, err := e.store.OpenOutput(key)
	if err != nil {
		return err
	}
	h, err := spectrum.ReadHeader(f)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	res.Audio = audioSummary(h)
	res.Warnings = append(res.Warnings, h.Notes...)
	return nil
}

func audioSummary(h spectrum.Header) *AudioSummary {
	info := h.Recording
	s := &AudioSummary{DurationS: round3(info.DurationS()), SampleRate: info.SampleRate, Channels: info.Channels, Bits: info.BitsPerSample,
		Frames: h.Frames, Bins: h.Bins, MicPosition: info.MicPosition, RecMode: info.RecMode}
	if t, ok := info.StartTime(); ok {
		s.HeaderStart = t.Format("2006-01-02T15:04:05.000")
	}
	return s
}

func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }
