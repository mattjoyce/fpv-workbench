package jobs

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

func TestUncachedHeavySlotSharesJobLock(t *testing.T) {
	t.Parallel()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	wanted := errors.New("operation failed")
	err = store.WithHeavySlot(t.Context(), func(ctx context.Context) error {
		if _, err := store.slot(); !errors.Is(err, ErrBusy) {
			t.Fatalf("slot not held: %v", err)
		}
		if envFrom(ctx).lock == nil {
			t.Fatal("tool context has no inherited lock")
		}
		if err := RunTool(ctx, exec.Command("sh", "-c", "exit 0")); err != nil {
			t.Fatal(err)
		}
		return wanted
	})
	if !errors.Is(err, wanted) {
		t.Fatalf("lost callback error: %v", err)
	}
	if err := store.WithHeavySlot(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
}
