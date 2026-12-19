//go:build darwin || linux

package doctor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

const token = "invented-reader-token-not-real-0123"

// machine is a whole set of dependencies on this machine: a data root, an
// invented Anam, a token, tools and a cache. Every setting is passed as a flag,
// so the developer's environment cannot change a test.
type machine struct {
	t     *testing.T
	dir   string
	flags map[string]string
	anam  *invented
}

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

// script writes an executable shell script, runs it once so the system's
// check of a new executable is not inside a test's deadline, and returns its
// path.
func script(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	write(t, path, "#!/bin/sh\n"+body, 0o700)
	if err := fakedecoder.Warm(path, "-version"); err != nil {
		t.Fatal(err)
	}
	return path
}

// tools is a directory of tool scripts every test shares, made in TestMain:
// ffmpeg and ffprobe that say their versions, and hung, a tool that never
// answers. Each is run once there, so no test pays for its first run.
var tools string

// hungTool starts a child, writes "<pgid> <child pid>" to started beside the
// path it was run by, and waits. A test runs it through a symlink in its own
// directory, so the one script serves every test. With --warm it exits.
const hungTool = `[ "$1" = --warm ] && exit 0
here=$(dirname "$0")
sleep 600 &
echo "$(ps -o pgid= -p $$) $!" > "$here/started.tmp"
mv "$here/started.tmp" "$here/started"
wait
`

func TestMain(m *testing.M) {
	os.Exit(withTools(m))
}

func withTools(m *testing.M) int {
	dir, err := os.MkdirTemp("", "doctor-tools-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for name, body := range map[string]string{
		"ffmpeg":  "echo 'ffmpeg version 9.9-test Copyright (c) the test'\necho 'built with sh'\n",
		"ffprobe": "echo 'ffprobe version 9.9-test Copyright (c) the test'\n",
		"hung":    hungTool,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec,nolintlint // A test script must be executable.
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := fakedecoder.Warm(path, "--warm"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	tools = dir
	return fakedecoder.Main(m)
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{t: t, dir: t.TempDir(), anam: newInvented(t)}
	root := filepath.Join(m.dir, "data")
	for _, s := range []string{"2026-01-02-one", "2026-01-03-two", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(root, "flights", s), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tokenFile := filepath.Join(m.dir, "secrets", "reader.token")
	write(t, tokenFile, token+"\n", 0o600)
	m.flags = map[string]string{
		"data_root": root, "anam_url": m.anam.srv.URL, "token_file": tokenFile,
		"cache_dir": filepath.Join(m.dir, "cache"), "listen_address": "127.0.0.1:8810",
		"ffmpeg":          filepath.Join(tools, "ffmpeg"),
		"ffprobe":         filepath.Join(tools, "ffprobe"),
		"blackbox_decode": fakedecoder.New(t, fakedecoder.Options{}),
	}
	return m
}

func (m *machine) run(opt Options) Report {
	m.t.Helper()
	path := filepath.Join(m.dir, "config.yaml")
	write(m.t, path, "{}\n", 0o600)
	opt.Version = "test"
	// The tools are run once before the tests, so none pays the system's first
	// check here. The deadline is still generous unless a test sets one, since
	// a parallel run on a loaded machine is slow to start any process.
	if opt.Deadline == 0 {
		opt.Deadline = 30 * time.Second
	}
	if opt.MinFree == 0 {
		opt.MinFree = 1
	}
	return Run(context.Background(), path, m.flags, opt)
}

func check(t *testing.T, r Report, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", name, r.Checks)
	return Check{}
}

// invented is a small Anam: /healthz and /v1/status.
type invented struct {
	srv *httptest.Server

	mu     sync.Mutex
	status map[string]any
	refuse bool
	hang   bool // every call waits until the caller gives up
	echo   bool // every /v1 call is a 503 whose body echoes the Authorization header
	// reflect names /v1/status fields that echo the token sent.
	reflect []string
	token   string // the token the daemon accepts
}

func newInvented(t *testing.T) *invented {
	t.Helper()
	a := &invented{token: token, status: map[string]any{"version": "v0.1-test", "subject": Subject, "person": Subject, "w": 42}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		hang := a.hang
		a.mu.Unlock()
		if hang {
			<-r.Context().Done()
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		switch {
		case r.URL.Path == "/healthz":
			_, _ = w.Write([]byte("ready\n"))
		case a.echo:
			echo := r.Header.Get("Authorization")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "proxy saw " + echo, "code": echo})
		case a.refuse || r.Header.Get("Authorization") != "Bearer "+a.token:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		case r.URL.Path == "/v1/status":
			answer := map[string]any{}
			for k, v := range a.status {
				answer[k] = v
			}
			for _, field := range a.reflect {
				answer[field] = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *invented) set(f func(a *invented)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(a)
}

func TestDoctorAllPass(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	r := m.run(Options{})
	if r.ExitCode() != 0 || !r.OK || r.Schema != ReportSchema {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Checks)
	}
	var names []string
	for _, c := range r.Checks {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, " "); got != "config data_root token_file anam ffmpeg ffprobe blackbox_decode cache_dir cache_space heavy_slot" {
		t.Fatal(got)
	}
	if c := check(t, r, "data_root"); !strings.HasSuffix(c.Detail, "reachable, 2 session folders") {
		t.Fatal(c)
	}
	if c := check(t, r, "anam"); c.Version != "v0.1-test" || c.Detail != "answering, subject matt-fpv, W 42, daemon v0.1-test" {
		t.Fatal(c)
	}
	if c := check(t, r, "ffmpeg"); c.Version != "9.9-test" || !strings.HasPrefix(c.Detail, "9.9-test at ") || !strings.HasSuffix(c.Detail, "/ffmpeg") {
		t.Fatal(c)
	}
	if c := check(t, r, "ffprobe"); c.Version != "9.9-test" {
		t.Fatal(c)
	}
	if c := check(t, r, "blackbox_decode"); !strings.HasPrefix(c.Version, "built Jan  1 2026 00:00:00, sha256:") {
		t.Fatal(c)
	}
	if c := check(t, r, "token_file"); !strings.HasSuffix(c.Detail, "reader.token present") {
		t.Fatal(c)
	}
	if c := check(t, r, "cache_space"); !strings.HasSuffix(c.Detail, "free") {
		t.Fatal(c)
	}
	if c := check(t, r, "heavy_slot"); c.Detail != "not wedged" {
		t.Fatal(c)
	}
	// Doctor proves the cache is writable and leaves it empty: it does not claim
	// the directory for cache prune by writing the marker.
	if entries, err := os.ReadDir(m.flags["cache_dir"]); err != nil || len(entries) != 0 {
		t.Fatalf("doctor left %v in the cache: %v", entries, err)
	}
	var b strings.Builder
	if err := r.Write(&b, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "PASS  anam             answering, subject matt-fpv") {
		t.Fatal(b.String())
	}
	b.Reset()
	if err := r.Write(&b, true); err != nil || !strings.Contains(b.String(), `"schema":"workbench.doctor/1"`) {
		t.Fatal(b.String(), err)
	}
}

func TestDoctorTokenRefusedAfterAHealthyDaemon(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.anam.set(func(a *invented) { a.refuse = true })
	r := m.run(Options{})
	if c := check(t, r, "anam"); c.OK || c.Detail != "daemon up, token refused (reader.token)" {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 || r.OK {
		t.Fatal(r.ExitCode())
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), token) {
		t.Fatal("the report holds the token")
	}
}

// A 503 whose body echoes the request never puts the token in the report.
func TestDoctorNeverPrintsAnEchoedToken(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.anam.set(func(a *invented) { a.echo = true })
	r := m.run(Options{})
	if c := check(t, r, "anam"); c.OK || !strings.Contains(c.Detail, "HTTP 503") {
		t.Fatal(c)
	}
	var text, doc strings.Builder
	if err := r.Write(&text, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Write(&doc, true); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text.String(), doc.String()} {
		if strings.Contains(out, token) {
			t.Fatal("the report holds the token")
		}
	}
}

// A /v1/status answer that echoes the request in its subject, person or
// version never puts the token in the report: the subject is printed only when
// it is ours, and the version only in a version's shape.
func TestDoctorNeverPrintsAReflectedStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		fields []string
		ok     bool
		detail string
	}{
		{[]string{"subject"}, false, "daemon up, but its subject is not matt-fpv"},
		{[]string{"subject", "person", "version"}, false, "daemon up, but its subject is not matt-fpv"},
		{[]string{"version"}, true, "answering, subject matt-fpv, W 42, daemon of an unrecognised version"},
	} {
		m := newMachine(t)
		m.anam.set(func(a *invented) {
			a.reflect = tc.fields
			if slices.Contains(tc.fields, "subject") {
				delete(a.status, "person")
			}
		})
		r := m.run(Options{})
		c := check(t, r, "anam")
		version := "v0.1-test"
		if slices.Contains(tc.fields, "version") {
			version = ""
		}
		if c.OK != tc.ok || c.Detail != tc.detail || c.Version != version {
			t.Errorf("%v: %+v", tc.fields, c)
		}
		var text, doc strings.Builder
		if err := r.Write(&text, false); err != nil {
			t.Fatal(err)
		}
		if err := r.Write(&doc, true); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text.String()+doc.String(), token) {
			t.Errorf("%v: the report holds the token", tc.fields)
		}
	}
	// A version in its shape is printed.
	if v := daemonVersion("v0.840-1cfaf62"); v != "v0.840-1cfaf62" {
		t.Fatal(v)
	}
	for _, bad := range []string{"", "Bearer abc", "v", "v0", "0.840", "v0.840 1cfaf62", "v1." + strings.Repeat("a", 22), "v1.2" + strings.Repeat("a", 29)} {
		if v := daemonVersion(bad); v != "" {
			t.Errorf("%q passed as %q", bad, v)
		}
	}
}

// A token echoed as the version is never printed: a 64-digit hex token fails
// the version's shape, and a short token that has a version's shape is caught
// by comparing it with the token file.
func TestDoctorNeverPrintsATokenAsTheVersion(t *testing.T) {
	t.Parallel()
	for _, secret := range []string{strings.Repeat("3f", 32), "v1.2-5eaf00dc0ffee"} {
		m := newMachine(t)
		write(t, m.flags["token_file"], secret+"\n", 0o600)
		m.anam.set(func(a *invented) { a.token, a.reflect = secret, []string{"version"} })
		r := m.run(Options{})
		c := check(t, r, "anam")
		if !c.OK || c.Version != "" || c.Detail != "answering, subject matt-fpv, W 42, daemon of an unrecognised version" {
			t.Errorf("%s: %+v", secret, c)
		}
		var text, doc strings.Builder
		if err := r.Write(&text, false); err != nil {
			t.Fatal(err)
		}
		if err := r.Write(&doc, true); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text.String()+doc.String(), secret) {
			t.Errorf("%s: the report holds the token", secret)
		}
	}
}

func TestDoctorTokenMissing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.flags["token_file"] = filepath.Join(m.dir, "secrets", "absent.token")
	r := m.run(Options{})
	if c := check(t, r, "token_file"); c.OK || !strings.HasSuffix(c.Detail, "absent.token missing or unavailable") {
		t.Fatal(c)
	}
	if c := check(t, r, "anam"); c.OK || !strings.HasPrefix(c.Detail, "daemon up, anam token is missing") || !strings.Contains(c.Detail, "absent.token") {
		t.Fatal(c)
	}
}

func TestDoctorChecksTheSubject(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.anam.set(func(a *invented) { a.status["subject"], a.status["person"] = "matt-health", "matt-health" })
	if c := check(t, m.run(Options{}), "anam"); c.OK || c.Detail != "daemon up, but its subject is not matt-fpv" {
		t.Fatal(c)
	}
	// An older daemon names the subject only as the person.
	m.anam.set(func(a *invented) { delete(a.status, "subject"); a.status["person"] = Subject })
	if c := check(t, m.run(Options{}), "anam"); !c.OK {
		t.Fatal(c)
	}
	m.anam.set(func(a *invented) { a.status["person"] = "someone-else" })
	if c := check(t, m.run(Options{}), "anam"); c.OK {
		t.Fatal(c)
	}
}

func TestDoctorAnamDown(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.anam.srv.Close()
	r := m.run(Options{})
	if c := check(t, r, "anam"); c.OK || !strings.Contains(c.Detail, "anam is not answering") {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 || !check(t, r, "data_root").OK {
		t.Fatal(r)
	}
}

func TestDoctorAnamThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.anam.set(func(a *invented) { a.hang = true })
	start := time.Now()
	r := m.run(Options{Deadline: 1500 * time.Millisecond})
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("doctor waited %s", took)
	}
	if c := check(t, r, "anam"); c.OK || c.Detail != "anam not answering after 1.5s" {
		t.Fatal(c)
	}
}

func TestDoctorMissingToolsAndData(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.flags["ffprobe"] = filepath.Join(m.dir, "bin", "ffprobe")
	m.flags["ffmpeg"] = script(t, "ffmpeg", "echo 'usage: something else'\n")
	m.flags["blackbox_decode"] = script(t, "blackbox_decode", "echo 'not the decoder'\n")
	if err := os.RemoveAll(filepath.Join(m.flags["data_root"], "flights")); err != nil {
		t.Fatal(err)
	}
	r := m.run(Options{MinFree: 1 << 62})
	for name, want := range map[string]string{
		"ffprobe":         "no such file",
		"ffmpeg":          "does not say its version",
		"blackbox_decode": "is not blackbox_decode",
		"data_root":       "no flights folder",
		"cache_space":     "below 4.0 EiB",
	} {
		if c := check(t, r, name); c.OK || !strings.Contains(c.Detail, want) {
			t.Errorf("%s: %+v, want %q", name, c, want)
		}
	}
	if r.ExitCode() != 3 {
		t.Fatal(r.ExitCode())
	}
}

// ffmpeg and ffprobe set the wrong way round both fail: each names itself.
func TestDoctorSwappedTools(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.flags["ffmpeg"], m.flags["ffprobe"] = m.flags["ffprobe"], m.flags["ffmpeg"]
	r := m.run(Options{})
	for name, other := range map[string]string{"ffmpeg": "ffprobe", "ffprobe": "ffmpeg"} {
		if c := check(t, r, name); c.OK || !strings.HasSuffix(c.Detail, " is "+other+", not "+name) {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if r.ExitCode() != 3 {
		t.Fatal(r.ExitCode())
	}
}

func TestDoctorConfigThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.flags["job_timeout"] = "soon"
	r := m.run(Options{})
	if r.ExitCode() != 2 || r.Error == "" || len(r.Checks) != 1 || r.Checks[0].OK {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r)
	}
}

// When the data root goes silent while Load proves the cache lies outside it,
// the cache is never touched: its rows are skipped, and Anam and the tools are
// still probed.
func TestDoctorSkipsAnUnprovenCache(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	f := m.flags
	unproven := &config.UnprovenCacheError{
		Dependencies: config.Dependencies{DataRoot: f["data_root"], AnamURL: f["anam_url"], TokenFile: f["token_file"], BlackboxDecode: f["blackbox_decode"], FFmpeg: f["ffmpeg"], FFprobe: f["ffprobe"]},
		Err:          fmt.Errorf("data root %w after 3s", config.ErrNotAnswering),
	}
	r := report(context.Background(), "config.yaml", config.Config{}, unproven, Options{Version: "test", Deadline: 30 * time.Second, MinFree: 1})
	if _, err := os.Stat(f["cache_dir"]); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("doctor touched an unproven cache: %v", err)
	}
	for _, name := range cacheRows {
		if c := check(t, r, name); c.OK || !c.Skipped || !strings.HasPrefix(c.Detail, "unknown, not checked") {
			t.Fatal(c)
		}
	}
	for _, name := range []string{"anam", "ffmpeg", "ffprobe", "blackbox_decode", "token_file", "data_root"} {
		if c := check(t, r, name); !c.OK {
			t.Fatal(c)
		}
	}
	if c := check(t, r, "config"); c.OK || !strings.Contains(c.Detail, "not answering") {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 || r.OK || len(r.Checks) != 10 {
		t.Fatalf("exit %d, %d checks", r.ExitCode(), len(r.Checks))
	}
	var b strings.Builder
	if err := r.Write(&b, false); err != nil || !strings.Contains(b.String(), "SKIP  heavy_slot") {
		t.Fatal(b.String(), err)
	}
}

// A process group that is alive is a wedged slot, as a tool that survived its
// kill would be. The test names its own group, which is alive while it runs.
func TestDoctorReportsAWedgedSlot(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	pgid := syscall.Getpgrp()
	marker := fmt.Sprintf(`{"pid":%d,"pgid":%d,"at":"2026-01-02T10:00:00+11:00"}`, pgid, pgid)
	write(t, filepath.Join(m.flags["cache_dir"], "heavy.wedged"), marker, 0o600)
	r := m.run(Options{})
	if c := check(t, r, "heavy_slot"); c.OK || !strings.Contains(c.Detail, "heavy slot wedged") {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 {
		t.Fatal(r.ExitCode())
	}
}

// A tool that never answers is killed at the deadline with its whole process
// group, and reported, and the other probes still run. The tool starts a child
// and records its group, so the test sees the group gone after doctor returns.
func TestDoctorHungTool(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	dir := t.TempDir()
	m.flags["ffmpeg"] = filepath.Join(dir, "ffmpeg")
	if err := os.Symlink(filepath.Join(tools, "hung"), m.flags["ffmpeg"]); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	r := m.run(Options{Deadline: 2 * time.Second})
	if took := time.Since(begin); took > 6*time.Second {
		t.Fatalf("doctor waited %s on a hung tool", took)
	}
	if c := check(t, r, "ffmpeg"); c.OK || !strings.Contains(c.Detail, "not answering") {
		t.Fatal(c)
	}
	// The probes that start no tool still pass at this short deadline.
	for _, name := range []string{"data_root", "anam", "token_file"} {
		if c := check(t, r, name); !c.OK {
			t.Fatal(c)
		}
	}
	started, err := os.ReadFile(filepath.Join(dir, "started"))
	if err != nil {
		t.Fatalf("the tool did not say it started its child: %v", err)
	}
	var pgid, child int
	if _, err := fmt.Sscan(string(started), &pgid, &child); err != nil || pgid <= 1 || child <= 1 {
		t.Fatalf("%q: %v", started, err)
	}
	// A killed child is reaped by init a moment later; until then it may still
	// count as a member of the group.
	for give := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err := syscall.Kill(-pgid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(give) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			t.Fatalf("the tool's group %d (child %d) outlived doctor: %v", pgid, child, err)
		}
	}
}

// hung holds the directories whose listing blocks, as it would on a dead
// mount, each with the channel that releases it. The hook is set once, in init,
// so no test writes a variable an abandoned goroutine may still read, and it
// blocks only the paths a test names, so the tests stay parallel.
var hung sync.Map // path -> chan struct{}

func init() {
	readDir = func(path string) ([]os.DirEntry, error) {
		if ch, ok := hung.Load(path); ok {
			<-ch.(chan struct{})
		}
		return os.ReadDir(path)
	}
}

// The data root probe is abandoned at the deadline and every other row is
// still there.
func TestDoctorHungDataRootIsNotAnswering(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	release := make(chan struct{})
	hung.Store(filepath.Join(m.flags["data_root"], "flights"), release)
	t.Cleanup(func() { close(release) }) // let the abandoned probe finish
	start := time.Now()
	r := m.run(Options{Deadline: 2 * time.Second})
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("doctor waited %s on a hung data root", took)
	}
	if c := check(t, r, "data_root"); c.OK || c.Detail != "data root "+config.ErrNotAnswering.Error()+" after 2.25s" {
		t.Fatal(c)
	}
	if c := check(t, r, "anam"); !c.OK {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 || len(r.Checks) != 10 {
		t.Fatalf("exit %d, %d checks", r.ExitCode(), len(r.Checks))
	}
}

func TestSize(t *testing.T) {
	t.Parallel()
	for n, want := range map[uint64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 3 << 29: "1.5 GiB", 1 << 62: "4.0 EiB"} {
		if got := size(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

// redirector answers on raw TCP, so it can send what net/http's server would
// refuse: /healthz is ready, and every other request is a 302 whose Location
// holds a control character and the Authorization header the request carried.
func redirector(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				var target, auth string
				for {
					line, err := r.ReadString('\n')
					if err != nil || line == "\r\n" {
						break
					}
					if target == "" {
						target = line
					}
					if v, ok := strings.CutPrefix(line, "Authorization: "); ok {
						auth = strings.TrimSpace(v)
					}
				}
				if strings.Contains(target, "/healthz") {
					_, _ = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\nready\n")
					return
				}
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 302 Found\r\nLocation: http://elsewhere/\x01%s\r\nContent-Length: 0\r\n\r\n", auth)
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// A redirect with a malformed Location that echoes the request never puts
// the token in the report: the row says only that the redirect was unexpected.
func TestDoctorNeverPrintsAnEchoingRedirect(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.flags["anam_url"] = redirector(t)
	r := m.run(Options{})
	if c := check(t, r, "anam"); c.OK || !strings.HasSuffix(c.Detail, "unexpected redirect") {
		t.Fatal(c)
	}
	var text, doc strings.Builder
	if err := r.Write(&text, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Write(&doc, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text.String()+doc.String(), token) {
		t.Fatal("the report holds the token")
	}
}

// Ctrl-C ends doctor at once even when a probe is stuck where no context
// reaches. The rows that did not finish say they were not checked.
func TestDoctorStopsWhenCancelledWhileAProbeHangs(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	release := make(chan struct{})
	hung.Store(filepath.Join(m.flags["data_root"], "flights"), release)
	t.Cleanup(func() { close(release) })
	path := filepath.Join(m.dir, "config.yaml")
	write(t, path, "{}\n", 0o600)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	r := Run(ctx, path, m.flags, Options{Version: "test", Deadline: 20 * time.Second, MinFree: 1})
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("doctor waited %s after it was cancelled", took)
	}
	c := check(t, r, "data_root")
	if c.OK || !strings.Contains(c.Detail, context.Canceled.Error()) {
		t.Fatal(c)
	}
	if r.ExitCode() != 3 || len(r.Checks) != 10 {
		t.Fatalf("exit %d, %d checks", r.ExitCode(), len(r.Checks))
	}
}
