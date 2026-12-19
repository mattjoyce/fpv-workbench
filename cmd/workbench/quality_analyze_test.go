package main

import (
	"errors"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
)

// A clip Analyze refuses must not hide what reading the others found. A
// dependency error stays exit 3 and is reported with Analyze's own error, and
// the report keeps its empty clip list instead of a null one.
func TestQualityAnalyzeFailureKeepsTheReadingsExitCodeAndIssues(t *testing.T) {
	t.Parallel()
	bad := quality.Clip{ID: "bad.mov"} // no clock, so Analyze refuses it
	dependency := errors.Join(extract.ErrCache, errors.New("cache unreadable"))
	for _, tc := range []struct {
		name string
		code int
		want int
	}{
		{"dependency", exitDependency, exitDependency},
		{"usage", exitUsage, exitUsage},
		{"clean reading", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := quality.Report{Params: quality.DefaultParams(), Clips: []quality.ClipQuality{}}
			code, err := analyzeClips(&r, []quality.Clip{bad}, tc.code, []error{dependency})
			if code != tc.want || err == nil {
				t.Fatalf("exit %d, %v; want exit %d and an error", code, err, tc.want)
			}
			if !errors.Is(err, extract.ErrCache) {
				t.Fatalf("the dependency error was dropped: %v", err)
			}
			if r.Clips == nil {
				t.Fatal("the report lost its empty clip list")
			}
		})
	}
}
