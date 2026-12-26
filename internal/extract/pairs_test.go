package extract

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

// number is a small frame that says which one it is.
func number(n int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) } //nolint:gosec,nolintlint // Small test numbers.

func numbered(b []byte) int { return int(binary.BigEndian.Uint32(b)) }

func TestPairPassKeepsFrameOrderAndSharesTheFrameBefore(t *testing.T) {
	t.Parallel()
	type pair struct{ frame, previous int }
	var got []pair
	p := newPairPass(func(frame, previous []byte) (pair, error) {
		r := pair{numbered(frame), -1}
		if previous != nil {
			r.previous = numbered(previous)
		}
		// Uneven work, so that later frames often finish first.
		for range (7 - r.frame%7) * 20 {
			runtime.Gosched()
		}
		// Neither buffer was written while this measure ran.
		if numbered(frame) != r.frame || previous != nil && numbered(previous) != r.previous {
			return r, errors.New("a buffer was written while being measured")
		}
		return r, nil
	}, func(r pair) { got = append(got, r) })
	const n = 200
	buf := make([]byte, 4)
	for i := range n {
		// The caller reuses one buffer, as the decoder does.
		copy(buf, number(i))
		p.push(buf)
	}
	if err := p.close(); err != nil {
		t.Fatal(err)
	}
	want := make([]pair, n)
	for i := range want {
		want[i] = pair{i, i - 1}
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestPairPassMeasuresSeveralAtOnceAndNoMoreThanItHolds(t *testing.T) {
	t.Parallel()
	const atOnce = framesHeld - 1
	var all sync.WaitGroup
	all.Add(atOnce)
	var running, most atomic.Int64
	p := newPairPass(func(frame, _ []byte) (int, error) {
		now := running.Add(1)
		for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
		}
		defer running.Add(-1)
		// The first measures finish only when all of them are running.
		if numbered(frame) < atOnce {
			all.Done()
			all.Wait()
		}
		return 0, nil
	}, func(int) {})
	for i := range 100 {
		p.push(number(i))
	}
	if err := p.close(); err != nil {
		t.Fatal(err)
	}
	if most.Load() != atOnce || running.Load() != 0 {
		t.Fatalf("most %d at once, %d left running", most.Load(), running.Load())
	}
}

func TestPairPassReturnsTheFirstFailureInFrameOrder(t *testing.T) {
	t.Parallel()
	early, late := errors.New("frame 9"), errors.New("frame 11")
	lateDone := make(chan struct{})
	var kept []int
	var measures, running atomic.Int64
	p := newPairPass(func(frame, _ []byte) (int, error) {
		measures.Add(1)
		running.Add(1)
		defer running.Add(-1)
		switch n := numbered(frame); n {
		case 9:
			<-lateDone // the later failure is finished first
			return n, early
		case 11:
			defer close(lateDone)
			return n, late
		default:
			return n, nil
		}
	}, func(n int) { kept = append(kept, n) })
	for i := range 100 {
		p.push(number(i))
	}
	if err := p.close(); !errors.Is(err, early) {
		t.Fatal(err)
	}
	if !slices.Equal(kept, []int{0, 1, 2, 3, 4, 5, 6, 7, 8}) || running.Load() != 0 {
		t.Fatalf("kept %v, %d left running", kept, running.Load())
	}
	// No frame is measured once the failure is known.
	if measures.Load() > 9+framesHeld {
		t.Fatal(measures.Load())
	}
}

func TestPairPassRaisesAMeasurePanicOnTheCaller(t *testing.T) {
	t.Parallel()
	var kept bytes.Buffer
	var running atomic.Int64
	p := newPairPass(func(frame, _ []byte) (int, error) {
		running.Add(1)
		defer running.Add(-1)
		if numbered(frame) == 3 {
			panic("frame three")
		}
		return numbered(frame), nil
	}, func(n int) { fmt.Fprint(&kept, n) })
	// push does not panic: the decoder's callback must run to the end of the
	// stream, so that the tool is not left writing into a pipe nobody reads.
	for i := range 30 {
		p.push(number(i))
	}
	var cause any
	func() {
		defer func() { cause = recover() }()
		_ = p.close()
	}()
	if cause != "frame three" || kept.String() != "012" || running.Load() != 0 {
		t.Fatalf("cause %v, kept %q, %d left running", cause, kept.String(), running.Load())
	}
}
