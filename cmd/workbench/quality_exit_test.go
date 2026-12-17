package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

// A damaged cache entry asks for extract (exit 2), like a missing one, and a
// cache that cannot be read is a dependency (exit 3).
func TestQualityExitCodeForCacheEntries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"missing", fmt.Errorf("picture-stats: %w", extract.ErrNotExtracted), exitUsage},
		{"damaged", fmt.Errorf("picture-stats: %w", errors.Join(extract.ErrCache, extract.ErrUnverified)), exitUsage},
		{"unreadable", fmt.Errorf("picture-stats: %w", extract.ErrCache), exitDependency},
	} {
		if got := qualityReadCode(tc.err); got != tc.want {
			t.Errorf("%s: exit %d, want %d", tc.name, got, tc.want)
		}
	}
}
