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

// make asks the queue for a clip until it is made, as clip.Maker.Make does, and
// turns what it cannot make into the explorer's 503s.
func (s *server) make(ctx context.Context, f fact, key resolver.Key, tool Tool) error {
	m := clip.Maker{Store: s.store, Queue: s.queue, DataRoot: s.cfg.DataRoot, CacheDir: s.cfg.CacheDir, Timeout: s.cfg.JobTimeout}
	err := m.Make(ctx, clip.Clip{ID: f.ID, Path: f.Path, SHA256: f.SHA256}, key, clip.Remux(tool.Path, tool.Version).Run)
	switch {
	case errors.Is(err, clip.ErrUnavailable):
		return problem(503, "job worker unavailable")
	case errors.Is(err, clip.ErrSlotWait):
		return problem(503, "heavy slot wait timed out")
	}
	return err
}
