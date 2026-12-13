//go:build darwin || linux

package align

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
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
	given := func(context.Context) (string, error) { asked.Add(1); return version, nil }
	read := func(version func(context.Context) (string, error)) Report {
		tr, err := extract.OpenTracesReader(w.cfg, version)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tr.Close() }()
		return RunReader(context.Background(), w.cfg, e2eSession, tr, Options{Version: "test"})
	}
	root, cache := snapshot(t, w.root), snapshot(t, w.cfg.CacheDir)
	r := read(given)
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
	if r = read(nil); r.ExitCode() != 3 || r.Summary.Skipped != 1 {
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
	tr, err := extract.OpenTracesReader(w.cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	r := RunReader(context.Background(), w.cfg, e2eSession, tr, Options{Version: "test"})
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

// readOnlyRun aligns from the cache the way status does.
func readOnlyRun(t *testing.T, w *e2e) Report {
	t.Helper()
	tr, err := extract.OpenTracesReader(w.cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	return RunReader(context.Background(), w.cfg, e2eSession, tr, Options{Version: "test"})
}

// manifests lists the manifest of every entry in the cache, with the job it is for.
func manifests(t *testing.T, cache string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(cache, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "manifest.json" {
			return err
		}
		raw, err := os.ReadFile(p) //nolint:gosec,nolintlint // the test's own cache
		if err != nil {
			return err
		}
		var m struct {
			Job string `json:"job"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		out[p] = m.Job
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The bytes placed are the bytes the manifest describes. An older entry that
// records no output digest, and an output that is not the recorded one, are not
// extracted, so a log is not placed from them.
func TestAnEntryWithNoDigestOrAnAlteredOutputIsNotPlacedFrom(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, want string
		damage     func(t *testing.T, manifest string)
	}{
		{"no output digest", "no output digest", func(t *testing.T, manifest string) {
			raw, err := os.ReadFile(manifest) //nolint:gosec,nolintlint // the test's own cache
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			delete(m, "output_sha256")
			delete(m, "output_bytes")
			out, _ := json.Marshal(m)
			if err := os.WriteFile(manifest, out, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"altered output", "not the recorded one", func(t *testing.T, manifest string) {
			output := filepath.Join(filepath.Dir(manifest), "output")
			raw, err := os.ReadFile(output) //nolint:gosec,nolintlint // the test's own cache
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 0x01
			if err := os.WriteFile(output, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newE2E(t, []flight{moving(1), moving(2)}, "")
			w.extract(t)
			for manifest := range manifests(t, w.cfg.CacheDir) {
				c.damage(t, manifest)
			}
			r := readOnlyRun(t, w)
			v := r.Verdicts()[evidencePath("blackbox/btfl_001.bbl")]
			if r.ExitCode() != 2 || v.Placed || v.Down || !strings.Contains(v.Reason, c.want) || !strings.Contains(v.Reason, "workbench extract") {
				t.Fatalf("exit %d: %+v", r.ExitCode(), v)
			}
		})
	}
}

// A cache the disk will not read says nothing of the file. A radio trace that
// cannot be opened must not drop the radio log and leave the blackbox log a
// definite "no radio log pairs with it": it is a dependency, the log is not
// known, and the exit code says so.
func TestAnUnreadableRadioTraceLeavesTheBlackboxLogUnknown(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads what the mode forbids")
	}
	w := newE2E(t, []flight{moving(1), moving(2)}, "")
	w.extract(t)
	for manifest, job := range manifests(t, w.cfg.CacheDir) {
		if job != extract.RadioJob {
			continue
		}
		output := filepath.Join(filepath.Dir(manifest), "output")
		if err := os.Chmod(output, 0); err != nil {
			t.Fatal(err)
		}
		break
	}
	r := readOnlyRun(t, w)
	v := r.Verdicts()[evidencePath("blackbox/btfl_001.bbl")]
	if r.ExitCode() != 3 || !v.Down || v.Placed || strings.Contains(v.Reason, "no armed radio log pairs") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), v)
	}
}

func evidencePath(rel string) string { return "flights/" + e2eSession + "/evidence/" + rel }
