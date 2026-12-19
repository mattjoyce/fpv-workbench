// Package clip makes derived values of one recording at a time into the cache,
// for the explorer and for commands that fill the cache ahead of it. A value is
// a Job: the cache key of a clip and the transform that makes its bytes. The
// Maker copies the clip off the share once, checks its digest, hands the copy to
// the transform and publishes the output through the supervised queue, one job
// at a time and under the heavy slot. Remux is the first job. The cleaner is the
// next, and needs only its own Job.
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
type Staged struct{ Input, Work string }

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
		return nil, m, errors.New(m.Reason)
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

// Make asks the queue for the output until it is made. It reads the cache
// before each attempt, which costs no heavy slot and no hash, since another
// process or an earlier attempt may have made it. A busy slot is waited for
// until ctx ends.
func (m Maker) Make(ctx context.Context, c Clip, key resolver.Key, run Transform) error {
	job := jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error { return m.run(ctx, c, run, out) }}
	for {
		made, _, err := Open(m.Store, key)
		if made != nil {
			return made.Close()
		}
		if err != nil {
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
			made, _, openErr := Open(m.Store, key)
			if made != nil {
				return made.Close()
			}
			if openErr != nil {
				return openErr
			}
			return ErrUnavailable
		}
		if errors.Is(err, jobs.ErrBusy) {
			timer := time.NewTimer(2 * time.Second)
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
			return errors.New(manifest.Reason)
		}
		return nil
	}
}

// run is the queued job: it copies the clip into a scratch directory, checks
// its digest and hands the copy to the transform.
func (m Maker) run(ctx context.Context, c Clip, transform Transform, out *os.File) (err error) {
	work, err := jobs.Scratch(m.CacheDir)
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	input := filepath.Join(work, "clip"+filepath.Ext(c.Path))
	// A hung share is bounded independently of the job. A late copy owns only its
	// descriptor, never the scratch name that the next job may have replaced.
	_, err = config.Within("copying clip", m.Timeout, func() (struct{}, error) { return struct{}{}, copyClip(m.DataRoot, c, input) })
	if err != nil {
		var mismatch digestError
		if errors.As(err, &mismatch) {
			return err
		}
		return jobs.Transient(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return transform(ctx, Staged{Input: input, Work: work}, out)
}

func copyClip(root string, c Clip, dst string) error {
	src, err := resolver.Evidence(root, c.Path)
	if err != nil {
		return err
	}
	in, err := os.Open(src) //nolint:gosec,nolintlint // Evidence resolves symlinks and checks that this regular file is under the data root.
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec,nolintlint // Destination is in the cache scratch directory and must not already exist.
	if err != nil {
		return errors.Join(err, in.Close())
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	err = errors.Join(err, in.Close(), out.Close())
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != c.SHA256 {
		return digestError{}
	}
	return nil
}

type digestError struct{}

func (digestError) Error() string { return "clip digest does not match the fact" }
