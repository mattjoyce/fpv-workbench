package serve

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// countingQueue counts the requests that reach the worker queue.
type countingQueue struct {
	jobQueue
	calls atomic.Int32
}

func (c *countingQueue) Do(ctx context.Context, j jobs.Job, retry bool) (jobs.Manifest, error) {
	c.calls.Add(1)
	return c.jobQueue.Do(ctx, j, retry)
}

// missRig serves one recording whose remux is a shell script standing in for
// ffmpeg. The script records each run, and waits for a gate file when asked.
type missRig struct {
	srv     *server
	queue   *countingQueue
	store   *jobs.Store
	cache   string
	runs    string
	started string
	gate    string
	clip    string
}

const toolOutput = "invented remux output"

func newMissRig(t *testing.T, clip, digest string, gated bool) *missRig {
	t.Helper()
	dir := t.TempDir()
	root, cache := filepath.Join(dir, "root"), filepath.Join(dir, "cache")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "clip.mov")
	if err := os.WriteFile(source, []byte(clip), 0o600); err != nil {
		t.Fatal(err)
	}
	if digest == "" {
		digest = fmt.Sprintf("%x", sha256.Sum256([]byte(clip)))
	}
	rig := &missRig{cache: cache, runs: filepath.Join(dir, "runs"), started: filepath.Join(dir, "started"), gate: filepath.Join(dir, "gate"), clip: source}
	if !gated {
		if err := os.WriteFile(rig.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(dir, "invented-ffmpeg")
	script := "#!/bin/sh\nfor last; do :; done\necho run >> '" + rig.runs + "'\ntouch '" + rig.started + "'\n" +
		"while [ ! -f '" + rig.gate + "' ]; do sleep 0.02; done\nprintf '%s' '" + toolOutput + "' > \"$last\"\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil { //nolint:gosec,nolintlint // Executable test script in a temporary directory.
		t.Fatal(err)
	}
	store, err := jobs.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: 20 * time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		q.Close()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	snap := fixture(t)
	f := snap.facts[typeRecording][0]
	f.Path, f.SHA256 = "clip.mov", digest
	snap.facts[typeRecording][0] = f
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: Tools{FFmpeg: Tool{Path: tool, Version: "invented-ffmpeg"}}})
	rig.store = store
	rig.queue = &countingQueue{jobQueue: q}
	rig.srv = &server{views: h, store: store, queue: rig.queue, cfg: config.Config{DataRoot: root, CacheDir: cache, JobTimeout: 20 * time.Second}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return rig
}

func (m *missRig) get(span string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/video/cccccccccccc", nil)
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	m.srv.handler().ServeHTTP(w, r)
	return w
}
func (m *missRig) toolRuns(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(m.runs)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "run")
}
func (m *missRig) waitFor(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s never appeared", path)
}

func TestConcurrentMissesAreMadeOnceAndNeverQueuedAgain(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", true)
	var wg sync.WaitGroup
	codes, bodies := make([]int, 3), make([]string, 3)
	ask := func(i int) {
		defer wg.Done()
		w := rig.get("")
		codes[i], bodies[i] = w.Code, w.Body.String()
	}
	wg.Add(1)
	go ask(0)
	rig.waitFor(t, rig.started)
	for i := 1; i < 3; i++ {
		wg.Add(1)
		go ask(i)
	}
	// A request that reached the queue now would wait behind the first, then
	// hash its whole output while holding the heavy slot.
	time.Sleep(300 * time.Millisecond)
	if err := os.WriteFile(rig.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for i := range codes {
		if codes[i] != 200 || bodies[i] != toolOutput {
			t.Fatalf("request %d got %d %q", i, codes[i], bodies[i])
		}
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Fatalf("%d requests reached the queue, want 1", n)
	}
	if n := rig.toolRuns(t); n != 1 {
		t.Fatalf("tool ran %d times", n)
	}
}

func TestCachedReadsNeverReachTheQueue(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	if w := rig.get(""); w.Code != 200 {
		t.Fatalf("miss %d %s", w.Code, w.Body.String())
	}
	before := rig.queue.calls.Load()
	for _, span := range []string{"", "bytes=0-3", "bytes=-4"} {
		if w := rig.get(span); w.Code != 200 && w.Code != 206 {
			t.Fatalf("cached %q %d", span, w.Code)
		}
	}
	if n := rig.queue.calls.Load(); n != before {
		t.Fatalf("cached reads made %d queue calls", n-before)
	}
}

func TestCopiedClipWithWrongDigestIsNeverServed(t *testing.T) {
	t.Parallel()
	// The fact names a digest that the clip on the share does not have.
	rig := newMissRig(t, "invented clip bytes", strings.Repeat("ab", 32), false)
	for range 2 {
		w := rig.get("")
		if w.Code == 200 || w.Code == 206 || strings.Contains(w.Body.String(), toolOutput) {
			t.Fatalf("served %d %q", w.Code, w.Body.String())
		}
	}
	if n := rig.toolRuns(t); n != 0 {
		t.Fatalf("the tool ran %d times on an unverified copy", n)
	}
	key, err := remuxKey(rig.srv.views.value.Load().Snap.facts[typeRecording][0], rig.srv.views.value.Load().Tools)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := rig.store.Lookup(key); err == nil && m.OutputSHA256 != "" {
		t.Fatalf("an output was stored for an unverified clip: %+v", m)
	}
}

func TestScratchDirectoryIsRemovedAfterEachJob(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	if w := rig.get(""); w.Code != 200 {
		t.Fatalf("remux %d", w.Code)
	}
	entries, err := os.ReadDir(filepath.Join(rig.cache, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratch left behind: %v %v", entries, err)
	}
	// A failed job leaves nothing either.
	bad := newMissRig(t, "invented clip bytes", strings.Repeat("cd", 32), false)
	bad.get("")
	entries, err = os.ReadDir(filepath.Join(bad.cache, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratch left after failure: %v %v", entries, err)
	}
}

func TestOutputOfTheWrongSizeIsNotServed(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	if w := rig.get(""); w.Code != 200 {
		t.Fatalf("remux %d", w.Code)
	}
	key, err := remuxKey(rig.srv.views.value.Load().Snap.facts[typeRecording][0], rig.srv.views.value.Load().Tools)
	if err != nil {
		t.Fatal(err)
	}
	path, err := key.Path()
	if err != nil {
		t.Fatal(err)
	}
	// A cut-short copy of the output must be derived again, not streamed.
	out := filepath.Join(rig.cache, path, "output")
	if err := os.WriteFile(out, []byte(toolOutput[:5]), 0o600); err != nil {
		t.Fatal(err)
	}
	w := rig.get("")
	if w.Code != 200 || w.Body.String() != toolOutput {
		t.Fatalf("served %d %q", w.Code, w.Body.String())
	}
}

func TestRemuxOutlivesFirstClient(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", true)
	t.Cleanup(func() { _ = os.WriteFile(rig.gate, nil, 0o600) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		rig.srv.handler().ServeHTTP(first, httptest.NewRequest("GET", "/video/cccccccccccc", nil).WithContext(ctx))
		close(firstDone)
	}()
	rig.waitFor(t, rig.started)
	cancel()
	select {
	case <-firstDone:
		if first.Code != 503 {
			t.Fatalf("cancelled client: %d %s", first.Code, first.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled client kept waiting")
	}
	secondDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { secondDone <- rig.get("") }()
	select {
	case w := <-secondDone:
		t.Fatalf("second request finished before the clip: %d %s", w.Code, w.Body.String())
	case <-time.After(300 * time.Millisecond):
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Errorf("%d queue calls while the first job still runs, want 1", n)
	}
	if err := os.WriteFile(rig.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-secondDone:
		if w.Code != 200 || w.Body.String() != toolOutput {
			t.Fatalf("second client: %d %q", w.Code, w.Body.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("clip did not complete for the second client")
	}
	if n := rig.toolRuns(t); n != 1 {
		t.Fatalf("tool ran %d times, want 1", n)
	}
}

func TestTimedOutMakingKeepsTheRunningJobCoalesced(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", true)
	t.Cleanup(func() { _ = os.WriteFile(rig.gate, nil, 0o600) })
	rig.srv.cfg.JobTimeout = 100 * time.Millisecond
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- rig.get("") }()
	rig.waitFor(t, rig.started)
	select {
	case w := <-first:
		if w.Code != 503 {
			t.Fatalf("first deadline: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not time out")
	}
	// The queue's job still owns its output and is held at the tool gate.
	// A new request must wait on that making, never call Do and later hash
	// the finished output while holding the heavy slot.
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- rig.get("") }()
	select {
	case w := <-second:
		if w.Code != 503 {
			t.Fatalf("second deadline: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("second request did not time out")
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Errorf("running job reached the queue %d times, want 1", n)
	}
	if err := os.WriteFile(rig.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v := rig.srv.views.value.Load()
	key, err := remuxKey(v.Snap.facts[typeRecording][0], v.Tools)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := key.Path()
	if err != nil {
		t.Fatal(err)
	}
	rig.waitFor(t, filepath.Join(rig.cache, entry, "manifest.json"))
	if w := rig.get(""); w.Code != 200 || w.Body.String() != toolOutput {
		t.Fatalf("completed clip: %d %q", w.Code, w.Body.String())
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Fatalf("completed clip queued again: %d calls", n)
	}
}

func TestJoinedRequestServesClipAfterMakingDeadline(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", true)
	t.Cleanup(func() { _ = os.WriteFile(rig.gate, nil, 0o600) })
	rig.srv.cfg.JobTimeout = 400 * time.Millisecond
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- rig.get("") }()
	rig.waitFor(t, rig.started)
	// Join while the first request is waiting, with time left to read the
	// output after the making's own deadline has ended its queue wait.
	time.Sleep(250 * time.Millisecond)
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- rig.get("") }()
	select {
	case w := <-first:
		if w.Code != 503 {
			t.Fatalf("first deadline: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not time out")
	}
	if err := os.WriteFile(rig.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-second:
		if w.Code != 200 || w.Body.String() != toolOutput {
			t.Fatalf("joined request: %d %q, want 200 with the made clip", w.Code, w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("joined request did not finish")
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Fatalf("%d queue calls, want 1", n)
	}
}
