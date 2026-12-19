package jobs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Job writes one derived value. Run must honor its context and run tools via RunTool.
// The queue closes the output file after Run returns. Run may close it earlier.
type Job struct {
	resolver.Key
	Run func(context.Context, *os.File) error
	// Release, when set, frees what Run reads, such as a staged copy of its
	// input. The queue owns it from Do on and calls it once: at once when Run
	// will not run (a cached result, a refusal), and otherwise when the worker
	// is done with the job and Run has returned, even if the caller left
	// before then or the job was abandoned. A Run that would start after that
	// fails as transient without running.
	//
	// Release runs while the queue holds the job's ownership lock, on the
	// worker goroutine that settles the job (on the caller's goroutine when
	// the job never reaches the worker, and on Run's when Run returns after
	// the job was abandoned). It must not block: it does not wait for the
	// caller, for a lock the caller holds, or for Run, and a Release that
	// blocks stalls the worker, and every job queued behind it. Closing a
	// file or dropping a reference is the size of it.
	Release func()
}

// ownership holds a job's Release until both the dispatcher has settled the
// job and Run is not running.
type ownership struct {
	mu               sync.Mutex
	release          func()
	running, settled bool
	released         bool
}

func (o *ownership) wrap(run func(context.Context, *os.File) error) func(context.Context, *os.File) error {
	return func(ctx context.Context, f *os.File) error {
		o.mu.Lock()
		if o.released {
			o.mu.Unlock()
			return Transient(errors.New("the job's input was released before it ran"))
		}
		o.running = true
		o.mu.Unlock()
		defer func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.running = false
			if o.settled {
				o.free()
			}
		}()
		return run(ctx, f)
	}
}

// settle says the dispatcher is done with the job. Release runs now, or when
// a Run still running returns.
func (o *ownership) settle() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.settled = true
	if !o.running {
		o.free()
	}
}

func (o *ownership) free() {
	if !o.released {
		o.released = true
		if o.release != nil {
			o.release()
		}
	}
}

// Policy bounds a job and the number of worker restarts in a rolling window.
type Policy struct {
	Timeout  time.Duration
	Restarts int
	Window   time.Duration
}

// ErrDown means the supervisor exhausted its restart budget.
var ErrDown = errors.New("job worker down")

type result struct {
	manifest Manifest
	err      error
}
type request struct {
	job   Job
	retry bool
	reply chan result
	own   *ownership
}

// Queue serves jobs serially. The supervisor owns its worker's restart history.
type Queue struct {
	store    *Store
	policy   Policy
	requests chan request
	stop     context.CancelFunc
	done     chan struct{}
	down     chan struct{}
}

// NewQueue starts a supervised worker. Close it before closing the store.
func NewQueue(s *Store, p Policy) (*Queue, error) {
	if p.Timeout <= 0 || p.Window <= 0 || p.Restarts < 0 {
		return nil, errors.New("invalid job policy")
	}
	ctx, stop := context.WithCancel(context.Background())
	q := &Queue{s, p, make(chan request), stop, make(chan struct{}), make(chan struct{})}
	go q.supervise(ctx)
	return q, nil
}

// Close stops the worker and waits until it releases the heavy slot.
func (q *Queue) Close() { q.stop(); <-q.done }

// Down reports whether the restart budget was exhausted.
func (q *Queue) Down() bool {
	select {
	case <-q.down:
		return true
	default:
		return false
	}
}

// Do returns a published outcome or waits for the worker. Once accepted,
// the job belongs to the queue even if its caller leaves.
func (q *Queue) Do(ctx context.Context, j Job, retry bool) (Manifest, error) {
	j = j.snapshot()
	own := &ownership{release: j.Release}
	if m, hit, err := q.store.cached(j.Key, retry); hit || err != nil {
		own.settle()
		return m, err
	}
	if j.Run == nil {
		own.settle()
		return Manifest{}, errors.New("missing job function")
	}
	j.Run = own.wrap(j.Run)
	// select picks at random among ready cases, so a caller that is already gone
	// would otherwise hand the idle worker a job about half the time.
	if err := ctx.Err(); err != nil {
		own.settle()
		return Manifest{}, err
	}
	r := request{j, retry, make(chan result, 1), own}
	select {
	case q.requests <- r:
		// Accepted: the worker settles the job, whenever the caller leaves.
	case <-ctx.Done():
		own.settle()
		return Manifest{}, ctx.Err()
	case <-q.done:
		own.settle()
		if q.Down() {
			return Manifest{}, ErrDown
		}
		return Manifest{}, context.Canceled
	}
	select {
	case v := <-r.reply:
		return v.manifest, v.err
	case <-ctx.Done():
		return Manifest{}, ctx.Err()
	}
}

func (q *Queue) supervise(ctx context.Context) {
	defer close(q.done)
	var restarts []time.Time
	for ctx.Err() == nil {
		exited := make(chan struct{})
		go q.worker(ctx, exited)
		<-exited
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		restarts = slices.DeleteFunc(restarts, func(t time.Time) bool { return now.Sub(t) >= q.policy.Window })
		if len(restarts) >= q.policy.Restarts {
			close(q.down)
			return
		}
		restarts = append(restarts, now)
	}
}
func (q *Queue) worker(ctx context.Context, exited chan struct{}) {
	defer close(exited)
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-q.requests:

			m, err := func() (Manifest, error) {
				defer r.own.settle()
				jobCtx, cancel := context.WithTimeout(ctx, q.policy.Timeout)
				defer cancel()
				return q.store.execute(jobCtx, r.job, r.retry)
			}()
			if errors.Is(err, errWorkerExit) && m.Result == "failed" {
				r.reply <- result{manifest: m}
				return
			}
			r.reply <- result{m, err}
		}
	}
}

// errAbandoned means a job's function was still running after its context ended
// and the time allowed to stop. It writes only to an unlinked temp file.
var errAbandoned = errors.New("job did not stop after it was cancelled and was abandoned")

var errWorkerExit = errors.New("job worker exited unexpectedly")

// The callback owns the output descriptor until it exits. A wedged callback
// can only keep writing to its unlinked temp file.
func runBounded(ctx context.Context, j Job, f *os.File, wait time.Duration) error {
	done := make(chan error, 1)
	go func() {
		var err error
		returned := false
		defer func() {
			cause := recover()
			if !returned {
				err = fmt.Errorf("%w (%v)", errWorkerExit, cause)
			}
			// A job may close its own output. Closing it twice is not a failure.
			if cerr := f.Close(); !errors.Is(cerr, os.ErrClosed) {
				err = errors.Join(err, cerr)
			}
			done <- err
		}()
		err = j.Run(ctx, f)
		returned = true
		if err == nil {
			// The output is on disk before it is renamed into place.
			if err = f.Sync(); errors.Is(err, os.ErrClosed) {
				err = nil
			}
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	// Give RunTool time to kill its group and reap the process. A callback that
	// is still running after that is abandoned, not a reason to refuse the next
	// job. The store still waits for RunTool to decide each tool it started
	// before it releases the slot.
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errAbandoned
	}
}

func (k Job) snapshot() Job {
	k.Source = strings.ToLower(k.Source)
	k.Tools = maps.Clone(k.Tools)
	if k.Tools == nil {
		k.Tools = map[string]string{}
	}
	return k
}
