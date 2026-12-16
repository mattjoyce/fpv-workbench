package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func (s *server) makeVideo(w http.ResponseWriter, r *http.Request, f fact, key resolver.Key, tool Tool) error {
	// This is the only handler read of the share before the job owns its copy.
	_, err := config.Within("clip source", 3*time.Second, func() (string, error) { return resolver.Evidence(s.cfg.DataRoot, f.Path) })
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) {
			return err
		}
		return problem(404, "no video")
	}
	if s.queue == nil {
		return problem(503, "job worker unavailable")
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.JobTimeout)
	defer cancel()
	// The first request for a clip makes it. Others wait for that to end and
	// then read it, so none of them reaches the queue to find the output made
	// and hash it all while holding the heavy slot. The making is not tied to
	// the first client, who may leave while the queue still owns the job.
	err = s.makes.do(ctx, key, func() error {
		own, stop := context.WithTimeout(context.WithoutCancel(r.Context()), s.cfg.JobTimeout)
		defer stop()
		return s.make(own, f, key, tool)
	})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return problem(503, "job worker unavailable")
	}
	if err != nil {
		return err
	}
	hit, err := s.cachedVideo(w, r, key)
	if err != nil {
		return err
	}
	if !hit {
		return errors.New("remux output unavailable")
	}
	return nil
}

// make asks the queue for a clip until it is made. It reads the cache before
// each attempt, which costs no heavy slot and no hash, since another process
// or an earlier attempt may have made it.
func (s *server) make(ctx context.Context, f fact, key resolver.Key, tool Tool) error {
	job := jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error { return s.remux(ctx, f, tool, out) }}
	for {
		made, _, err := s.openVideo(key)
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
		m, err := s.queue.Do(ctx, job, false)
		<-released
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			made, _, openErr := s.openVideo(key)
			if made != nil {
				return made.Close()
			}
			if openErr != nil {
				return openErr
			}
			return problem(503, "job worker unavailable")
		}
		if errors.Is(err, jobs.ErrBusy) {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return problem(503, "heavy slot wait timed out")
			case <-timer.C:
				continue
			}
		}
		if errors.Is(err, jobs.ErrWedged) || errors.Is(err, jobs.ErrDown) {
			return problem(503, "job worker unavailable")
		}
		if err != nil {
			return err
		}
		if m.Result != "ok" {
			return errors.New(m.Reason)
		}
		return nil
	}
}

func (s *server) remux(ctx context.Context, f fact, tool Tool, out *os.File) (err error) {
	work, err := jobs.Scratch(s.cfg.CacheDir)
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	input := filepath.Join(work, "clip"+filepath.Ext(f.Path))
	output := filepath.Join(work, "out.mp4")
	// A hung share is bounded independently of the job. A late copy owns only its
	// descriptor, never the scratch name that the next job may have replaced.
	_, err = config.Within("copying clip", s.cfg.JobTimeout, func() (struct{}, error) { return struct{}{}, copyClip(s.cfg.DataRoot, f, input) })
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
	cmd := exec.Command(tool.Path, "-nostdin", "-v", "error", "-y", "-i", input, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy", "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", "-f", "mp4", output) //nolint:gosec,nolintlint // Configured ffmpeg, fixed options and cache scratch paths; input is the digest-verified copy.
	var stderr limitedError
	cmd.Stderr = &stderr
	if err := jobs.RunTool(ctx, cmd); err != nil {
		return fmt.Errorf("remux failed (%s): %w", stderr.String(), err)
	}
	in, err := os.Open(output) //nolint:gosec,nolintlint // Output is the fixed out.mp4 name in the cache scratch directory.
	if err != nil {
		return jobs.Transient(err)
	}
	_, err = io.Copy(out, in)
	return jobs.Transient(errors.Join(err, in.Close()))
}
func copyClip(root string, f fact, dst string) error {
	src, err := resolver.Evidence(root, f.Path)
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
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return digestError{}
	}
	return nil
}

type digestError struct{}

func (digestError) Error() string { return "clip digest does not match the fact" }

type limitedError struct{ b []byte }

func (b *limitedError) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.b) < 4096 {
		b.b = append(b.b, p[:min(len(p), 4096-len(b.b))]...)
	}
	return n, nil
}
func (b *limitedError) String() string { return string(b.b) }
