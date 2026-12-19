//go:build darwin || linux

package align

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// cancelOn is a trace reader that cancels the run during its nth read, as an
// interrupt does while a file is being read, and fails that read as a cancelled
// context fails it.
type cancelOn struct {
	TraceReader
	n      int32
	reads  atomic.Int32
	cancel context.CancelFunc
}

func (c *cancelOn) Read(ctx context.Context, ev session.Evidence) (traces.File, error) {
	if c.reads.Add(1) == c.n {
		c.cancel()
		return traces.File{}, context.Canceled
	}
	return c.TraceReader.Read(ctx, ev)
}

// A cancel during the read of the last file has no later file to notice it. The
// run is still interrupted: exit 3, an error that says so, and no assembly.
func TestACancelDuringTheLastFileReadIsAnInterrupt(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1), turtle(2)}, "")
	w.extract(t)
	tr, err := extract.OpenTracesReader(w.cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	count := &cancelOn{TraceReader: tr}
	if r := RunReader(t.Context(), w.cfg, e2eSession, count, Options{Version: "test"}); r.ExitCode() != 0 {
		t.Fatalf("the uncancelled run exited %d: %s", r.ExitCode(), r.Error)
	}
	last := count.reads.Load()
	if last < 2 {
		t.Fatalf("%d reads, so there is no last file to cancel in", last)
	}
	for _, n := range []int32{last, 1} {
		ctx, cancel := context.WithCancel(t.Context())
		r := RunReader(ctx, w.cfg, e2eSession, &cancelOn{TraceReader: tr, n: n, cancel: cancel}, Options{Version: "test"})
		cancel()
		if r.ExitCode() != 3 || r.Error == "" {
			t.Errorf("cancel on read %d of %d: exit %d, error %q", n, last, r.ExitCode(), r.Error)
		}
		if len(r.Radio) != 0 || r.Summary.Placed != 0 {
			t.Errorf("cancel on read %d of %d still assembled: %+v", n, last, r.Summary)
		}
	}
}
