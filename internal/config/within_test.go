package config

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWithinContextStopsWaitingWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	hang := func() (int, error) { <-block; return 1, nil }
	for name, mk := range map[string]func() (context.Context, context.CancelFunc){
		"cancel": func() (context.Context, context.CancelFunc) { return context.WithCancel(t.Context()) },
		"deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(t.Context(), 50*time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := mk()
			defer cancel()
			if name == "cancel" {
				time.AfterFunc(50*time.Millisecond, cancel)
			}
			start := time.Now()
			_, err := WithinContext(ctx, "a mount", 5*time.Second, hang)
			if took := time.Since(start); took > time.Second {
				t.Fatalf("waited %s", took)
			}
			if err == nil || errors.Is(err, ErrNotAnswering) || ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
				t.Fatalf("error %v, context %v", err, ctx.Err())
			}
		})
	}
}

func TestWithinStillSaysNotAnsweringAtItsDeadline(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	_, err := Within("a mount", 50*time.Millisecond, func() (int, error) { <-block; return 1, nil })
	if !errors.Is(err, ErrNotAnswering) {
		t.Fatalf("%v", err)
	}
}
