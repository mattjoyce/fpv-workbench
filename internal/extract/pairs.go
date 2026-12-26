package extract

import (
	"fmt"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// framesHeld is how many decoded frames a pairPass keeps at once. Up to one
// fewer are measured at the same time, since the oldest of them is still the
// frame before the next. The decoder's read buffer is one more frame.
const framesHeld = 8

// pairPass measures each frame against the frame before it, several frames at
// once, and hands the results to keep in frame order. push and close are called
// from one goroutine, and keep runs on it.
//
// A frame's buffer is written again only after both measures that read it, its
// own and the next frame's, have sent their results.
type pairPass[T any] struct {
	// measure runs on its own goroutine. previous is nil for the first frame,
	// and both slices are read only.
	measure func(frame, previous []byte) (T, error)
	keep    func(T)

	frames             [framesHeld][]byte
	done               [framesHeld]chan measured[T]
	started, collected int
	// err is the first failure in frame order. Nothing after it is kept.
	err error
}

type measured[T any] struct {
	value T
	err   error
}

func newPairPass[T any](measure func(frame, previous []byte) (T, error), keep func(T)) *pairPass[T] {
	p := &pairPass[T]{measure: measure, keep: keep}
	for i := range p.done {
		p.done[i] = make(chan measured[T], 1)
	}
	return p
}

// push copies frame, which the caller may then reuse, and starts its measure.
// It waits while the buffer it needs is still being read.
func (p *pairPass[T]) push(frame []byte) {
	for p.started-p.collected > framesHeld-2 {
		p.collect()
	}
	if p.err != nil {
		return
	}
	i := p.started % framesHeld
	p.frames[i] = append(p.frames[i][:0], frame...)
	var previous []byte
	if p.started > 0 {
		previous = p.frames[(p.started-1)%framesHeld]
	}
	current, done := p.frames[i], p.done[i]
	p.started++
	go func() {
		var r measured[T]
		// The queue recovers a panic on the job's goroutine, not on this one,
		// where it would end the process. It is the program's fault and not
		// the clip's, so the failure is one the next run tries again.
		defer func() {
			if cause := recover(); cause != nil {
				r.err = jobs.Transient(fmt.Errorf("measuring a frame panicked: %v", cause))
			}
			done <- r
		}()
		r.value, r.err = p.measure(current, previous)
	}()
}

// collect waits for the oldest measure still running.
func (p *pairPass[T]) collect() {
	r := <-p.done[p.collected%framesHeld]
	p.collected++
	switch {
	case p.err != nil:
	case r.err != nil:
		p.err = r.err
	default:
		p.keep(r.value)
	}
}

// close waits for every measure still running, so that none outlives the job,
// and returns the first failure.
func (p *pairPass[T]) close() error {
	for p.collected < p.started {
		p.collect()
	}
	return p.err
}
