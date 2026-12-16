package serve

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// View is swapped whole. Its snapshot and tool values are immutable.
type View struct {
	Snap      *Snapshot
	CheckedAt time.Time
	Anam      AnamState
	Tools     Tools
}

// AnamState describes the last refresh with fixed public phrases.
type AnamState struct {
	Answering bool      `json:"answering"`
	Since     time.Time `json:"since"`
	Problem   string    `json:"problem,omitempty"`
}

// Tool identifies a binary for content cache keys.
type Tool struct {
	Path    string `json:"-"`
	Version string `json:"version,omitempty"`
	Problem string `json:"problem,omitempty"`
	stamp   toolStamp
}
type toolStamp struct {
	path     string
	size     int64
	modified time.Time
	found    bool
}

// Tools is the pair of cache key tool versions.
type Tools struct {
	Decoder Tool `json:"decoder"`
	FFmpeg  Tool `json:"ffmpeg"`
}
type holder struct{ value atomic.Pointer[View] }

func newHolder() *holder {
	h := &holder{}
	h.value.Store(&View{Anam: AnamState{Since: time.Now(), Problem: "Anam not answering"}})
	return h
}

type facetReader interface {
	Facets(context.Context, ...string) (anam.Facets, error)
}
type statusReader interface {
	Status(context.Context) (anam.Status, error)
}
type refresher struct {
	views  *holder
	reader facetReader
	client statusReader
	cfg    config.Config
	log    *slog.Logger
}

func (r *refresher) run(ctx context.Context) {
	r.refresh(ctx)
	ticker := time.NewTicker(r.cfg.AnamRefresh)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.refresh(ctx)
		}
	}
}
func (r *refresher) refresh(ctx context.Context) {
	old := r.views.value.Load()
	next := *old
	next.Tools.Decoder = r.tool(ctx, r.cfg.BlackboxDecode, old.Tools.Decoder, blackbox.Version, "decoder unavailable")
	next.Tools.FFmpeg = r.tool(ctx, r.cfg.FFmpeg, old.Tools.FFmpeg, video.Version, "ffmpeg unavailable")
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := r.client.Status(readCtx)
	if err == nil && (old.Snap == nil || old.Snap.W != st.W) {
		var all anam.Facets
		all, err = r.reader.Facets(readCtx, facetTypes...)
		if err == nil {
			next.Snap, err = buildSnapshot(all, time.Now())
			if err == nil && len(next.Snap.skipped) > 0 {
				r.log.Warn("Anam facts skipped", "skipped_facts", next.Snap.skipped)
			}
		}
	}
	now := time.Now()
	if err != nil {
		next.Snap = old.Snap
		since := old.Anam.Since
		if old.Anam.Answering || since.IsZero() {
			since = now
		}
		next.Anam = AnamState{Since: since, Problem: anamProblem(err)}
		r.log.Error("Anam refresh failed", "error", err)
	} else {
		next.CheckedAt = now
		next.Anam = AnamState{Answering: true, Since: now}
	}
	r.views.value.Store(&next)
}
func anamProblem(err error) string {
	for _, kind := range []error{anam.ErrNotAnswering, anam.ErrTokenMissing, anam.ErrTokenRefused, anam.ErrUnexpected, anam.ErrTooLarge} {
		if errors.Is(err, kind) {
			return kind.Error()
		}
	}
	return "Anam record is unusable"
}
func (r *refresher) tool(ctx context.Context, name string, old Tool, version func(context.Context, string) (string, string, error), phrase string) Tool {
	var stamp toolStamp
	path, err := exec.LookPath(name)
	if err == nil {
		if info, e := os.Stat(path); e == nil {
			stamp = toolStamp{path, info.Size(), info.ModTime(), true}
		}
	}
	// Only a good version is cached. A failed check is retried on every tick,
	// so one slow check at boot does not last until the binary changes.
	if old.stamp == stamp && old.Version != "" {
		return old
	}
	path, v, err := version(ctx, name)
	if err != nil {
		if old.Problem == "" {
			r.log.Error(phrase, "error", err)
		}
		return Tool{Problem: phrase, stamp: stamp}
	}
	if old.Problem != "" {
		r.log.Info("tool available", "tool", name)
	}
	return Tool{Path: path, Version: v, stamp: stamp}
}
func (h *holder) status() map[string]any {
	v := h.value.Load()
	var w any
	var age any
	skipped := map[string]int{}
	if v.Snap != nil {
		w = v.Snap.W
		skipped = v.Snap.skipped
		age = time.Since(v.CheckedAt).Seconds()
	}
	return map[string]any{"w": w, "age_s": age, "checked_at": v.CheckedAt, "anam": v.Anam, "tools": v.Tools, "skipped_facts": skipped}
}
