//go:build darwin || linux

package align

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
)

// A read-only run is what status does: it places from what extract left, claims
// nothing in the cache, and starts no tool when the caller has the decoder's
// version already.
func TestAReadOnlyRunPlacesFromTheCacheStartsNoToolAndChangesNothing(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1), turtle(2), moving(3)}, "")
	w.extract(t)
	_, version, err := blackbox.Version(t.Context(), w.cfg.BlackboxDecode)
	if err != nil {
		t.Fatal(err)
	}
	// With the decoder gone, a run that started it to ask would skip every log.
	w.cfg.BlackboxDecode = filepath.Join(t.TempDir(), "no-such-decoder")
	var asked atomic.Int32
	opt := Options{Version: "test", ReadOnly: true, DecoderVersion: func(context.Context) (string, error) { asked.Add(1); return version, nil }}
	root, cache := snapshot(t, w.root), snapshot(t, w.cfg.CacheDir)
	r := Run(context.Background(), w.cfg, e2eSession, opt)
	if r.ExitCode() != 0 || r.Summary.Placed != 3 || r.Summary.Skipped != 0 {
		t.Fatalf("exit %d: %s %+v", r.ExitCode(), r.Error, r.Summary)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the decoder's version was asked for %d times", n)
	}
	if !slices.Equal(root, snapshot(t, w.root)) || !slices.Equal(cache, snapshot(t, w.cfg.CacheDir)) {
		t.Error("a read-only run changed the data folder or the cache")
	}
	v := r.Verdicts()[evidencePath("blackbox/btfl_001.bbl")]
	if !v.Placed || !strings.Contains(v.Reason, "3 logs placed") || !strings.Contains(v.Reason, MethodThrottle) || !strings.Contains(v.Reason, MethodPackPowerOn) {
		t.Errorf("%+v", v)
	}
	// Without a version to hand, the one tool it starts is the decoder's --help,
	// and with no decoder that is a dependency down.
	opt.DecoderVersion = nil
	if r = Run(context.Background(), w.cfg, e2eSession, opt); r.ExitCode() != 3 || r.Summary.Skipped != 1 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
	if v := r.Verdicts()[evidencePath("blackbox/btfl_001.bbl")]; !v.Down || v.Placed {
		t.Errorf("%+v", v)
	}
}

// A cache that was never made holds nothing: a read-only run says every log is
// not extracted, and does not make it. The same run without ReadOnly does.
func TestAReadOnlyRunOnACacheThatIsNotThereMakesNothing(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1)}, "")
	r := Run(context.Background(), w.cfg, e2eSession, Options{Version: "test", ReadOnly: true})
	if r.ExitCode() != 2 || r.Error != "" || r.Summary.Skipped != 2 {
		t.Fatalf("exit %d: %s %+v", r.ExitCode(), r.Error, r.Summary)
	}
	v := r.Verdicts()[evidencePath("blackbox/btfl_001.bbl")]
	if v.Placed || v.Down || !v.RetryMayHelp || !strings.Contains(v.Reason, "extract") {
		t.Errorf("%+v", v)
	}
	if _, err := os.Stat(w.cfg.CacheDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a read-only run made the cache: %v", err)
	}
	Run(context.Background(), w.cfg, e2eSession, Options{Version: "test"})
	if _, err := os.Stat(w.cfg.CacheDir); err != nil {
		t.Fatalf("a run that is not read-only leaves no cache, so this test proves nothing: %v", err)
	}
}

func evidencePath(rel string) string { return "flights/" + e2eSession + "/evidence/" + rel }
