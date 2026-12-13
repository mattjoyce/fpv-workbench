package align

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// hungShare stands in for a data root that stops answering: a hung mount cannot
// be made in a test. Every read that needs the share, a file with no declared
// digest, costs one timeout; a file with a declared digest is read from the
// cache.
type hungShare struct{ shareReads atomic.Int32 }

func (h *hungShare) Read(ctx context.Context, ev session.Evidence) (traces.File, error) {
	if _, err := h.Digest(ctx, ev); err != nil {
		return traces.File{}, err
	}
	return traces.File{Kind: traces.KindRadio, Logs: []traces.Log{synthRadio(moving(1), 1_797_053_853_450, 5, true)}}, nil
}

func (h *hungShare) Digest(_ context.Context, ev session.Evidence) (string, error) {
	if ev.SHA256 != "" {
		return ev.SHA256, nil
	}
	h.shareReads.Add(1)
	return "", fmt.Errorf("reading %s: data root %w after 1m0s", ev.Path, config.ErrNotAnswering)
}

func TestAfterTheShareStopsAnsweringOnlyDeclaredFilesAreRead(t *testing.T) {
	t.Parallel()
	h := &hungShare{}
	l := &loader{ctx: t.Context(), tr: h, log: slog.New(slog.DiscardHandler)}
	evs := []session.Evidence{
		{Path: "RadioLogs/a.csv"},
		{Path: "RadioLogs/b.csv"},
		{Path: "RadioLogs/c.csv", SHA256: strings.Repeat("c", 64)},
		{Path: "RadioLogs/d.csv"},
	}
	var got []loaded
	for _, ev := range evs {
		got = append(got, l.load(ev, traces.KindRadio))
	}
	if n := h.shareReads.Load(); n != 1 {
		t.Fatalf("%d reads of a share that had stopped answering", n)
	}
	for _, i := range []int{0, 1, 3} {
		if g := got[i]; g.status != StatusSkipped || g.code != exitDependency || !g.retry {
			t.Errorf("%s: %+v", g.ev.Path, g)
		}
	}
	if !strings.Contains(got[1].reason, "stopped answering for an earlier file") {
		t.Errorf("%q", got[1].reason)
	}
	if g := got[2]; g.status != "" || g.radio == nil {
		t.Errorf("a declared file in the cache was not read: %+v", g)
	}
}
