// Package clip makes derived values of one recording at a time into the cache,
// for the explorer and for commands that fill the cache ahead of it. A value is
// a Job: the cache key of a clip and the transform that makes its bytes. The
// Maker copies the clip off the share once, checks its digest, hands the copy to
// the transform and publishes the output through the supervised queue, one job
// at a time and under the heavy slot. Remux is the first job and Mix, of a sound
// recording, the second. The cleaner needs only its own Job.
package clip

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Clip is a recording as Anam states it. Path is relative to the data root and
// SHA256 is the digest of the file's bytes, which keys every job on it.
type Clip struct {
	ID, Path, SHA256 string
}

// Staged is the clip's private copy, made and checked by the Maker. Input is
// the copy and Work is the scratch directory that holds it, empty apart from
// the copy and removed when the job ends. A transform writes its files there.
type Staged struct {
	Clip  Clip
	Input string
	Work  string
}

// Transform turns the staged copy of a clip into the job's output. It runs
// under the heavy slot, honors ctx and runs tools through jobs.RunTool.
type Transform func(ctx context.Context, in Staged, out *os.File) error

// Job is one cached derivation of a clip.
type Job struct {
	// Key names the entry for a clip. It must be the same for the same bytes and
	// tool versions in every process that asks, so that the explorer finds what
	// a command made.
	Key func(Clip) (resolver.Key, error)
	Run Transform
}

// ErrUnavailable means the job worker cannot take the job: it is wedged or down,
// or the caller's deadline ended before the clip was made.
var ErrUnavailable = errors.New("job worker unavailable")

// ErrSlotWait means the heavy slot stayed busy until the caller's deadline.
var ErrSlotWait = errors.New("heavy slot wait timed out")

// BusyRetry is how long Make waits before it asks again for a heavy slot that
// another process holds. Fill pauses a little longer than this between clips,
// so a request that is retrying finds the slot free in the gap.
const BusyRetry = 2 * time.Second

// FillPause is how long Fill rests after it makes a clip, before the next. It is
// longer than BusyRetry, so that a serving explorer that retries a busy slot
// every BusyRetry gets the slot between two clips and its request is not starved.
const FillPause = BusyRetry + 500*time.Millisecond

// sourceWait bounds the look at a clip's file on the share before a job is queued.
const sourceWait = 3 * time.Second

// FailedError is a job that ran and was stored as failed. It carries the
// manifest, so a caller can tell a failure of the environment (Retryable, a
// retry may help) from one of the input, whose manifest stands until the key
// changes. Its text is the manifest's reason.
type FailedError struct{ Manifest jobs.Manifest }

func (e *FailedError) Error() string { return e.Manifest.Reason }

// Retryable says the failure was the environment's, so another run may succeed.
func (e *FailedError) Retryable() bool { return e.Manifest.Retryable }

// Queue is the part of the job queue a Maker uses.
type Queue interface {
	Do(context.Context, jobs.Job, bool) (jobs.Manifest, error)
}

// Maker makes jobs' outputs in the cache. Its fields are fixed after construction.
type Maker struct {
	Store    *jobs.Store
	Queue    Queue
	DataRoot string
	CacheDir string
	// Timeout bounds the copy of a clip off the share.
	Timeout time.Duration

	// The rest are zero in production, and a test sets them.

	// Source finds a clip's file under the data root. Nil is resolver.Evidence.
	Source func(root, rel string) (string, error)
	// SourceWait bounds Source. Zero is three seconds.
	SourceWait time.Duration
	// BusyRetry is the wait before asking again for a busy slot. Zero is the
	// package's BusyRetry.
	BusyRetry time.Duration
	// Pause is Fill's rest after a clip it made. Zero is FillPause.
	Pause time.Duration
}

func (m Maker) source(ctx context.Context, c Clip) error {
	find, wait := m.Source, m.SourceWait
	if find == nil {
		find = resolver.Evidence
	}
	if wait == 0 {
		wait = sourceWait
	}
	_, err := config.WithinContext(ctx, "clip source", wait, func() (string, error) { return find(m.DataRoot, c.Path) })
	return err
}

// Open opens a made output without hashing it. A nil file with a nil error is a
// miss. A failure that will not change is returned as an error.
func Open(store *jobs.Store, key resolver.Key) (*os.File, jobs.Manifest, error) {
	m, err := store.Lookup(key)
	if missing(err) {
		return nil, m, nil
	}
	if err != nil {
		return nil, m, err
	}
	if m.Result == "failed" {
		if m.Retryable {
			return nil, m, nil
		}
		return nil, m, &FailedError{Manifest: m}
	}
	if m.OutputSHA256 == "" {
		return nil, m, nil
	}
	f, err := store.OpenOutput(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, m, nil
	}
	if err != nil {
		return nil, m, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != m.OutputBytes {
		return nil, m, errors.Join(err, f.Close())
	}
	return f, m, nil
}

func missing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, jobs.ErrDamaged)
}

// Has says whether the output is made. It reads the manifest and takes no slot.
func (m Maker) Has(key resolver.Key) (bool, error) {
	f, _, err := Open(m.Store, key)
	if f == nil || err != nil {
		return false, err
	}
	return true, f.Close()
}

// Make asks the queue for the job's output of a clip until it is made, under the
// key the job names for it. It reads the cache before each attempt, which costs
// no heavy slot and no hash, since another process or an earlier attempt may
// have made it. A clip that misses is staged off the share into an unlinked
// local file before taking the heavy slot, so a slow share never holds the slot
// and a busy-slot retry never re-reads the share. A job that ran and failed is
// a *FailedError.
func (m Maker) Make(ctx context.Context, c Clip, j Job) error {
	key, err := j.Key(c)
	if err != nil {
		return err
	}
	if done, err := m.Has(key); done || err != nil {
		return err
	}
	staged, stageErr := m.stageClip(ctx, c)
	if staged != nil {
		defer func() { _ = staged.close() }()
	}
	if ctx.Err() != nil && stageErr != nil {
		return ErrUnavailable
	}
	job := jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error { return m.run(ctx, c, staged, stageErr, j.Run, out) }}
	return m.queueLoop(ctx, key, job)
}

func (m Maker) queueLoop(ctx context.Context, key resolver.Key, job jobs.Job) error {
	retry := m.BusyRetry
	if retry == 0 {
		retry = BusyRetry
	}
	for {
		if done, err := m.Has(key); done || err != nil {
			return err
		}
		// A caller's deadline can end Do while the queue still owns the job.
		// Keep the making registered until the queue releases that ownership,
		// so another request cannot queue it and hash its output under the slot.
		released := make(chan struct{})
		job.Release = func() { close(released) }
		manifest, err := m.Queue.Do(ctx, job, false)
		<-released
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			if done, openErr := m.Has(key); done || openErr != nil {
				return openErr
			}
			return ErrUnavailable
		}
		if errors.Is(err, jobs.ErrBusy) {
			timer := time.NewTimer(retry)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ErrSlotWait
			case <-timer.C:
				continue
			}
		}
		if errors.Is(err, jobs.ErrWedged) || errors.Is(err, jobs.ErrDown) {
			return errors.Join(ErrUnavailable, err)
		}
		if err != nil {
			return err
		}
		if manifest.Result != "ok" {
			return &FailedError{Manifest: manifest}
		}
		return nil
	}
}

type stagedFile struct {
	f    *os.File
	size int64
}

func (s *stagedFile) close() error { return s.f.Close() }

// stageClip copies c from the share into an unlinked file on the cache disk
// outside the heavy slot, verifying its SHA256 on the way.
func (m Maker) stageClip(ctx context.Context, c Clip) (*stagedFile, error) {
	tmpDir := filepath.Join(m.CacheDir, "tmp")
	st, err := config.WithinContext(ctx, "copying clip", m.Timeout, func() (*stagedFile, error) {
		return copyToUnnamed(m.DataRoot, tmpDir, c)
	})
	if err != nil {
		var mismatch digestError
		if errors.As(err, &mismatch) || ctx.Err() != nil {
			return nil, err
		}
		return nil, jobs.Transient(err)
	}
	return st, nil
}

// run is the queued job under the heavy slot: it materializes the verified
// local copy into a fresh scratch directory and hands it to the transform.
func (m Maker) run(ctx context.Context, c Clip, staged *stagedFile, stageErr error, transform Transform, out *os.File) (err error) {
	if stageErr != nil {
		return stageErr
	}
	work, err := jobs.Scratch(m.CacheDir)
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	input := filepath.Join(work, "clip"+filepath.Ext(c.Path))
	if err := materialize(staged, input); err != nil {
		return jobs.Transient(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return transform(ctx, Staged{Clip: c, Input: input, Work: work}, out)
}

func materialize(st *stagedFile, dst string) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec,nolintlint // Destination is in the cache scratch directory and must not already exist.
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.NewSectionReader(st.f, 0, st.size))
	return errors.Join(err, out.Close())
}

func copyToUnnamed(root, tmpDir string, c Clip) (*stagedFile, error) {
	src, err := resolver.Evidence(root, c.Path)
	if err != nil {
		return nil, err
	}
	in, err := os.Open(src) //nolint:gosec,nolintlint // Evidence resolves symlinks and checks that this regular file is under the data root.
	if err != nil {
		return nil, err
	}
	f, err := unnamedFile(tmpDir)
	if err != nil {
		return nil, errors.Join(err, in.Close())
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), in)
	err = errors.Join(err, in.Close())
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != c.SHA256 {
		return nil, errors.Join(digestError{}, f.Close())
	}
	return &stagedFile{f: f, size: n}, nil
}

// unnamedFile makes a file in dir and unlinks it immediately so jobs.Scratch
// wiping tmp in another process cannot delete our staged copy.
func unnamedFile(dir string) (*os.File, error) {
	for attempt := 0; ; attempt++ {
		if err := os.MkdirAll(dir, 0o700); err != nil { //nolint:gosec,nolintlint // Path is cache/tmp.
			return nil, err
		}
		f, err := os.CreateTemp(dir, "stage-")
		if err == nil {
			if rmErr := os.Remove(f.Name()); rmErr != nil {
				return nil, errors.Join(rmErr, f.Close())
			}
			return f, nil
		}
		if !errors.Is(err, os.ErrNotExist) || attempt >= 4 {
			return nil, err
		}
	}
}

type digestError struct{}

func (digestError) Error() string { return "clip digest does not match the fact" }
