//go:build darwin || linux

package status

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

const (
	name   = "2026-01-02-test-site"
	sid    = "session:" + name
	evdir  = "flights/" + name + "/evidence/"
	token  = "invented-reader-token-not-real-0123"
	alpha  = "Betaflight 2026.6.0-alpha (abcdef012) TESTTARGET"
	radio  = "Date,Time,1RSS(dBm),RQly(%),TQly(%),TPWR(mW),FM,CH1(us),CH2(us),CH3(us),CH4(us)\n2026-01-02,10:00:00.100,-50,100,99,50,\"AIR\",1500,1500,1000,1500\n2026-01-02,10:00:01.100,-51,99,98,50,\"AIR\",1500,1500,1200,1500\n"
	broken = "this is not a radio log\n"
)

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

// world is a synthetic session on disk, a cache filled by a real extract run,
// and an invented Anam that holds some of the files.
type world struct {
	t    *testing.T
	root string
	cfg  config.Config
	anam *invented
}

// files of the session. The undeclared ones are not in a SHA256SUMS.
var (
	declared = map[string]string{
		"blackbox/btfl_001.bbl":                 "first log",
		"blackbox/btfl_002.bbl":                 "second log",
		"RadioLogs/Model-2026-01-02-100000.csv": radio,
		"RadioLogs/broken.csv":                  broken,
		"video/VID00002.mov":                    "video two",
		"photos/IMG_0001.jpg":                   "a photo",
	}
	undeclared = map[string]string{
		"blackbox/btfl_003.bbl": "third log, not in the manifest",
		"video/VID00003.mov":    "video three, not in the manifest",
		"weather.csv":           "time,temp\n1,2\n",
	}
)

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, root: t.TempDir()}
	ev := filepath.Join(w.root, filepath.FromSlash(evdir))
	sums := map[string]*strings.Builder{}
	for rel, data := range declared {
		write(t, filepath.Join(ev, rel), data)
		dir := filepath.Dir(rel)
		if sums[dir] == nil {
			sums[dir] = &strings.Builder{}
		}
		fmt.Fprintf(sums[dir], "%s  %s\n", sum(data), filepath.Base(rel))
	}
	for dir, b := range sums {
		write(t, filepath.Join(ev, dir, "SHA256SUMS"), b.String())
	}
	for rel, data := range undeclared {
		write(t, filepath.Join(ev, rel), data)
	}
	w.anam = newInvented(t)
	w.cfg = config.Config{
		DataRoot: w.root, AnamURL: w.anam.srv.URL, TokenFile: w.anam.tokenFile, CacheDir: filepath.Join(t.TempDir(), "cache"),
		JobTimeout: 20 * time.Second, WorkerRestarts: 1, WorkerRestartWindow: time.Minute,
		BlackboxDecode: fakedecoder.New(t, fakedecoder.Options{Logs: []fakedecoder.Log{{
			CSV:     fakedecoder.CSV(6, func(int) string { return "ANGLE_MODE" }),
			Headers: fakedecoder.Headers(alpha),
			Events:  `{"name":"Log clean end", "time":1}` + "\n",
		}}}),
	}
	return w
}

// extract runs the real extract on the session, which fills the cache.
func (w *world) extract() {
	w.t.Helper()
	r := extract.Run(context.Background(), w.cfg, name, extract.Options{Version: "test"})
	if r.Summary.OK != 4 || r.Summary.Failed != 1 {
		w.t.Fatalf("extract: %+v", r)
	}
}

func (w *world) status(opt Options) Report {
	w.t.Helper()
	if opt.Anam == nil {
		c, err := anam.New(w.cfg.AnamURL, w.cfg.TokenFile, 2*time.Second)
		if err != nil {
			w.t.Fatal(err)
		}
		w.t.Cleanup(c.Close)
		opt.Anam = anam.NewReader(c)
	}
	opt.Version = "test"
	return Run(context.Background(), w.cfg, name, opt)
}

func file(t *testing.T, r Report, rel string) File {
	t.Helper()
	for _, f := range r.Files {
		if f.Path == evdir+rel {
			return f
		}
	}
	t.Fatalf("no %s in the report", rel)
	return File{}
}

// invented is a small Anam: /healthz, /v1/status and /v1/timeline, with the
// reader token checked on every /v1 call.
type invented struct {
	srv       *httptest.Server
	tokenFile string

	mu      sync.Mutex
	entries map[string][]map[string]any
	history map[uint64]map[string][]map[string]any
	head    uint64
	changes []anam.Change
	refuse  bool
	echo    bool // every /v1 call is a 503 whose body echoes the Authorization header
}

func newInvented(t *testing.T) *invented {
	t.Helper()
	a := &invented{entries: map[string][]map[string]any{}}
	a.tokenFile = filepath.Join(t.TempDir(), "reader.token")
	write(t, a.tokenFile, token+"\n")
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *invented) add(typ, status string, payload map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	raw, _ := json.Marshal(payload)
	a.entries[typ] = append(a.entries[typ], map[string]any{
		"facet_id": fmt.Sprintf("%s-facet-%d", typ, len(a.entries[typ])), "content_hash": "sha256:" + sum(string(raw)), "type": typ, "status": status, "payload": json.RawMessage(raw),
	})
}

func (a *invented) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.URL.Path == "/healthz" {
		_, _ = w.Write([]byte("ready\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if a.echo {
		echo := r.Header.Get("Authorization")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "proxy saw " + echo, "code": echo})
		return
	}
	if a.refuse || r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		return
	}
	head := a.head
	if head == 0 {
		head = 7
	}
	switch r.URL.Path {
	case "/v1/changes":
		changes := a.changes
		if changes == nil {
			changes = []anam.Change{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"w": head, "index_seq": head, "changes": changes})
	case "/v1/status":
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "v0-test", "subject": "matt-fpv", "w": head})
	case "/v1/timeline":
		snapshot := a.entries
		at := head
		if q := r.URL.Query().Get("w"); q != "" {
			at, _ = strconv.ParseUint(q, 10, 64)
			if historical, ok := a.history[at]; ok {
				snapshot = historical
			} else if at != head {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"unknown snapshot"}`))
				return
			}
		}
		entries := snapshot[r.URL.Query().Get("type")]
		if entries == nil {
			entries = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"w": at, "entries": entries})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// hold puts the session and some of its files on the invented Anam.
func (w *world) hold() {
	a := w.anam
	a.add("activity.session", "admitted", map[string]any{"id": sid, "at": "2026-01-02T10:00:00+11:00"})
	a.add("activity.flight.betaflight", "admitted", map[string]any{"id": "bblog:one/1", "file": map[string]any{"path": evdir + "blackbox/btfl_001.bbl", "sha256": strings.ToUpper(sum("first log"))}})
	a.add("activity.flight.betaflight", "admitted", map[string]any{"id": "bblog:one/2", "file": map[string]any{"path": evdir + "blackbox/btfl_001.bbl", "sha256": sum("first log")}})
	// A fact naming btfl_002's path with bytes the file does not have.
	a.add("activity.flight.betaflight", "admitted", map[string]any{"id": "bblog:old/1", "file": map[string]any{"path": evdir + "blackbox/btfl_002.bbl", "sha256": sum("older bytes")}})
	a.add("activity.flight.betaflight", "superseded", map[string]any{"id": "bblog:gone/1", "file": map[string]any{"path": "x", "sha256": sum("third log, not in the manifest")}})
	a.add("activity.flight.edgetx", "admitted", map[string]any{"id": "txlog:one", "file": map[string]any{"path": "elsewhere/renamed.csv", "sha256": sum(radio)}})
	a.add("media.recording", "admitted", map[string]any{"id": "rec:two", "path": evdir + "video/VID00002.mov", "sha256": sum("video two")})
	a.add("media.recording", "admitted", map[string]any{"id": "rec:three", "path": evdir + "video/VID00003.mov", "sha256": sum("other bytes")})
}

func TestStatusAfterExtract(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	write(t, filepath.Join(w.root, evdir, "blackbox", "btfl_004.bbl"), "a log added after extract")
	w.hold()
	r := w.status(Options{})
	if r.ExitCode() != 0 || !r.OK || r.Error != "" || r.Schema != ReportSchema || r.Session != name || r.AnamSession != sid {
		t.Fatalf("%+v", r)
	}
	if r.Anam.State != "answering" || r.Anam.W == nil || *r.Anam.W != 7 || r.Anam.Session == nil || !*r.Anam.Session {
		t.Fatalf("%+v", r.Anam)
	}
	type row struct{ extracted, aligned, anam string }
	want := map[string]row{
		"blackbox/btfl_001.bbl":                 {Yes, Unknown, Yes},
		"blackbox/btfl_002.bbl":                 {Yes, Unknown, No},
		"blackbox/btfl_003.bbl":                 {Yes, Unknown, No},
		"blackbox/btfl_004.bbl":                 {No, Unknown, No},
		"RadioLogs/Model-2026-01-02-100000.csv": {Yes, NotApplicable, Yes},
		"RadioLogs/broken.csv":                  {Failed, NotApplicable, No},
		"video/VID00002.mov":                    {NotApplicable, NotApplicable, Yes},
		"video/VID00003.mov":                    {NotApplicable, NotApplicable, Yes},
		"photos/IMG_0001.jpg":                   {NotApplicable, NotApplicable, NotApplicable},
		"weather.csv":                           {NotApplicable, NotApplicable, NotApplicable},
	}
	if len(r.Files) != len(want) {
		t.Fatalf("%d files: %+v", len(r.Files), r.Files)
	}
	for rel, wr := range want {
		f := file(t, r, rel)
		if got := (row{f.Extracted.State, f.Aligned.State, f.Anam.State}); got != wr {
			t.Errorf("%s: got %+v, want %+v", rel, got, wr)
		}
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); !slices.Equal(f.AnamFacts, []string{"bblog:one/1", "bblog:one/2"}) || !f.Declared {
		t.Errorf("%+v", f)
	}
	if f := file(t, r, "blackbox/btfl_002.bbl"); !strings.Contains(f.Anam.Reason, "other bytes") {
		t.Errorf("%+v", f.Anam)
	}
	// An undeclared log is hashed, so its cache entry is found. A superseded fact
	// that names its bytes does not count.
	if f := file(t, r, "blackbox/btfl_003.bbl"); f.Declared || f.SHA256 != sum("third log, not in the manifest") || len(f.AnamFacts) != 0 {
		t.Errorf("%+v", f)
	}
	if f := file(t, r, "RadioLogs/broken.csv"); f.Extracted.Reason == "" || f.Extracted.RetryMayHelp {
		t.Errorf("%+v", f.Extracted)
	}
	// A radio log matches by its bytes wherever the fact says it lives.
	if f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv"); !slices.Equal(f.AnamFacts, []string{"txlog:one"}) {
		t.Errorf("%+v", f)
	}
	// A video with no known digest is matched by path, and says so.
	if f := file(t, r, "video/VID00003.mov"); f.SHA256 != "" || !strings.Contains(f.Anam.Reason, "by path") {
		t.Errorf("%+v", f)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.Reason != errNoAligner.Error() {
		t.Errorf("%+v", f.Aligned)
	}
	if r.Summary[ColExtracted][Yes] != 4 || r.Summary[ColExtracted][Failed] != 1 || r.Summary[ColAnam][Yes] != 4 {
		t.Errorf("%+v", r.Summary)
	}
	// The report is one JSON document with the contract's names.
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"schema":"workbench.status/2"`, `"anam_session":"` + sid + `"`, `"on_anam":{"state":"yes"}`, `"session_on_anam":true`, `"digest_declared":false`} {
		if !bytes.Contains(raw, []byte(field)) {
			t.Errorf("no %s in %s", field, raw)
		}
	}
}

func TestStatusWithAnamDownStillAnswers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.anam.srv.Close()
	r := w.status(Options{Deadline: 5 * time.Second})
	if r.ExitCode() != 3 || r.OK || r.Error != "" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if r.Anam.State != Unknown || !strings.Contains(r.Anam.Reason, "not answering") || r.Anam.W != nil {
		t.Fatalf("%+v", r.Anam)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Anam.State != Unknown || f.Extracted.State != Yes {
		t.Fatalf("%+v", f)
	}
	if f := file(t, r, "photos/IMG_0001.jpg"); f.Anam.State != NotApplicable {
		t.Fatalf("%+v", f)
	}
}

func TestStatusWithTokenRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.anam.mu.Lock()
	w.anam.refuse = true
	w.anam.mu.Unlock()
	r := w.status(Options{})
	if r.ExitCode() != 3 || r.Anam.State != Unknown || !strings.Contains(r.Anam.Reason, "refused the token") || strings.Contains(r.Anam.Reason, token) {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Anam)
	}
}

// A 503 whose body echoes the request never puts the token in the report.
func TestStatusNeverPrintsAnEchoedToken(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.anam.mu.Lock()
	w.anam.echo = true
	w.anam.mu.Unlock()
	r := w.status(Options{})
	if r.ExitCode() != 3 || r.Anam.State != Unknown || !strings.Contains(r.Anam.Reason, "HTTP 503") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Anam)
	}
	var text strings.Builder
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text.String(), string(doc)} {
		if strings.Contains(out, token) {
			t.Fatal("the report holds the token")
		}
	}
}

func TestStatusWithoutACache(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	r := w.status(Options{})
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != No || !strings.Contains(f.Extracted.Reason, "extract has not run") {
		t.Fatalf("%+v", f.Extracted)
	}
	if _, err := os.Stat(w.cfg.CacheDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status made the cache", err)
	}
}

// A manifest whose output was deleted is not extracted: extract would derive
// it again, so status must not say yes.
func TestStatusChecksTheCachedOutput(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	key := extract.KeyFor(extract.RadioJob, sum(radio), "")
	dir, err := key.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.cfg.CacheDir, dir, "output")); err != nil {
		t.Fatal(err)
	}
	r := w.status(Options{})
	if f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv"); f.Extracted.State != No || !strings.Contains(f.Extracted.Reason, "damaged") || !f.Extracted.RetryMayHelp {
		t.Fatalf("%+v", f.Extracted)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != Yes {
		t.Fatalf("%+v", f.Extracted)
	}
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

// A manifest the cache cannot read leaves the log unknown, and status says a
// dependency failed: exit 3, not ok.
func TestStatusWithAnUnreadableManifest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	dir, err := extract.KeyFor(extract.RadioJob, sum(radio), "").Path()
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(w.cfg.CacheDir, dir, "manifest.json")
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manifest, 0o700); err != nil {
		t.Fatal(err)
	}
	r := w.status(Options{})
	if f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv"); f.Extracted.State != Unknown || !strings.HasPrefix(f.Extracted.Reason, "cache: ") {
		t.Fatalf("%+v", f.Extracted)
	}
	if r.ExitCode() != 3 || r.OK {
		t.Fatalf("exit %d, ok %v", r.ExitCode(), r.OK)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != Yes || f.Anam.State != Yes {
		t.Fatalf("%+v", f)
	}
}

// An output the cache cannot open leaves the log unknown and exits 3: status
// must not say "no" and exit 0 when only the disk failed.
func TestStatusWithAnUnreadableOutput(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens every file")
	}
	w := newWorld(t)
	w.extract()
	w.hold()
	dir, err := extract.KeyFor(extract.RadioJob, sum(radio), "").Path()
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(w.cfg.CacheDir, dir, "output")
	if err := os.Chmod(output, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(output, 0o600) })
	r := w.status(Options{})
	if f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv"); f.Extracted.State != Unknown || !strings.Contains(f.Extracted.Reason, "permission denied") {
		t.Fatalf("%+v", f.Extracted)
	}
	if r.ExitCode() != 3 || r.OK {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

// An entry an older version wrote has no output digest: status says so and
// how to rebuild it, and keeps "damaged" for an output that does not match.
func TestStatusNamesAnOlderCacheEntry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	dir, err := extract.KeyFor(extract.RadioJob, sum(radio), "").Path()
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(w.cfg.CacheDir, dir, "manifest.json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "output_bytes")
	delete(m, "output_sha256")
	if data, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r := w.status(Options{})
	f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv")
	if f.Extracted.State != No || f.Extracted.Reason != "older cache entry has no output digest; run extract to rebuild" || !f.Extracted.RetryMayHelp {
		t.Fatalf("%+v", f.Extracted)
	}
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

// An empty cache directory is an empty cache, and status leaves it as it was:
// it writes no marker, so looking never claims a directory for cache prune.
func TestStatusLeavesAnEmptyCacheAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.MkdirAll(w.cfg.CacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := w.status(Options{})
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != No {
		t.Fatalf("%+v", f.Extracted)
	}
	entries, err := os.ReadDir(w.cfg.CacheDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("status changed the cache directory: %v %v", entries, err)
	}
}

func TestStatusWithoutTheDecoder(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	w.cfg.BlackboxDecode = filepath.Join(t.TempDir(), "no-such-decoder")
	r := w.status(Options{})
	if r.ExitCode() != 3 {
		t.Fatalf("exit %d", r.ExitCode())
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != Unknown || !strings.Contains(f.Extracted.Reason, "blackbox_decode is not available") {
		t.Fatalf("%+v", f.Extracted)
	}
	// A radio log's key needs no decoder.
	if f := file(t, r, "RadioLogs/Model-2026-01-02-100000.csv"); f.Extracted.State != Yes {
		t.Fatalf("%+v", f.Extracted)
	}
}

func TestStatusOfAnUnknownSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := Run(context.Background(), w.cfg, "2026-01-03-nowhere", Options{Version: "test"})
	if r.ExitCode() != 2 || r.OK || r.Error == "" || len(r.Files) != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	missing := w.cfg
	missing.DataRoot = filepath.Join(t.TempDir(), "unmounted")
	if r := Run(context.Background(), missing, name, Options{Version: "test"}); r.ExitCode() != 3 || !strings.Contains(r.Error, "data root") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// A data root that is a regular file is the machine's setting gone wrong, as one
// that is not there is, and is a dependency.
func TestStatusOnADataRootThatIsAFileIsADependency(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := w.cfg
	file.DataRoot = filepath.Join(t.TempDir(), "root-file")
	write(t, file.DataRoot, "not a directory")
	r := Run(context.Background(), file, name, Options{Version: "test"})
	if r.ExitCode() != 3 || r.OK || !strings.Contains(r.Error, "data root") || !strings.Contains(r.Error, "not a directory") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// A folder the filesystem fails to read after the data root answered is a
// dependency down, exit 3, and not a usage error.
func TestStatusOfAnUnreadableFolderIsExit3(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	w := newWorld(t)
	locked := filepath.Join(w.root, filepath.FromSlash(evdir), "blackbox")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	r := Run(context.Background(), w.cfg, name, Options{Version: "test"})
	if r.ExitCode() != 3 || r.OK || !strings.Contains(r.Error, "permission denied") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// hung, when set, is a channel the data-root stat waits on, as it would on a
// dead mount. The hook is set once, in init, so no test writes a variable an
// abandoned goroutine may still read.
var hung atomic.Pointer[chan struct{}]

func init() {
	statRoot = func(path string) (os.FileInfo, error) {
		if ch := hung.Load(); ch != nil {
			<-*ch
		}
		return os.Stat(path)
	}
}

// This test makes the data root hang for the whole package, so it is not parallel.
func TestStatusOnAHungDataRootIsNotAnswering(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	hung.Store(&release)
	t.Cleanup(func() { hung.Store(nil); close(release) })
	start := time.Now()
	r := w.status(Options{Deadline: 200 * time.Millisecond})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("status waited %s on a hung data root", took)
	}
	if r.ExitCode() != 3 || !strings.Contains(r.Error, "data root not answering") {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// A caller that stops waiting is not kept by a hung data root for the whole
// deadline. This test makes the data root hang for the whole package, so it is not
// parallel.
func TestStatusOnAHungDataRootStopsWhenTheCallerDoes(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	hung.Store(&release)
	t.Cleanup(func() { hung.Store(nil); close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := Run(ctx, w.cfg, name, Options{Version: "test", Deadline: 5 * time.Second})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("status waited %s on a hung data root after its caller gave up", took)
	}
	if r.ExitCode() != 3 || !strings.Contains(r.Error, context.DeadlineExceeded.Error()) {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// blockedCaches holds the cache directories whose open blocks, as it would on
// a dead disk, each with the channel that releases it. The hook is set once,
// in init, and blocks only the paths a test names, so the tests stay parallel.
var blockedCaches sync.Map // path -> chan struct{}

func init() {
	open := openCache
	openCache = func(path string) (*jobs.Reader, error) {
		if ch, ok := blockedCaches.Load(path); ok {
			<-ch.(chan struct{})
		}
		return open(path)
	}
}

// A cache that never answers is abandoned at the deadline: the Anam column is
// still filled, the extracted column says why it is unknown, and status exits 3.
func TestStatusWithABlockedCacheRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	release := make(chan struct{})
	blockedCaches.Store(w.cfg.CacheDir, release)
	t.Cleanup(func() { close(release) }) // let the abandoned read finish
	begin := time.Now()
	r := w.status(Options{Deadline: time.Second})
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("status waited %s on a blocked cache", took)
	}
	if r.ExitCode() != 3 || r.OK || r.Error != "" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	f := file(t, r, "blackbox/btfl_001.bbl")
	if f.Extracted.State != Unknown || !strings.Contains(f.Extracted.Reason, "cache not answering") {
		t.Fatalf("%+v", f.Extracted)
	}
	if f.Anam.State != Yes || r.Anam.State != "answering" {
		t.Fatalf("%+v %+v", f.Anam, r.Anam)
	}
	if f := file(t, r, "video/VID00002.mov"); f.Extracted.State != NotApplicable || f.Anam.State != Yes {
		t.Fatalf("%+v", f)
	}
}

// A token file that never opens, here a named pipe with no writer, as a file
// on a stalled mount would, is abandoned at the deadline: the extracted column
// is still filled, Anam is unknown, and status exits 3.
func TestStatusWithABlockedTokenRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	pipe := filepath.Join(t.TempDir(), "reader.token")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	t.Cleanup(func() { // a writer lets the abandoned open return
		if f, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	w.cfg.TokenFile = pipe
	c, err := anam.New(w.cfg.AnamURL, pipe, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	begin := time.Now()
	r := w.status(Options{Deadline: time.Second, Anam: anam.NewReader(c)})
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("status waited %s on a blocked token file", took)
	}
	if r.ExitCode() != 3 || r.OK || r.Error != "" {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
	if r.Anam.State != Unknown || !strings.Contains(r.Anam.Reason, "anam not answering") {
		t.Fatalf("%+v", r.Anam)
	}
	f := file(t, r, "blackbox/btfl_001.bbl")
	if f.Anam.State != Unknown || f.Extracted.State != Yes {
		t.Fatalf("%+v", f)
	}
	if f := file(t, r, "RadioLogs/broken.csv"); f.Extracted.State != Failed {
		t.Fatalf("%+v", f.Extracted)
	}
}

// aligner is a stand-in for align, through the interface status defines.
type aligner struct {
	marks map[string]Mark
	err   error
	block chan struct{} // when set, Aligned waits on it and ignores its context
	// ask, when set, is called with the decoder status hands over.
	ask func(context.Context, Decoder)
}

func (a aligner) Aligned(ctx context.Context, _ string, decoder Decoder) (map[string]Mark, error) {
	if a.block != nil {
		<-a.block
	}
	if a.ask != nil {
		a.ask(ctx, decoder)
	}
	return a.marks, a.err
}

func TestStatusUsesTheAligner(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	r := w.status(Options{Align: aligner{marks: map[string]Mark{
		evdir + "blackbox/btfl_001.bbl": {State: Yes, Reason: "throttle-fit, high confidence"},
		evdir + "blackbox/btfl_002.bbl": {State: No, Reason: "log 1: no armed radio log pairs with it"},
		evdir + "blackbox/btfl_003.bbl": {State: No, Reason: "no cached traces; run `workbench extract` on the session first", RetryMayHelp: true}}}})
	// Only a blackbox log is asked about. The radio log is the reference clock,
	// and video is not placed yet, and each says so.
	for rel, want := range map[string]string{"blackbox/btfl_001.bbl": Yes, "blackbox/btfl_002.bbl": No, "blackbox/btfl_003.bbl": No,
		"video/VID00002.mov": NotApplicable, "RadioLogs/Model-2026-01-02-100000.csv": NotApplicable, "RadioLogs/broken.csv": NotApplicable, "photos/IMG_0001.jpg": NotApplicable} {
		if got := file(t, r, rel).Aligned.State; got != want {
			t.Errorf("%s: %s, want %s", rel, got, want)
		}
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.Reason != "throttle-fit, high confidence" {
		t.Errorf("%+v", f.Aligned)
	}
	for rel, want := range map[string]string{"RadioLogs/Model-2026-01-02-100000.csv": "reference clock", "video/VID00002.mov": "rung 3.2", "photos/IMG_0001.jpg": ""} {
		if got := file(t, r, rel).Aligned.Reason; !strings.Contains(got, want) || (want == "" && got != "") {
			t.Errorf("%s: reason %q, want one with %q", rel, got, want)
		}
	}
	// A log that is not aligned is an answer, not a failed dependency.
	if r.ExitCode() != 0 {
		t.Errorf("exit %d", r.ExitCode())
	}
	r = w.status(Options{Align: aligner{err: errors.New("traces unreadable")}})
	// A whole-aligner error leaves every blackbox log unknown, which is a
	// dependency that failed: exit 3 and not ok, though the rest of the report
	// is whole.
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.State != Unknown || f.Aligned.Reason != "align: traces unreadable" || r.ExitCode() != 3 || r.OK || f.Extracted.State != No {
		t.Fatalf("exit %d ok %v: %+v", r.ExitCode(), r.OK, f)
	}
	// An aligner that never answers is abandoned, and is a dependency down.
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	r = w.status(Options{Deadline: 500 * time.Millisecond, Align: aligner{block: block}})
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.State != Unknown || !strings.Contains(f.Aligned.Reason, "align not answering") || r.ExitCode() != 3 || f.Anam.State != Yes {
		t.Fatalf("exit %d: %+v", r.ExitCode(), f)
	}
}

// A log the aligner says nothing of was not looked at, as one that went between
// status's read of the folder and align's: it is unknown and a dependency, not
// a "no".
func TestStatusDoesNotTurnAMissingAnswerIntoANo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	r := w.status(Options{Align: aligner{marks: map[string]Mark{
		evdir + "blackbox/btfl_001.bbl": {State: Yes}, evdir + "blackbox/btfl_002.bbl": {State: Yes}}}})
	if f := file(t, r, "blackbox/btfl_003.bbl"); f.Aligned.State != Unknown || !strings.Contains(f.Aligned.Reason, "did not report") || r.ExitCode() != 3 || r.OK {
		t.Fatalf("exit %d ok %v: %+v", r.ExitCode(), r.OK, f.Aligned)
	}
}

// An error from the aligner as a whole is a failed dependency even when the
// session has no blackbox log to mark unknown, such as one of video alone.
func TestStatusExitsWith3ForAnAlignerErrorWithNoBlackboxRows(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	ev := filepath.Join(w.root, filepath.FromSlash(evdir))
	for _, dir := range []string{"blackbox", "RadioLogs"} {
		if err := os.RemoveAll(filepath.Join(ev, dir)); err != nil {
			t.Fatal(err)
		}
	}
	r := w.status(Options{Align: aligner{err: errors.New("session.yaml is not valid")}})
	for _, f := range r.Files {
		if f.Kind == KindBlackbox {
			t.Fatalf("a blackbox row is left: %+v", f)
		}
	}
	if r.ExitCode() != 3 || r.OK {
		t.Fatalf("exit %d ok %v: %+v", r.ExitCode(), r.OK, r.Files)
	}
}

// An aligner that could not tell, for a log or altogether, says a dependency
// it needs is down, and status exits 3 with the rest of the report whole.
func TestStatusExitsWith3WhenTheAlignerCouldNotTell(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	r := w.status(Options{Align: aligner{marks: map[string]Mark{
		evdir + "blackbox/btfl_001.bbl": {State: Unknown, Reason: "blackbox_decode is not available"},
		evdir + "blackbox/btfl_002.bbl": {State: Yes}}}})
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.State != Unknown || r.ExitCode() != 3 || r.OK || f.Anam.State != Yes {
		t.Fatalf("exit %d: %+v", r.ExitCode(), f)
	}
	r = w.status(Options{Align: aligner{err: fmt.Errorf("the cache: %w", ErrDependency)}})
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Aligned.State != Unknown || !strings.Contains(f.Aligned.Reason, "the cache") || r.ExitCode() != 3 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), f.Aligned)
	}
}

// Status starts blackbox_decode --help once, whoever asks: the cache read and
// the aligner share the answer, so aligning adds no tool of its own.
func TestStatusAsksTheDecoderOnceForEveryRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hold()
	real := w.cfg.BlackboxDecode
	counted := filepath.Join(t.TempDir(), "counted_decode")
	count := filepath.Join(t.TempDir(), "starts")
	write(t, counted, "#!/bin/sh\necho started >> '"+count+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(counted, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakedecoder.Warm(counted, "--help"); err != nil {
		t.Fatal(err)
	}
	// The decoder's version is part of a cache key, so extract runs with the
	// counting script too, and the count starts again after it.
	w.cfg.BlackboxDecode = counted
	_, want, err := blackbox.Version(t.Context(), counted)
	if err != nil {
		t.Fatal(err)
	}
	w.extract()
	if err := os.Remove(count); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	var errs []error
	r := w.status(Options{Align: aligner{ask: func(ctx context.Context, decoder Decoder) {
		v, err := decoder(ctx)
		mu.Lock()
		defer mu.Unlock()
		got, errs = append(got, v), append(errs, err)
	}}})
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != Yes {
		t.Fatalf("%+v", f.Extracted)
	}
	// The aligner got the decoder's real version, and no error.
	if len(got) != 1 || errs[0] != nil || got[0] != want {
		t.Fatalf("the aligner got %q and %v, want %q", got, errs, want)
	}
	starts, err := os.ReadFile(count) //nolint:gosec,nolintlint // a test's own file
	if err != nil || strings.Count(string(starts), "started") != 1 {
		t.Fatalf("the decoder was started %d times: %q %v", strings.Count(string(starts), "started"), starts, err)
	}
}

// The probe is owned by the status run: a decoder that hangs is killed, group
// and all, before Run returns, and does not outlive it.
func TestStatusKillsAHungDecoderProbeBeforeItReturns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	pidFile := filepath.Join(t.TempDir(), "pid")
	hang := filepath.Join(t.TempDir(), "hung_decode")
	write(t, hang, "#!/bin/sh\n[ \"$1\" = --warm ] && exit 0\necho $$ > '"+pidFile+"'\nexec sleep 60\n")
	if err := os.Chmod(hang, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakedecoder.Warm(hang, "--warm"); err != nil {
		t.Fatal(err)
	}
	w.cfg.BlackboxDecode = hang
	r := w.status(Options{Deadline: 2 * time.Second, Align: aligner{ask: func(ctx context.Context, decoder Decoder) { _, _ = decoder(ctx) }}})
	raw, err := os.ReadFile(pidFile) //nolint:gosec,nolintlint // a test's own file
	if err != nil {
		t.Fatalf("the probe never started: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		t.Fatalf("the hung probe %d was still there when status returned: %v", pid, err)
	}
	if f := file(t, r, "blackbox/btfl_001.bbl"); f.Extracted.State != Unknown || r.ExitCode() != 3 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), f.Extracted)
	}
}

func TestStatusText(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.extract()
	w.hold()
	var b strings.Builder
	if err := w.status(Options{}).WriteText(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"session " + name + "\n",
		"anam: answering at W 7, holds " + sid + "\n",
		"9 files\n",
		"  extracted: 4 yes, 1 failed, 4 n/a\n",
		"  aligned:   3 unknown, 6 n/a\n",
		"blackbox/btfl_001.bbl ",
		"aligned unknown (blackbox/btfl_001.bbl, blackbox/btfl_002.bbl, blackbox/btfl_003.bbl): no aligner",
		"aligned n/a (video/VID00002.mov, video/VID00003.mov): align places blackbox logs; video is placed by rung 3.2",
		"aligned n/a (RadioLogs/Model-2026-01-02-100000.csv, RadioLogs/broken.csv): the radio log is the reference clock the others are placed on",
		"extracted failed (RadioLogs/broken.csv): not an EdgeTX radio log",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, evdir) {
		t.Errorf("rows carry the evidence prefix:\n%s", out)
	}

	b.Reset()
	if err := (Report{Session: "x", Error: "data root not answering"}).WriteText(&b); err != nil || b.String() != "session x\nerror: data root not answering\n" {
		t.Fatalf("%q %v", b.String(), err)
	}
}

// A recording is shown from the cache like any log, and a recording with no
// digest in a manifest is not read by status: its key is the digest of a
// gigabyte.
func TestStatusShowsARecordingsExtractedColumnFromTheCache(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	spec := audiotest.Spec{Seconds: 1.2, Noise: 1e-4, Seed: 2, Date: "2026-01-02"}
	raw := spec.Bytes()
	audio := filepath.Join(w.root, evdir, "audio")
	write(t, filepath.Join(audio, "261212_001.WAV"), string(raw))
	write(t, filepath.Join(audio, "SHA256SUMS"), sum(string(raw))+"  261212_001.WAV\n")
	write(t, filepath.Join(audio, "261206_001.WAV"), string(raw)+"x")
	write(t, filepath.Join(audio, "notes.txt"), "not a recording")
	w.hold()
	// Before extract the declared recording is simply not extracted.
	before := w.status(Options{})
	if f := file(t, before, "audio/261212_001.WAV"); f.Kind != KindAudio || f.Extracted.State != No || !f.Declared || f.SHA256 != sum(string(raw)) {
		t.Fatalf("%+v", f)
	}
	r := extract.Run(context.Background(), w.cfg, name, extract.Options{Version: "test"})
	for _, res := range r.Results {
		if res.Job == extract.AudioJob && res.Status != extract.StatusOK {
			t.Fatalf("%+v", res)
		}
	}
	after := w.status(Options{})
	declared := file(t, after, "audio/261212_001.WAV")
	if declared.Extracted.State != Yes || declared.Aligned.State != NotApplicable || declared.Anam.State != No {
		t.Fatalf("%+v", declared)
	}
	// The recording with no digest is unknown, with the reason, and its bytes are not
	// read for it. That is an answer and not a dependency that failed.
	undeclared := file(t, after, "audio/261206_001.WAV")
	if undeclared.Extracted.State != Unknown || !strings.Contains(undeclared.Extracted.Reason, "SHA256SUMS") || undeclared.SHA256 != "" || undeclared.Declared {
		t.Fatalf("%+v", undeclared)
	}
	if after.ExitCode() != before.ExitCode() {
		t.Fatalf("a recording with no digest changed the exit code from %d to %d", before.ExitCode(), after.ExitCode())
	}
	if f := file(t, after, "audio/notes.txt"); f.Extracted.State != NotApplicable {
		t.Fatalf("%+v", f)
	}
}
