//go:build darwin || linux

package extract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const (
	alphaRev = "Betaflight 2026.6.0-alpha (abcdef012) TESTTARGET"
	radioCSV = "Date,Time,1RSS(dBm),RQly(%),TQly(%),TPWR(mW),FM,CH1(us),CH2(us),CH3(us),CH4(us)\n" +
		"2026-01-02,10:00:00.100,-50,100,99,50,\"AIR\",1500,1500,1000,1500\n" +
		"2026-01-02,10:00:01.100,-51,99,98,50,\"AIR\",1500,1500,1200,1500\n"
)

type world struct {
	t       *testing.T
	root    string
	cfg     config.Config
	anam    *atomic.Int32
	session string
}

func sum(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newWorld makes a small synthetic session: two blackbox files (the second holds
// two logs), one radio log, and files extract must leave alone.
func newWorld(t *testing.T, decoder fakedecoder.Options) *world {
	t.Helper()
	w := &world{t: t, root: t.TempDir(), anam: &atomic.Int32{}, session: "2026-01-02-test-site"}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { w.anam.Add(1) }))
	t.Cleanup(srv.Close)
	ev := filepath.Join(w.root, "flights", w.session, "evidence")
	bbl := map[string]string{"btfl_001.bbl": "first log file", "btfl_002.bbl": "second log file"}
	var sums strings.Builder
	for name, data := range bbl {
		write(t, filepath.Join(ev, "blackbox", name), data)
		fmt.Fprintf(&sums, "%s  %s\n", sum(data), name)
	}
	write(t, filepath.Join(ev, "blackbox", "SHA256SUMS"), sums.String())
	write(t, filepath.Join(ev, "RadioLogs", "Model-2026-01-02-100000.csv"), radioCSV)
	write(t, filepath.Join(ev, "RadioLogs", "SHA256SUMS"), sum(radioCSV)+"  Model-2026-01-02-100000.csv\n")
	write(t, filepath.Join(ev, "weather.csv"), "time,temp\n1,2\n")
	write(t, filepath.Join(ev, "video", "notes.txt"), "not a log")
	if decoder.Logs == nil {
		decoder.Logs = []fakedecoder.Log{okLog(6)}
	}
	w.cfg = config.Config{
		DataRoot: w.root, AnamURL: srv.URL, CacheDir: filepath.Join(t.TempDir(), "cache"),
		JobTimeout: 20 * time.Second, WorkerRestarts: 1, WorkerRestartWindow: time.Minute,
		BlackboxDecode: fakedecoder.New(t, decoder),
	}
	return w
}

func okLog(n int) fakedecoder.Log {
	return fakedecoder.Log{
		CSV:     fakedecoder.CSV(n, func(i int) string { return [...]string{"0", "ANGLE_MODE", "ANGLE_MODE|HORIZON_MODE"}[i%3] }),
		Headers: fakedecoder.Headers(alphaRev),
		Events:  `{"name":"Log clean end", "time":1}` + "\n",
	}
}

func (w *world) run(opt Options) Report {
	w.t.Helper()
	opt.Version = "test"
	return Run(context.Background(), w.cfg, w.session, opt)
}

func find(t *testing.T, r Report, suffix string) Result {
	t.Helper()
	for _, res := range r.Results {
		if strings.HasSuffix(res.File, suffix) {
			return res
		}
	}
	t.Fatalf("no result for %s in %+v", suffix, r.Results)
	return Result{}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// snapshot lists every path under dir with its size and time.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d %d %v", p, info.Size(), info.ModTime().UnixNano(), info.Mode()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExtractSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(6), okLog(4)}})
	before := snapshot(t, w.root)
	r := w.run(Options{})
	if r.ExitCode() != 0 || !r.OK || r.Error != "" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if r.Schema != "workbench.extract/1" || r.Session != w.session || r.Version != "test" || len(r.Tools["blackbox_decode"]) == 0 {
		t.Fatalf("report header %+v", r)
	}
	if r.Summary != (Summary{OK: 3}) || len(r.Results) != 3 {
		t.Fatalf("summary %+v, results %d", r.Summary, len(r.Results))
	}
	b := find(t, r, "btfl_001.bbl")
	if b.Job != DecodeJob || b.Status != StatusOK || b.Cached || !b.Declared || len(b.Logs) != 2 || b.Entry == "" {
		t.Fatalf("blackbox result %+v", b)
	}
	l := b.Logs[0]
	if l.Frames != 6 || l.DurationS != 0.025 || l.Firmware != "Betaflight 2026.6.0-alpha" || !slices.Equal(l.FlightModes, []string{"angle", "acro"}) || l.CleanEnd == nil || !*l.CleanEnd {
		t.Fatalf("log summary %+v", l)
	}
	if b.Logs[1].Frames != 4 {
		t.Fatalf("second log %+v", b.Logs[1])
	}
	rad := find(t, r, "Model-2026-01-02-100000.csv")
	if rad.Job != RadioJob || rad.Logs[0].Rows != 2 || rad.Logs[0].DurationS != 1 || rad.Logs[0].Frames != 0 {
		t.Fatalf("radio result %+v", rad)
	}
	for _, res := range r.Results {
		if strings.HasSuffix(res.File, "weather.csv") || strings.HasSuffix(res.File, "notes.txt") {
			t.Errorf("extract took %s", res.File)
		}
	}
	if after := snapshot(t, w.root); !slices.Equal(before, after) {
		t.Fatalf("the data folder changed:\nbefore %v\nafter  %v", before, after)
	}
	if w.anam.Load() != 0 {
		t.Fatal("extract contacted Anam")
	}
	// A second run reads the cache and gives the same report.
	again := w.run(Options{})
	if again.Summary != (Summary{OK: 3, Cached: 3}) || again.ExitCode() != 0 {
		t.Fatalf("second run %+v", again.Summary)
	}
	for i := range again.Results {
		again.Results[i].Cached = false
	}
	if a, b := mustJSON(t, again.Results), mustJSON(t, r.Results); a != b {
		t.Fatalf("a cached report differs:\n%s\n%s", a, b)
	}
}

func TestExtractWorksWithAnamDown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	w.cfg.AnamURL = "http://127.0.0.1:1"
	w.cfg.TokenFile = filepath.Join(t.TempDir(), "no-such-token")
	if r := w.run(Options{}); r.ExitCode() != 0 || r.Summary.OK != 3 {
		t.Fatalf("%+v", r)
	}
}

func TestDigestMismatchIsRefusedEveryTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	ev := filepath.Join(w.root, "flights", w.session, "evidence", "blackbox")
	// The file changed after the manifest was written.
	write(t, filepath.Join(ev, "btfl_001.bbl"), "someone edited this")
	for range 2 {
		r := w.run(Options{})
		bad := find(t, r, "btfl_001.bbl")
		if bad.Status != StatusFailed || bad.RetryMayHelp || bad.Cached || !strings.Contains(bad.Reason, "evidence is never fixed") || bad.Entry != "" {
			t.Fatalf("mismatch result %+v", bad)
		}
		if bad.SHA256 != sum("someone edited this") {
			t.Fatalf("the report names %s, not the digest of the bytes read", bad.SHA256)
		}
		if r.ExitCode() != 1 || r.OK || r.Summary.Failed != 1 || r.Summary.OK != 2 {
			t.Fatalf("exit %d, %+v", r.ExitCode(), r.Summary)
		}
	}
	// No entry was made for the refused file.
	if sum, err := jobsSummary(t, w); err != nil || sum != 2 {
		t.Fatalf("%d cache entries for two good files, %v", sum, err)
	}
	// Once the manifest names what is on disk, the file is used.
	write(t, filepath.Join(ev, "SHA256SUMS"), sum("someone edited this")+"  btfl_001.bbl\n"+sum("second log file")+"  btfl_002.bbl\n")
	if fixed := find(t, w.run(Options{}), "btfl_001.bbl"); fixed.Status != StatusOK {
		t.Fatalf("%+v", fixed)
	}
}

func jobsSummary(t *testing.T, w *world) (int, error) {
	t.Helper()
	s, err := jobs.Open(w.cfg.CacheDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = s.Close() }()
	r, err := s.Show()
	return r.Entries, err
}

func TestDecoderFailureIsAResultAndANewToolRetries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Mode: "fail"})
	r := w.run(Options{})
	bad := find(t, r, "btfl_001.bbl")
	if bad.Status != StatusFailed || !strings.Contains(bad.Reason, "boom") || bad.RetryMayHelp || r.ExitCode() != 1 {
		t.Fatalf("%+v exit %d", bad, r.ExitCode())
	}
	if rad := find(t, r, "Model-2026-01-02-100000.csv"); rad.Status != StatusOK {
		t.Fatal("one failed job stopped the radio log")
	}
	// A different decoder build is a different key, so the failure is not reused.
	w.cfg.BlackboxDecode = fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(3)}})
	if r := w.run(Options{}); r.ExitCode() != 0 || r.Summary.OK != 3 {
		t.Fatalf("%+v", r.Summary)
	}
}

func TestShortDecoderOutputIsNotStoredAsOK(t *testing.T) {
	t.Parallel()
	// The decoder counted seven frames and wrote six rows, and exited 0. This is
	// what a full disk leaves behind, since the decoder does not check its writes.
	short := okLog(6)
	short.Frames = 7
	w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{short}})
	for range 2 {
		r := w.run(Options{})
		bad := find(t, r, "btfl_001.bbl")
		if bad.Status != StatusFailed || !bad.RetryMayHelp || bad.Cached || !strings.Contains(bad.Reason, "log 1 has 6 rows and the decoder counted 7 frames") {
			t.Fatalf("%+v", bad)
		}
		if r.ExitCode() != 1 {
			t.Fatalf("exit %d", r.ExitCode())
		}
	}
	// With the disk back the decoder's count and the rows agree, and the file is ok.
	w.cfg.BlackboxDecode = fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(6)}})
	if r := w.run(Options{}); r.ExitCode() != 0 {
		t.Fatalf("%+v", r.Summary)
	}
}

func TestAnUnreadableLogIsReportedAndTheRestKept(t *testing.T) {
	t.Parallel()
	cut := fakedecoder.Log{NoSummary: true}
	w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(6), cut, okLog(4)}})
	r := w.run(Options{})
	b := find(t, r, "btfl_001.bbl")
	if r.ExitCode() != 0 || b.Status != StatusOK || len(b.Logs) != 3 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), b)
	}
	if b.Logs[0].Unreadable || !b.Logs[1].Unreadable || b.Logs[2].Unreadable || b.Logs[0].Frames != 6 || b.Logs[2].Frames != 4 {
		t.Fatalf("%+v", b.Logs)
	}
	if !slices.ContainsFunc(b.Warnings, func(w string) bool { return strings.HasPrefix(w, "log 2: ") && strings.Contains(w, "empty CSV") }) {
		t.Fatalf("warnings %v", b.Warnings)
	}
}

func TestDecoderKilledFromOutsideIsRetryable(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Mode: "signal"})
	r := w.run(Options{})
	bad := find(t, r, "btfl_001.bbl")
	if bad.Status != StatusFailed || !bad.RetryMayHelp || !strings.Contains(bad.Reason, "killed") {
		t.Fatalf("%+v", bad)
	}
	// A retryable failure is derived again, never served from the cache.
	if again := find(t, w.run(Options{}), "btfl_001.bbl"); again.Cached {
		t.Fatalf("%+v", again)
	}
}

func TestADecodeJobNeverGoesBackToTheShare(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel := "flights/" + w.session + "/evidence/blackbox/btfl_001.bbl"
	st, err := stageFile(w.root, filepath.Join(w.cfg.CacheDir, "tmp"), rel)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if st.digest != sum("first log file") || st.size != int64(len("first log file")) {
		t.Fatalf("%+v", st)
	}
	// The share's copy is gone once it has been staged, and the job still runs.
	if err := os.Remove(filepath.Join(w.root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
	e := &extractor{cfg: w.cfg, decoder: w.cfg.BlackboxDecode}
	out, err := os.Create(filepath.Join(t.TempDir(), "out")) //nolint:gosec,nolintlint // A test file in a temp dir.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if err := e.decode(t.Context(), rel, st, out); err != nil {
		t.Fatal(err)
	}
	// The staged copy has no name in the scratch directory.
	if entries, err := os.ReadDir(filepath.Join(w.cfg.CacheDir, "tmp")); err != nil || len(entries) != 0 {
		t.Fatalf("scratch holds %v (%v)", entries, err)
	}
}

// Not parallel: it measures what the whole process allocates, and the parallel
// tests wait until the sequential ones are done.
func TestExtractMemoryStaysFlatOnABigLog(t *testing.T) {
	w := newWorld(t, fakedecoder.Options{})
	bigFile(t, w.root, "flights/"+w.session+"/evidence/blackbox/big.bbl", 64<<20)
	var cold, hit Report
	coldBytes := allocated(func() { cold = w.run(Options{}) })
	hitBytes := allocated(func() { hit = w.run(Options{}) })
	if cold.ExitCode() != 0 || hit.ExitCode() != 0 || hit.Summary.Cached != 4 {
		t.Fatalf("cold %+v, hit %+v", cold.Summary, hit.Summary)
	}
	if b := find(t, hit, "big.bbl"); !b.Cached || b.SHA256 == "" {
		t.Fatalf("%+v", b)
	}
	t.Logf("a 64 MB log allocated %d bytes cold and %d on a cache hit", coldBytes, hitBytes)
	if coldBytes > 16<<20 || hitBytes > 16<<20 {
		t.Fatalf("a 64 MB log allocated %d bytes cold and %d on a cache hit", coldBytes, hitBytes)
	}
	if entries, err := os.ReadDir(filepath.Join(w.cfg.CacheDir, "tmp")); err == nil && len(entries) != 0 {
		t.Fatalf("scratch left behind: %v", entries)
	}
}

func TestTracesReadsWhatExtractLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(6), okLog(4)}})
	folder, err := session.ReadFolder(w.root, w.session)
	if err != nil {
		t.Fatal(err)
	}
	read := func(suffix string) (traces.File, error) {
		t.Helper()
		tr, err := OpenTraces(w.cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tr.Close() }()
		for _, ev := range folder.Evidence() {
			if strings.HasSuffix(ev.Path, suffix) {
				return tr.Read(t.Context(), ev)
			}
		}
		t.Fatalf("no evidence %s", suffix)
		return traces.File{}, nil
	}
	if _, err := read("btfl_001.bbl"); !errors.Is(err, ErrNotExtracted) {
		t.Fatalf("before extract: %v", err)
	}
	if r := w.run(Options{}); r.ExitCode() != 0 {
		t.Fatalf("%+v", r)
	}
	f, err := read("btfl_001.bbl")
	if err != nil || f.Kind != traces.KindBlackbox || len(f.Logs) != 2 || f.Logs[0].Rows != 6 || len(f.Logs[0].Columns[0].Data) != 6 {
		t.Fatalf("%v %+v", err, f)
	}
	rad, err := read("Model-2026-01-02-100000.csv")
	if err != nil || rad.Kind != traces.KindRadio || rad.Logs[0].Rows != 2 {
		t.Fatalf("%v %+v", err, rad)
	}
	// A file the manifest does not list is found by its own digest.
	write(t, filepath.Join(w.root, "flights", w.session, "evidence", "RadioLogs", "SHA256SUMS"), "")
	if folder, err = session.ReadFolder(w.root, w.session); err != nil {
		t.Fatal(err)
	}
	if rad, err = read("Model-2026-01-02-100000.csv"); err != nil || rad.Logs[0].Rows != 2 {
		t.Fatalf("undeclared: %v %+v", err, rad)
	}
	if _, err := read("weather.csv"); err == nil {
		t.Error("a file extract does not take was read")
	}
}

func TestTracesSaysWhyAFileHasNone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Mode: "signal"})
	if r := w.run(Options{}); r.ExitCode() != 1 {
		t.Fatalf("%+v", r.Summary)
	}
	folder, err := session.ReadFolder(w.root, w.session)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := OpenTraces(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	var failed *FailedError
	for _, ev := range folder.Evidence() {
		if strings.HasSuffix(ev.Path, "btfl_001.bbl") {
			if _, err := tr.Read(t.Context(), ev); !errors.As(err, &failed) || !failed.RetryMayHelp || !strings.Contains(failed.Reason, "killed") {
				t.Fatalf("%v", err)
			}
		}
	}
	w.cfg.BlackboxDecode = filepath.Join(t.TempDir(), "no-such-decoder")
	tr2, err := OpenTraces(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr2.Close() }()
	for _, ev := range folder.Evidence() {
		if strings.HasSuffix(ev.Path, "btfl_001.bbl") {
			if _, err := tr2.Read(t.Context(), ev); !errors.Is(err, ErrNoDecoder) {
				t.Fatalf("%v", err)
			}
		}
	}
}

func TestMissingDecoderSkipsItsJobsAndExits3(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	w.cfg.BlackboxDecode = filepath.Join(t.TempDir(), "no-such-decoder")
	r := w.run(Options{})
	if r.ExitCode() != 3 || r.Summary.Skipped != 2 || r.Summary.OK != 1 {
		t.Fatalf("exit %d, %+v", r.ExitCode(), r.Summary)
	}
	if s := find(t, r, "btfl_002.bbl"); s.Status != StatusSkipped || !s.RetryMayHelp || !strings.Contains(s.Reason, "blackbox_decode is not available") {
		t.Fatalf("%+v", s)
	}
}

func TestTimeoutFailsTheJobAndSaysARetryMayHelp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{Mode: "hang"})
	w.cfg.JobTimeout = 400 * time.Millisecond
	r := w.run(Options{})
	bad := find(t, r, "btfl_001.bbl")
	if bad.Status != StatusFailed || !bad.RetryMayHelp || r.ExitCode() != 1 {
		t.Fatalf("%+v exit %d", bad, r.ExitCode())
	}
	// The environment caused it, so the next request tries again.
	if again := find(t, w.run(Options{}), "btfl_001.bbl"); again.Cached || again.Status != StatusFailed || !again.RetryMayHelp {
		t.Fatalf("a timeout was served from the cache: %+v", again)
	}
	entries, err := os.ReadDir(filepath.Join(w.cfg.CacheDir, "tmp"))
	if err == nil && len(entries) != 0 {
		t.Fatalf("scratch left behind: %v", entries)
	}
}

func TestBusySlotSkipsAndExits3(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(t.TempDir(), "started")
	w := newWorld(t, fakedecoder.Options{Mode: "slow", Marker: marker, Logs: []fakedecoder.Log{okLog(3)}})
	first := make(chan Report, 1)
	go func() { first <- w.run(Options{}) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first run never reached the decoder")
		}
		time.Sleep(10 * time.Millisecond)
	}
	second := w.run(Options{})
	if second.ExitCode() != 3 || second.Summary.Skipped == 0 {
		t.Fatalf("exit %d, %+v", second.ExitCode(), second.Summary)
	}
	for _, res := range second.Results {
		if res.Status == StatusSkipped && (!res.RetryMayHelp || !strings.Contains(res.Reason, "heavy slot")) {
			t.Fatalf("%+v", res)
		}
	}
	if r := <-first; r.ExitCode() != 0 {
		t.Fatalf("the first run was disturbed: %+v", r)
	}
}

func TestUnknownFirmwareIsAWarning(t *testing.T) {
	t.Parallel()
	odd := okLog(3)
	odd.Headers = fakedecoder.Headers("Betaflight 4.5.1 (abc123456) TESTTARGET")
	w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{odd}})
	r := w.run(Options{})
	b := find(t, r, "btfl_001.bbl")
	if r.ExitCode() != 0 || len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "not in the mode table") || len(b.Logs[0].FlightModes) != 0 {
		t.Fatalf("exit %d, %+v", r.ExitCode(), b)
	}
}

func TestSessionAndDataRootProblems(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	w.session = "no-such-session"
	if r := w.run(Options{}); r.ExitCode() != 2 || r.Error == "" || r.OK || r.Results == nil {
		t.Fatalf("missing session: exit %d %+v", r.ExitCode(), r)
	}
	w.session = "../escape"
	if r := w.run(Options{}); r.ExitCode() != 2 {
		t.Fatalf("session outside flights: exit %d", r.ExitCode())
	}
	w.cfg.DataRoot = filepath.Join(w.root, "gone")
	if r := w.run(Options{}); r.ExitCode() != 3 || !strings.Contains(r.Error, "data root") {
		t.Fatalf("missing data root: exit %d %+v", r.ExitCode(), r)
	}
}

// A folder the filesystem fails to read is a dependency down, not a usage error.
func TestUnreadableFolderExits3(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	w := newWorld(t, fakedecoder.Options{})
	locked := filepath.Join(w.root, "flights", w.session, "evidence", "RadioLogs")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if r := w.run(Options{}); r.ExitCode() != 3 || !strings.Contains(r.Error, "permission denied") {
		t.Fatalf("exit %d %+v", r.ExitCode(), r)
	}
}

func TestSessionName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"2026-12-12-peace-park": "2026-12-12-peace-park", "session:2026-12-12-peace-park": "2026-12-12-peace-park",
		"flights/2026-12-12-peace-park/": "2026-12-12-peace-park",
	} {
		if got := SessionName(in); got != want {
			t.Errorf("%q gave %q", in, got)
		}
	}
}

func TestTracesVerificationFailuresAreNotMissing(t *testing.T) {
	t.Parallel()
	for _, damage := range []string{"manifest", "output", "unreadable", "no digest"} {
		t.Run(damage, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, fakedecoder.Options{Logs: []fakedecoder.Log{okLog(6)}})
			if r := w.run(Options{}); r.ExitCode() != 0 {
				t.Fatal(r)
			}
			folder, err := session.ReadFolder(w.root, w.session)
			if err != nil {
				t.Fatal(err)
			}
			tr, err := OpenTracesReader(w.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tr.Close() }()
			for _, ev := range folder.Evidence() {
				kind, _ := Kind(ev)
				if kind != traces.KindRadio {
					continue
				}
				digest, err := tr.Digest(t.Context(), ev)
				if err != nil {
					t.Fatal(err)
				}
				entry, err := TraceKey(kind, digest, "").Path()
				if err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(w.cfg.CacheDir, entry)
				switch damage {
				case "manifest":
					write(t, filepath.Join(dir, "manifest.json"), "{")
				case "output":
					write(t, filepath.Join(dir, "output"), "replaced")
				case "unreadable":
					if err := os.Remove(filepath.Join(dir, "output")); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(filepath.Join(dir, "output"), 0o700); err != nil {
						t.Fatal(err)
					}
				case "no digest":
					raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
					if err != nil {
						t.Fatal(err)
					}
					var m jobs.Manifest
					if err := json.Unmarshal(raw, &m); err != nil {
						t.Fatal(err)
					}
					m.OutputSHA256 = ""
					raw, err = json.Marshal(m)
					if err != nil {
						t.Fatal(err)
					}
					write(t, filepath.Join(dir, "manifest.json"), string(raw))
				}
				if _, err := tr.Read(t.Context(), ev); !errors.Is(err, ErrCache) || errors.Is(err, ErrNotExtracted) || errors.Is(err, ErrUnverified) != (damage != "unreadable") {
					t.Fatalf("cache failure must permit retry, not missing-input fallback: %v", err)
				}
				return
			}
			t.Fatal("no radio evidence")
		})
	}
}
