package clip

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/video"
	"golang.org/x/sys/unix"
)

// countingQueue counts the jobs that reach the queue.
type countingQueue struct {
	*jobs.Queue
	calls atomic.Int32
}

func (c *countingQueue) Do(ctx context.Context, j jobs.Job, retry bool) (jobs.Manifest, error) {
	c.calls.Add(1)
	return c.Queue.Do(ctx, j, retry)
}

type rig struct {
	maker Maker
	queue *countingQueue
	root  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	root, cache := filepath.Join(dir, "root"), filepath.Join(dir, "cache")
	if err := os.Mkdir(root, 0o700); err != nil {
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
	cq := &countingQueue{Queue: q}
	return &rig{maker: Maker{Store: store, Queue: cq, DataRoot: root, CacheDir: cache, Timeout: 10 * time.Second, Pause: time.Millisecond}, queue: cq, root: root}
}

// add writes a source file and returns its clip, with its real digest.
func (r *rig) add(t *testing.T, id, name, body string) Clip {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Clip{ID: id, Path: name, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

// upper is a job that makes the clip's bytes upper case, with remux's key.
func upper(version string) Job {
	return Job{
		Key: func(c Clip) (resolver.Key, error) { return RemuxKey(c.SHA256, version) },
		Run: func(_ context.Context, in Staged, out *os.File) error {
			b, err := os.ReadFile(in.Input)
			if err != nil {
				return err
			}
			_, err = io.WriteString(out, strings.ToUpper(string(b)))
			return err
		},
	}
}

func TestRemuxKeyIsTheKeyOfTheEntriesAlreadyInTheCache(t *testing.T) {
	t.Parallel()
	// This path was made by the explorer's own key before the key moved here.
	// If it changes, every remuxed clip on every machine is made again.
	k, err := RemuxKey(strings.Repeat("c", 64), "7.1, sha256:0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.Path()
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1/clip-remux/d15c52f8904246aacacc72e343d928ed81337156881249f687aa1bf4b92b7fea"; p != want {
		t.Fatalf("entry %s, want %s", p, want)
	}
	if _, err := RemuxKey("not a digest", "v"); err == nil {
		t.Fatal("a bad digest made a key")
	}
	if _, err := RemuxKey(strings.Repeat("c", 64), ""); err == nil {
		t.Fatal("a missing tool version made a key")
	}
}

func TestFillMakesThenSkipsWithoutTheShareOrTheQueue(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	clips := []Clip{r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "first"), r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "second")}
	var seen []Result
	results, err := r.maker.Fill(context.Background(), clips, upper("v1"), func(r Result) { seen = append(seen, r) })
	if err != nil || len(results) != 2 || len(seen) != 2 {
		t.Fatalf("%+v %v", results, err)
	}
	for _, res := range results {
		if res.Status != Made {
			t.Fatalf("%+v", res)
		}
	}
	key, err := RemuxKey(clips[0].SHA256, "v1")
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := Open(r.maker.Store, key)
	if err != nil || f == nil {
		t.Fatalf("not in the cache: %v", err)
	}
	b, err := io.ReadAll(f)
	if err != nil || errors.Join(f.Close()) != nil || string(b) != "FIRST" {
		t.Fatalf("output %q %v", b, err)
	}
	// The share is gone, so a second run that read it would fail.
	if err := os.RemoveAll(r.root); err != nil {
		t.Fatal(err)
	}
	calls := r.queue.calls.Load()
	results, err = r.maker.Fill(context.Background(), clips, upper("v1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range results {
		if res.Status != Cached {
			t.Fatalf("second run: %+v", res)
		}
	}
	if r.queue.calls.Load() != calls {
		t.Fatal("a cached clip reached the queue")
	}
	// Another tool version is another entry, so it is made again.
	results, err = r.maker.Fill(context.Background(), clips[:1], upper("v2"), nil)
	if err != nil || len(results) != 1 || results[0].Status != Failed {
		t.Fatalf("a new tool version with no source: %+v %v", results, err)
	}
}

func TestFillReportsAFailureAndGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	good := r.add(t, "rec:aaaaaaaaaaaa", "good.mov", "good")
	liar := r.add(t, "rec:bbbbbbbbbbbb", "liar.mov", "liar")
	liar.SHA256 = strings.Repeat("0", 64)
	missing := Clip{ID: "rec:cccccccccccc", Path: "nowhere.mov", SHA256: strings.Repeat("1", 64)}
	noPath := Clip{ID: "rec:dddddddddddd", SHA256: strings.Repeat("2", 64)}
	badDigest := Clip{ID: "rec:eeeeeeeeeeee", Path: "good.mov", SHA256: "xyz"}
	results, err := r.maker.Fill(context.Background(), []Clip{liar, missing, noPath, badDigest, good}, upper("v1"), nil)
	if err != nil {
		t.Fatalf("a failed clip stopped the run: %v", err)
	}
	want := []Status{Failed, Failed, Failed, Failed, Made}
	for i, res := range results {
		if res.Status != want[i] {
			t.Fatalf("clip %d: %+v", i, res)
		}
		if res.Status == Failed && (res.Reason == "" || strings.Contains(res.Reason, "\n")) {
			t.Fatalf("clip %d reason %q", i, res.Reason)
		}
	}
	if !strings.Contains(results[0].Reason, "digest") {
		t.Fatalf("a wrong digest said %q", results[0].Reason)
	}
	// The wrong digest is remembered as a failure, and says why the next time.
	again, err := r.maker.Fill(context.Background(), []Clip{liar}, upper("v1"), nil)
	if err != nil || again[0].Status != Failed || !strings.Contains(again[0].Reason, "digest") {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestFillStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	clips := []Clip{r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "a"), r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "b")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results, err := r.maker.Fill(ctx, clips, upper("v1"), nil)
	if !errors.Is(err, context.Canceled) || len(results) != 0 {
		t.Fatalf("%+v %v", results, err)
	}
}

func TestMakeWaitsForABusySlotAndMakesAfterIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "wait for me")
	busy, err := os.OpenFile(filepath.Join(r.maker.CacheDir, "heavy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(busy.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	r.maker.BusyRetry = 50 * time.Millisecond
	done := make(chan []Result, 1)
	go func() {
		res, _ := r.maker.Fill(context.Background(), []Clip{c}, upper("v1"), nil)
		done <- res
	}()
	select {
	case <-done:
		t.Fatal("the clip was made while another process held the slot")
	case <-time.After(300 * time.Millisecond):
	}
	if err := unix.Flock(int(busy.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if len(res) != 1 || res[0].Status != Made {
			t.Fatalf("%+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the clip was not made after the slot freed")
	}
}

func TestMakeGivesUpOnABusySlotWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "never")
	busy, err := os.OpenFile(filepath.Join(r.maker.CacheDir, "heavy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	if err := unix.Flock(int(busy.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := r.maker.Make(ctx, c, upper("v1")); !errors.Is(err, ErrSlotWait) {
		t.Fatalf("a busy slot until the deadline: %v", err)
	}
}

func TestRealRemuxMakesAPlayableCopy(t *testing.T) {
	t.Parallel()
	// The synthetic clip is the only media file processed by this test.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	r := newRig(t)
	source := filepath.Join(r.root, "clip.mov")
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=32x32:r=10:d=0.3", "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "0.3", "-c:v", "mpeg4", "-c:a", "pcm_s16le", source)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic clip %s %v", b, err)
	}
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	c := Clip{ID: "rec:aaaaaaaaaaaa", Path: "clip.mov", SHA256: fmt.Sprintf("%x", sha256.Sum256(b))}
	path, version, err := video.Version(context.Background(), ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	results, err := r.maker.Fill(context.Background(), []Clip{c}, Remux(path, version), nil)
	if err != nil || len(results) != 1 || results[0].Status != Made {
		t.Fatalf("%+v %v", results, err)
	}
	key, err := RemuxKey(c.SHA256, version)
	if err != nil {
		t.Fatal(err)
	}
	f, m, err := Open(r.maker.Store, key)
	if err != nil || f == nil {
		t.Fatalf("not cached: %v", err)
	}
	head := make([]byte, 12)
	_, err = io.ReadFull(f, head)
	if err = errors.Join(err, f.Close()); err != nil || string(head[4:8]) != "ftyp" || m.OutputBytes == 0 {
		t.Fatalf("not an mp4: %q %v", head, err)
	}
	// ffmpeg's scratch is gone with the job.
	if entries, _ := os.ReadDir(filepath.Join(r.maker.CacheDir, "tmp")); len(entries) != 0 {
		t.Fatalf("scratch left behind: %v", entries)
	}
}

// stubQueue is a queue whose worker answers every job with err.
type stubQueue struct{ err error }

func (q stubQueue) Do(_ context.Context, j jobs.Job, _ bool) (jobs.Manifest, error) {
	j.Release() // The queue frees a job it will not run, as the real one does.
	return jobs.Manifest{}, q.err
}

func TestFillStopsWhenTheWorkerIsWedgedOrDown(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{jobs.ErrWedged, jobs.ErrDown} {
		r := newRig(t)
		r.maker.Queue = stubQueue{cause}
		clips := []Clip{r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "a"), r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "b")}
		results, err := r.maker.Fill(context.Background(), clips, upper("v1"), nil)
		if !errors.Is(err, ErrUnavailable) || !errors.Is(err, cause) {
			t.Fatalf("%v: %v", cause, err)
		}
		// The first clip is stopped, not failed, and the second is not tried.
		if len(results) != 1 || results[0].Status != Stopped || results[0].Reason == "" {
			t.Fatalf("%v: %+v", cause, results)
		}
	}
}

func TestFillReportsAnInterruptedClipAsStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	clips := []Clip{r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "a"), r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "b")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	job := upper("v1")
	job.Run = func(ctx context.Context, _ Staged, _ *os.File) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	// The command closes its queue when it is interrupted, which stops the job.
	defer context.AfterFunc(ctx, r.queue.Close)()
	go func() { <-started; cancel() }()
	results, err := r.maker.Fill(ctx, clips, job, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if len(results) != 1 || results[0].Status != Stopped || results[0].Reason != "interrupted" {
		t.Fatalf("%+v", results)
	}
}

func TestFillStopsWhenTheShareDoesNotAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	clips := []Clip{r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "a"), r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "b"), r.add(t, "rec:cccccccccccc", "c.mov", "c")}
	hung := make(chan struct{})
	t.Cleanup(func() { close(hung) })
	r.maker.SourceWait = 50 * time.Millisecond
	r.maker.Source = func(root, rel string) (string, error) {
		if rel == "b.mov" {
			<-hung // The share stops answering for the second clip.
		}
		return resolver.Evidence(root, rel)
	}
	r.maker.Pause = time.Millisecond
	start := time.Now()
	results, err := r.maker.Fill(context.Background(), clips, upper("v1"), nil)
	if !errors.Is(err, config.ErrNotAnswering) {
		t.Fatalf("%v", err)
	}
	if len(results) != 2 || results[0].Status != Made || results[1].Status != Stopped || !strings.Contains(results[1].Reason, "not answering") {
		t.Fatalf("the clips after the silent share were tried: %+v", results)
	}
	if got := r.queue.calls.Load(); got != 1 {
		t.Fatalf("%d jobs reached the queue, want only the first clip's", got)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the run waited %s for a silent share", time.Since(start))
	}
}

func TestFillReportsAMissingFileWithoutTheSlot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	gone := Clip{ID: "rec:cccccccccccc", Path: "nowhere.mov", SHA256: strings.Repeat("1", 64)}
	results, err := r.maker.Fill(context.Background(), []Clip{gone}, upper("v1"), nil)
	if err != nil || len(results) != 1 || results[0].Status != Failed || !results[0].Retryable || r.queue.calls.Load() != 0 {
		t.Fatalf("%+v %v, %d queue calls", results, err, r.queue.calls.Load())
	}
}

func TestMakeReturnsATypedFailure(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.add(t, "rec:aaaaaaaaaaaa", "a.mov", "body")
	input := upper("v1")
	input.Run = func(context.Context, Staged, *os.File) error { return errors.New("the tool said no") }
	environment := r.add(t, "rec:bbbbbbbbbbbb", "b.mov", "other")
	env := upper("v1")
	env.Run = func(context.Context, Staged, *os.File) error { return jobs.Transient(errors.New("the disk hiccuped")) }
	var failed *FailedError
	if err := r.maker.Make(context.Background(), c, input); !errors.As(err, &failed) || failed.Retryable() || failed.Error() != "the tool said no" || failed.Manifest.Result != "failed" {
		t.Fatalf("%v", err)
	}
	if err := r.maker.Make(context.Background(), environment, env); !errors.As(err, &failed) || !failed.Retryable() {
		t.Fatalf("%v", err)
	}
	// A failure of the input is cached, and a later read says the same, typed.
	key, err := RemuxKey(c.SHA256, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open(r.maker.Store, key); !errors.As(err, &failed) || failed.Retryable() {
		t.Fatalf("a cached failure: %v", err)
	}
	// Fill says which kind it was.
	results, err := r.maker.Fill(context.Background(), []Clip{c}, input, nil)
	if err != nil || len(results) != 1 || results[0].Status != Failed || results[0].Retryable {
		t.Fatalf("%+v %v", results, err)
	}
	results, err = r.maker.Fill(context.Background(), []Clip{environment}, env, nil)
	if err != nil || len(results) != 1 || results[0].Status != Failed || !results[0].Retryable {
		t.Fatalf("%+v %v", results, err)
	}
}

// A second process, as the explorer is to the command, shares the cache and the
// heavy slot's lock file but has its own store and queue.
func TestFillLeavesTheSlotFreeBetweenClipsForAWaitingRequest(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	other, err := jobs.Open(r.maker.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	oq, err := jobs.NewQueue(other, jobs.Policy{Timeout: 20 * time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		oq.Close()
		if err := other.Close(); err != nil {
			t.Error(err)
		}
	})
	r.maker.Pause = 150 * time.Millisecond
	r.maker.BusyRetry = 50 * time.Millisecond
	serve := Maker{Store: other, Queue: oq, DataRoot: r.root, CacheDir: r.maker.CacheDir, Timeout: 10 * time.Second, BusyRetry: 50 * time.Millisecond}
	var clips []Clip
	for i := range 6 {
		clips = append(clips, r.add(t, fmt.Sprintf("rec:%012d", i), fmt.Sprintf("c%d.mov", i), fmt.Sprintf("clip %d", i)))
	}
	asked := r.add(t, "rec:ffffffffffff", "asked.mov", "an explorer request")
	started := make(chan struct{})
	var once sync.Once
	slow := upper("v1")
	slow.Run = func(ctx context.Context, in Staged, out *os.File) error {
		once.Do(func() { close(started) })
		time.Sleep(80 * time.Millisecond)
		return upper("v1").Run(ctx, in, out)
	}
	type outcome struct {
		results []Result
		err     error
	}
	filled := make(chan outcome, 1)
	go func() {
		res, err := r.maker.Fill(context.Background(), clips, slow, nil)
		filled <- outcome{res, err}
	}()
	<-started
	// The request has less time than the whole fill takes, so it is made only if
	// the fill leaves the slot free between clips for its retry to find.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := serve.Make(ctx, asked, upper("v2")); err != nil {
		t.Fatalf("the explorer's request was starved while the command ran: %v", err)
	}
	select {
	case got := <-filled:
		t.Fatalf("the fill ended before the request was made, so this proves nothing: %+v %v", got.results, got.err)
	default:
	}
	got := <-filled
	if got.err != nil || len(got.results) != len(clips) {
		t.Fatalf("%+v %v", got.results, got.err)
	}
	for _, res := range got.results {
		if res.Status != Made {
			t.Fatalf("%+v", res)
		}
	}
}
