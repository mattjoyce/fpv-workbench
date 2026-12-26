package serve

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func (s *server) makeFile(w http.ResponseWriter, r *http.Request, kind served, f fact, key resolver.Key, tool Tool) error {
	// This is the only handler read of the share before the job owns its copy.
	_, err := config.Within("clip source", 3*time.Second, func() (string, error) { return resolver.Evidence(s.cfg.DataRoot, f.Path) })
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) {
			return err
		}
		return problem(404, kind.missing)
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
		return s.makeJob(own, f, key, kind.job(tool.Path, tool.Version))
	})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return problem(503, "job worker unavailable")
	}
	if err != nil {
		return err
	}
	hit, err := s.cached(w, r, kind, key)
	if err != nil {
		return err
	}
	if !hit {
		return errors.New("made output unavailable")
	}
	return nil
}

// make makes a clip's remuxed copy under the key given.
func (s *server) make(ctx context.Context, f fact, key resolver.Key, tool Tool) error {
	return s.makeJob(ctx, f, key, clip.Remux(tool.Path, tool.Version))
}

// makeJob asks the queue for a job's output until it is made, as
// clip.Maker.Make does. It makes it under the key the job names, which must be
// the key given, and turns what it cannot make into the explorer's 503s.
func (s *server) makeJob(ctx context.Context, f fact, key resolver.Key, job clip.Job) error {
	m := clip.Maker{Store: s.store, Queue: s.queue, DataRoot: s.cfg.DataRoot, CacheDir: s.cfg.CacheDir, Timeout: s.cfg.JobTimeout}
	c := clip.Clip{ID: f.ID, Path: f.Path, SHA256: f.SHA256}
	// Make names the entry by the job's key. The handler's single-flight and its
	// read of the cache name it by the handler's key. They must be the same entry.
	if err := sameEntry(key, job, c); err != nil {
		return err
	}
	err := m.Make(ctx, c, job)
	switch {
	case errors.Is(err, clip.ErrUnavailable):
		return problem(503, "job worker unavailable")
	case errors.Is(err, clip.ErrSlotWait):
		return problem(503, "heavy slot wait timed out")
	}
	return err
}

func sameEntry(key resolver.Key, job clip.Job, c clip.Clip) error {
	made, err := job.Key(c)
	if err != nil {
		return err
	}
	want, err := key.Path()
	if err != nil {
		return err
	}
	if got, _ := made.Path(); got != want {
		return errors.New("the job and the handler name different cache entries")
	}
	return nil
}
