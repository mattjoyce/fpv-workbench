//go:build darwin || linux

package align

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const (
	e2eSession = "2026-01-02-test-site"
	e2eArm     = int64(1_767_348_000_000) // 2026-01-02 10:00:00 on the radio clock
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sha(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

// radioCSV writes a synthetic radio log as the radio does.
func radioCSV(l traces.Log) string {
	col := func(name string) []int64 { c, _ := l.Column(name); return c.Data }
	var b strings.Builder
	b.WriteString("Date,Time,1RSS(dBm),RQly(%),TQly(%),TPWR(mW),FM,CH1(us),CH2(us),CH3(us),CH4(us)\n")
	fm, _ := l.Column("fm")
	for i, ms := range col("time_ms") {
		at := time.UnixMilli(ms).UTC()
		fmt.Fprintf(&b, "%s,%s,-50,100,99,50,%s,%d,%d,%d,%d\n", at.Format("2006-01-02"), at.Format("15:04:05.000"),
			fm.Strings[0], col("stick_roll")[i], col("stick_pitch")[i], col("stick_throttle")[i], col("stick_yaw")[i])
	}
	return b.String()
}

// decoderCSV writes a synthetic blackbox log as the decoder does.
func decoderCSV(l traces.Log) string {
	col := func(name string) []int64 { c, _ := l.Column(name); return c.Data }
	var b strings.Builder
	b.WriteString(strings.Join(fakedecoder.Columns, ", ") + "\n")
	for i, us := range col("time_us") {
		fmt.Fprintf(&b, "%d, %d, %d, %d, %d, %d, 3.80, 0.10, 1000, 0, 0, 0, 10, 20, 2048, 158, 159, 160, 161, 5, 6, 7, 8, 0, ANGLE_MODE, 1\n",
			i, us, col("rc_roll")[i], col("rc_pitch")[i], col("rc_yaw")[i], col("rc_throttle")[i])
	}
	return b.String()
}

type e2e struct {
	cfg   config.Config
	root  string
	truth []int64
}

// newE2E makes a session of one blackbox file that holds the given flights as
// separate logs, and one radio log for each, and extracts it.
func newE2E(t *testing.T, flights []flight, sessionYAML string) *e2e {
	t.Helper()
	root := t.TempDir()
	ev := filepath.Join(root, "flights", e2eSession, "evidence")
	var logs []fakedecoder.Log
	var truth []int64
	armMs := e2eArm
	for i, f := range flights {
		const dur = 20
		rl := synthRadio(f, armMs, dur, true)
		name := fmt.Sprintf("Model-2026-01-02-%06d.csv", 100000+i*100)
		data := radioCSV(rl)
		write(t, filepath.Join(ev, "RadioLogs", name), data)
		write(t, filepath.Join(ev, "RadioLogs", "SHA256SUMS"), "")
		bl := synthBox(f, i+1, 0.04, 60+float64(i)*30, dur)
		logs = append(logs, fakedecoder.Log{
			CSV: decoderCSV(bl), Headers: fakedecoder.Headers("Betaflight 2026.6.0-alpha (abcdef012) TESTTARGET"),
			Events: `{"name":"Log clean end", "time":1}` + "\n",
		})
		truth = append(truth, armMs+40)
		armMs += 30_000
	}
	var sums strings.Builder
	files, _ := filepath.Glob(filepath.Join(ev, "RadioLogs", "*.csv"))
	for _, p := range files {
		data, _ := os.ReadFile(p) //nolint:gosec,nolintlint // The test's own temp file.
		fmt.Fprintf(&sums, "%s  %s\n", sha(string(data)), filepath.Base(p))
	}
	write(t, filepath.Join(ev, "RadioLogs", "SHA256SUMS"), sums.String())
	write(t, filepath.Join(ev, "blackbox", "btfl_001.bbl"), "one file, several logs")
	write(t, filepath.Join(ev, "blackbox", "SHA256SUMS"), sha("one file, several logs")+"  btfl_001.bbl\n")
	if sessionYAML != "" {
		write(t, filepath.Join(root, "flights", e2eSession, "session.yaml"), sessionYAML)
	}
	cfg := config.Config{
		DataRoot: root, AnamURL: "http://127.0.0.1:1", TokenFile: filepath.Join(t.TempDir(), "no-such-token"),
		CacheDir: filepath.Join(t.TempDir(), "cache"), JobTimeout: 20 * time.Second, WorkerRestarts: 1, WorkerRestartWindow: time.Minute,
		BlackboxDecode: fakedecoder.New(t, fakedecoder.Options{Logs: logs}),
	}
	return &e2e{cfg: cfg, root: root, truth: truth}
}

func (w *e2e) extract(t *testing.T) {
	t.Helper()
	if r := extract.Run(context.Background(), w.cfg, e2eSession, extract.Options{Version: "test"}); r.ExitCode() != 0 {
		t.Fatalf("extract: %+v", r)
	}
}

func (w *e2e) align() Report {
	return Run(context.Background(), w.cfg, e2eSession, Options{Version: "test"})
}

func TestAlignReadsTheCacheAndWorksWithAnamDown(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1), turtle(2), moving(3)}, "")
	w.extract(t)
	before := snapshot(t, w.root)
	r := w.align()
	if r.ExitCode() != 0 || !r.OK || r.Error != "" || r.Schema != "workbench.align/1" || r.Session != e2eSession || r.Version != "test" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if r.Summary.Placed != 3 || r.Summary.Failed != 0 || len(r.Results) != 4 { // one blackbox file and three radio logs
		t.Fatalf("%+v", r.Summary)
	}
	var placed []Placement
	for _, res := range r.Results {
		if res.Job == BlackboxJob {
			placed = res.Placements
		}
	}
	if len(placed) != 3 {
		t.Fatalf("%d placements", len(placed))
	}
	methods := []string{placed[0].Method, placed[1].Method, placed[2].Method}
	if methods[0] != MethodThrottle || methods[1] != MethodPackPowerOn || methods[2] != MethodThrottle {
		t.Fatalf("methods %v", methods)
	}
	for i, pl := range placed {
		near(t, fmt.Sprintf("log %d", i+1), pl.StartMs, w.truth[i], 10)
		if pl.Log != i+1 || !strings.HasPrefix(pl.Start, "2026-01-02T10:0") || strings.ContainsAny(pl.Start[10:], "+Z") {
			t.Errorf("%+v", pl)
		}
	}
	// With no session file the packs are numbered and not named, and the radio
	// clock has no zone.
	if r.Packs.Status != "unnamed" || r.RadioUTCOffset != "" || len(r.Radio) != 3 {
		t.Fatalf("%+v", r.Packs)
	}
	if after := snapshot(t, w.root); strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Fatal("align changed the data folder")
	}
	// The same bytes come out each time.
	again, first := mustJSON(t, w.align()), mustJSON(t, r)
	if again != first {
		t.Fatalf("a second run differs:\n%s\n%s", again, first)
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(first), &back); err != nil || back["schema"] != "workbench.align/1" {
		t.Fatal(err)
	}
}

func TestACombinedFileIsFoundByContentAndNotPlacedTwice(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1), moving(2)}, "")
	// A second file the decoder reads as the same two logs. Its name says
	// nothing, and neither does its size.
	ev := filepath.Join(w.root, "flights", e2eSession, "evidence", "blackbox")
	write(t, filepath.Join(ev, "dump.bbl"), "the whole flash")
	write(t, filepath.Join(ev, "SHA256SUMS"), sha("one file, several logs")+"  btfl_001.bbl\n"+sha("the whole flash")+"  dump.bbl\n")
	w.extract(t)
	r := w.align()
	if r.ExitCode() != 0 || r.Summary.Placed != 2 || r.Summary.Duplicates != 2 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
	for _, res := range r.Results {
		switch {
		case strings.HasSuffix(res.File, "dump.bbl"):
			if len(res.Placements) != 0 || len(res.Duplicates) != 2 || res.Status != StatusOK || res.Duplicates[0].Of == "" ||
				len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "2 of 2 logs repeat") {
				t.Errorf("%+v", res)
			}
		case strings.HasSuffix(res.File, "btfl_001.bbl"):
			if len(res.Placements) != 2 || len(res.Duplicates) != 0 {
				t.Errorf("%+v", res)
			}
		}
	}
}

func TestAlignBeforeExtractIsSkippedAndSaysWhat(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1)}, "")
	r := w.align()
	// Nothing is down: a step was missed, which is the contract's usage code.
	if r.ExitCode() != 2 || r.OK || r.Summary.Skipped != 2 || r.Summary.Placed != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
	for _, res := range r.Results {
		if res.Status != StatusSkipped || !res.RetryMayHelp || !strings.Contains(res.Reason, "extract") {
			t.Errorf("%+v", res)
		}
	}
}

func TestAlignWithoutItsDecoderIsADependencyAndExits3(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1)}, "")
	w.extract(t)
	w.cfg.BlackboxDecode = filepath.Join(t.TempDir(), "no-such-decoder")
	if r := w.align(); r.ExitCode() != 3 || r.Summary.Skipped != 1 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Summary)
	}
}

func TestAlignNamesPacksFromTheSessionFile(t *testing.T) {
	t.Parallel()
	yaml := func(order string) string {
		return "version: 1\nradio_utc_offset: \"+11:00\"\nbattery_names: [Amber, Teal]\npack_order: " + order + "\npilot_position: \"\"\nnotes: \"\"\njudgement: {}\n"
	}
	// Three arms 30 s apart on one pack: one pack in the session file fits.
	w := newE2E(t, []flight{moving(1), moving(2), moving(3)}, yaml("[2]"))
	w.extract(t)
	r := w.align()
	if r.ExitCode() != 0 || r.Packs.Status != "named" || r.RadioUTCOffset != "+11:00" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Packs)
	}
	for _, res := range r.Results {
		for _, pl := range res.Placements {
			if pl.Battery != "Teal" || !strings.HasSuffix(pl.Start, "+11:00") {
				t.Errorf("%+v", pl)
			}
		}
	}
	// Two packs in the file against one measured: reported, and none proposed.
	write(t, filepath.Join(w.root, "flights", e2eSession, "session.yaml"), yaml("[2, 1]"))
	r = w.align()
	if r.ExitCode() != 0 || r.Packs.Status != "disagree" || r.Packs.List[0].Proposed || r.Packs.Reason == "" {
		t.Fatalf("%+v", r.Packs)
	}
	for _, res := range r.Results {
		for _, pl := range res.Placements {
			if pl.Battery != "" {
				t.Errorf("%+v", pl)
			}
		}
	}
}

func TestAlignRefusesAMissingSession(t *testing.T) {
	t.Parallel()
	w := newE2E(t, []flight{moving(1)}, "")
	r := Run(context.Background(), w.cfg, "no-such-session", Options{})
	if r.ExitCode() != 2 || r.Error == "" || len(r.Results) != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	w.cfg.DataRoot = filepath.Join(t.TempDir(), "gone")
	if r = w.align(); r.ExitCode() != 3 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d %d", p, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
