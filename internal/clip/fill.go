package clip

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Status says what Fill did for one clip.
type Status string

// What Fill reports for a clip.
const (
	Made   Status = "made"
	Cached Status = "cached"
	Failed Status = "failed"
	// Stopped is a clip the run was making when it had to stop, because it was
	// interrupted or the worker or the share did not answer. It is not a failure
	// of the clip, and the clips after it were not tried.
	Stopped Status = "stopped"
)

// Result is the outcome for one clip. Reason is set when it failed or stopped.
// Retryable says a failure was the environment's, so running again may make it.
type Result struct {
	Clip      Clip
	Status    Status
	Reason    string
	Retryable bool
}

// Fill makes the job's output for each clip, one at a time in order. A clip
// whose output is already cached is skipped without reading the share, hashing
// or taking the heavy slot. Each is reported to each, if it is not nil, as it
// ends. A clip that fails does not stop the others. Fill stops, with the error,
// when ctx ends, the job worker cannot take work or the share does not answer,
// since every later clip would fail the same way. After a clip it made, Fill
// rests for Pause, so that a request of a serving explorer that is waiting for
// the heavy slot gets it between two clips.
func (m Maker) Fill(ctx context.Context, clips []Clip, job Job, each func(Result)) ([]Result, error) {
	var results []Result
	for i, c := range clips {
		if i > 0 && results[i-1].Status == Made {
			if err := m.rest(ctx); err != nil {
				return results, err
			}
		}
		if err := ctx.Err(); err != nil {
			return results, err
		}
		r, err := m.one(ctx, c, job)
		results = append(results, r)
		if each != nil {
			each(r)
		}
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

// rest waits for the pause between two clips, or until ctx ends.
func (m Maker) rest(ctx context.Context) error {
	pause := m.Pause
	if pause == 0 {
		pause = FillPause
	}
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// one returns an error only when the run cannot go on.
func (m Maker) one(ctx context.Context, c Clip, job Job) (Result, error) {
	fail := func(err error, retryable bool) Result {
		return Result{Clip: c, Status: Failed, Reason: oneLine(err.Error()), Retryable: retryable}
	}
	stop := func(err error) (Result, error) {
		reason := oneLine(err.Error())
		if errors.Is(ctx.Err(), context.Canceled) {
			reason = "interrupted"
		}
		return Result{Clip: c, Status: Stopped, Reason: reason}, err
	}
	if !resolver.ValidEvidencePath(c.Path) {
		return fail(errors.New("the recording fact has no usable path"), false), nil
	}
	key, err := job.Key(c)
	if err != nil {
		return fail(err, false), nil
	}
	has, err := m.Has(key)
	if err != nil {
		return failure(c, err), nil
	}
	if has {
		return Result{Clip: c, Status: Cached}, nil
	}
	// A share that does not answer would cost the job's whole timeout for each
	// clip, with the heavy slot held. Ask once, briefly, and stop the run if so.
	if err := m.source(ctx, c); err != nil {
		switch {
		case ctx.Err() != nil:
			return stop(ctx.Err())
		case errors.Is(err, config.ErrNotAnswering):
			return stop(err)
		}
		// The file is not there, or not readable. The share may bring it back.
		return fail(err, true), nil
	}
	err = m.Make(ctx, c, job)
	switch {
	case err == nil:
		return Result{Clip: c, Status: Made}, nil
	case ctx.Err() != nil:
		return stop(ctx.Err())
	case errors.Is(err, ErrUnavailable):
		return stop(err)
	}
	return failure(c, err), nil
}

// failure is a clip's failed result, with whether a retry may help: it may when
// the job's manifest says the environment failed it.
func failure(c Clip, err error) Result {
	var failed *FailedError
	return Result{Clip: c, Status: Failed, Reason: oneLine(err.Error()), Retryable: errors.As(err, &failed) && failed.Retryable()}
}

// oneLine keeps a tool's multi-line message on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
