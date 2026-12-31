package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/sha256sidecar"
	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// ErrNotExtracted means the cache holds no result for the file, so extract has
// not run on it, or ran with another decoder or job version.
var ErrNotExtracted = errors.New("no cached traces; run extract first")

// ErrNoDecoder means the decoder named in the config did not answer, so the
// cache key of a blackbox log cannot be built.
var ErrNoDecoder = errors.New("blackbox_decode is not available")

// ErrCache means a cache read or verification failed. Readers report the
// dependency failure so callers can retry or rebuild the derived entry.
var ErrCache = errors.New("the cache could not be read")

// ErrUnverified distinguishes an unusable derived entry from missing input or
// disk I/O. It accompanies ErrCache so proposals retry rather than invent a
// lower bound, while align can keep requesting an extract rebuild.
var ErrUnverified = errors.New("cached traces failed verification")

// ErrNoFFmpeg means ffmpeg, named in the config, did not answer, so the cache key
// of a clip cannot be built.
var ErrNoFFmpeg = errors.New("ffmpeg is not available")

// FailedError means extract ran on the file and failed. The commands that read
// traces report the reason and, as extract does, whether a retry could help.
type FailedError struct {
	File         string
	Reason       string
	RetryMayHelp bool
}

func (f *FailedError) Error() string {
	return fmt.Sprintf("extract failed on %s: %s", f.File, f.Reason)
}

// Traces reads what extract left in the cache. It is the one place outside
// extract that knows how a cache entry is named, so a reader asks for an
// evidence file and never builds a key. It does not run a job and never takes
// the heavy slot.
type Traces struct {
	cfg   config.Config
	store traceStore
	// empty is a cache that was never made: nothing is extracted, and no store
	// is open.
	empty bool
	// version answers for the decoder's version, and nil starts the decoder to
	// ask. A reader that has the version already hands it in, so that reading
	// starts no tool.
	version func(ctx context.Context) (string, error)

	mu             sync.Mutex
	label          string
	labelErr       error
	labelDone      bool
	decoderVersion string
	ffmpegVersion  string
	digests        map[string]string
}

// traceStore is what Traces reads a cache through: *jobs.Store and *jobs.Reader.
type traceStore interface {
	Lookup(k resolver.Key) (jobs.Manifest, error)
	ReadVerified(k resolver.Key) ([]byte, error)
	Close() error
}

// OpenTraces opens the cache named in the config. Close it when done.
func OpenTraces(cfg config.Config) (*Traces, error) {
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return nil, err
	}
	return &Traces{cfg: cfg, store: store}, nil
}

// OpenTracesReader opens the cache named in the config to read, as
// jobs.OpenReader does: it makes no directory, writes no marker and takes no
// slot, so a command that only looks never claims a cache. A cache that is not
// there holds nothing, so every Read is ErrNotExtracted. version, when set, gives the decoder's version in
// place of starting the decoder to ask, so the caller can share one answer
// among its reads. Close it when done.
func OpenTracesReader(cfg config.Config, version func(ctx context.Context) (string, error)) (*Traces, error) {
	store, err := jobs.OpenReader(cfg.CacheDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &Traces{cfg: cfg, empty: true, version: version}, nil
	case err != nil:
		return nil, err
	}
	return &Traces{cfg: cfg, store: store, version: version}, nil
}

// Close releases the cache.
func (t *Traces) Close() error {
	if t.store == nil {
		return nil
	}
	return t.store.Close()
}

// Read returns the cached traces of an evidence file that extract takes, as
// Kind says. The key is built from the digest the manifest declares for the file,
// and from the file itself when none is declared. An entry exists only if extract
// found those bytes to have that digest. A file with no entry is
// ErrNotExtracted, and one whose job failed is a *FailedError. A blackbox log
// needs the decoder named in the config, since its version is part of the key.
func (t *Traces) Read(ctx context.Context, ev session.Evidence) (traces.File, error) {
	kind, ok := Kind(ev)
	if !ok || kind == KindAudio {
		return traces.File{}, fmt.Errorf("%s is not a log extract reads as traces", ev.Path)
	}
	return t.readKind(ctx, ev, kind)
}

// ReadPicture reads only cached picture-stats, without running a job.
func (t *Traces) ReadPicture(ctx context.Context, ev session.Evidence) (traces.File, error) {
	return t.readKind(ctx, ev, traces.KindPicture)
}

func (t *Traces) readKind(ctx context.Context, ev session.Evidence, kind string) (traces.File, error) {
	if t.empty {
		return traces.File{}, ErrNotExtracted
	}
	digest, err := t.Digest(ctx, ev)
	if err != nil {
		return traces.File{}, err
	}
	version := ""
	switch kind {
	case traces.KindBlackbox:
		var err error
		if version, err = t.tool(ctx); err != nil {
			return traces.File{}, err
		}
	case traces.KindVideo, traces.KindPicture:
		var err error
		if version, err = t.ffmpeg(ctx); err != nil {
			return traces.File{}, err
		}
	}
	data, err := t.entry(ev, cacheKey(kind, digest, version))
	if err != nil {
		return traces.File{}, err
	}
	file, err := traces.Read(bytes.NewReader(data))
	if err != nil {
		return traces.File{}, fmt.Errorf("cached traces of %s: %w", ev.Path, err)
	}
	if file.Kind != kind {
		return traces.File{}, errors.New("cached trace kind differs from cache key")
	}
	return file, nil
}

// entry reads the verified output of a cache entry. A missing entry is
// ErrNotExtracted, a failed one a *FailedError, and one that cannot be believed
// or read an ErrCache.
func (t *Traces) entry(ev session.Evidence, key resolver.Key) ([]byte, error) {
	m, err := t.store.Lookup(key)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrNotExtracted
	case errors.Is(err, jobs.ErrDamaged):
		return nil, fmt.Errorf("%w: %w: %w", ErrCache, ErrUnverified, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	case m.Result != StatusOK:
		return nil, &FailedError{File: ev.Path, Reason: m.Reason, RetryMayHelp: m.Retryable}
	}
	// The bytes parsed are the bytes the manifest describes, as extract checks
	// before it reuses an entry, so a replaced output is not placed and an older
	// entry with no digest is extracted again.
	data, err := t.store.ReadVerified(key)
	switch {
	case errors.Is(err, jobs.ErrNoOutputDigest):
		return nil, fmt.Errorf("%w: %w: the cache entry is older and records no output digest: %w", ErrCache, ErrUnverified, err)
	case errors.Is(err, jobs.ErrDamaged):
		return nil, fmt.Errorf("%w: %w: the cache entry is damaged or its output is not the recorded one: %w", ErrCache, ErrUnverified, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	return data, nil
}

// ReadSpectrum reads the cached spectrum of a recording, as Read reads the
// traces of a log: no job is run and the heavy slot is never taken. A recording
// whose digest the manifests declare costs no read of the share. One that has
// none is read whole once, to learn its key, as Digest does.
func (t *Traces) ReadSpectrum(ctx context.Context, ev session.Evidence) (spectrum.File, error) {
	if kind, ok := Kind(ev); !ok || kind != KindAudio {
		return spectrum.File{}, fmt.Errorf("%s is not a recording extract reads", ev.Path)
	}
	if t.empty {
		return spectrum.File{}, ErrNotExtracted
	}
	digest, err := t.Digest(ctx, ev)
	if err != nil {
		return spectrum.File{}, err
	}
	data, err := t.entry(ev, AudioKey(digest))
	if err != nil {
		return spectrum.File{}, err
	}
	f, err := spectrum.Read(bytes.NewReader(data))
	if err != nil {
		return spectrum.File{}, fmt.Errorf("cached spectrum of %s: %w", ev.Path, err)
	}
	return f, nil
}

// Digest is the sha256 the cache key of a file uses: the one its manifest
// declares, and for a file the manifests do not list, the one of its bytes. Those
// are read once, hashed as they stream past and not kept, and the read is
// abandoned after the job timeout, as extract's is, since a hung mount blocks a
// read that no context reaches. A data root that does not answer is
// config.ErrNotAnswering.
func (t *Traces) Digest(ctx context.Context, ev session.Evidence) (string, error) {
	if ev.SHA256 != "" {
		return ev.SHA256, nil
	}
	t.mu.Lock()
	d, ok := t.digests[ev.Path]
	t.mu.Unlock()
	if ok {
		return d, nil
	}
	if t.cfg.SHA256Dir != "" {
		if sd, ok, _ := sha256sidecar.Lookup(t.cfg.SHA256Dir, t.cfg.DataRoot, ev.Path); ok {
			t.mu.Lock()
			if t.digests == nil {
				t.digests = map[string]string{}
			}
			t.digests[ev.Path] = sd
			t.mu.Unlock()
			return sd, nil
		}
	}
	d, err := bounded(ctx, t.cfg.JobTimeout, ev.Path, func() (string, error) { return hashFile(t.cfg.DataRoot, ev.Path) }, nil)
	if err != nil {
		return "", err
	}
	if t.cfg.SHA256Dir != "" {
		_, _ = sha256sidecar.Write(t.cfg.SHA256Dir, t.cfg.DataRoot, ev.Path, d)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.digests == nil {
		t.digests = map[string]string{}
	}
	t.digests[ev.Path] = d
	return d, nil
}

// ffmpeg resolves the version of ffmpeg, once it has answered.
func (t *Traces) ffmpeg(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ffmpegVersion == "" {
		_, v, err := video.Version(ctx, t.cfg.FFmpeg)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrNoFFmpeg, err)
		}
		t.ffmpegVersion = v
	}
	return t.ffmpegVersion, nil
}

// DecoderLabel is what a blackbox fact names its decoder by: the label the
// machine config gives, or "blackbox-tools <short revision>" read from the git
// checkout that holds the binary. It is stable across builds and machines, and is
// not the build stamp the cache key carries. A decoder that is not from a checkout
// is blackbox.ErrNotCheckout, which is the answer and is kept. A git that could not
// be asked, blackbox.ErrGitUnavailable, is not kept: a later call asks again. The
// lock is not held while git runs.
func (t *Traces) DecoderLabel(ctx context.Context) (string, error) {
	if t.cfg.BlackboxDecodeLabel != "" {
		return t.cfg.BlackboxDecodeLabel, nil
	}
	t.mu.Lock()
	done, label, err := t.labelDone, t.label, t.labelErr
	t.mu.Unlock()
	if done {
		return label, err
	}
	label, err = blackbox.Label(ctx, t.cfg.BlackboxDecode)
	if err != nil && !errors.Is(err, blackbox.ErrNotCheckout) {
		return "", err
	}
	t.mu.Lock()
	t.label, t.labelErr, t.labelDone = label, err, true
	t.mu.Unlock()
	return label, err
}

// tool resolves the decoder version, once it has answered.
func (t *Traces) tool(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.decoderVersion == "" {
		var v string
		var err error
		if t.version != nil {
			v, err = t.version(ctx)
		} else {
			_, v, err = blackbox.Version(ctx, t.cfg.BlackboxDecode)
		}
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrNoDecoder, err)
		}
		t.decoderVersion = v
	}
	return t.decoderVersion, nil
}
