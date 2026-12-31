package clean

import (
	"errors"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func TestConstantRate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		base, avg string
		ok        bool
	}{
		{"60/1", "60/1", true},
		{"60/1", "120/2", true},
		{"30000/1001", "30000/1001", true},
		{"60/1", "17703/295", false},
		{"60/1", "0/0", false},
		{"60/1", "", false},
		{"60", "60/1", false},
	}
	for _, c := range cases {
		err := constantRate(c.base, c.avg)
		if c.ok && err != nil {
			t.Errorf("constantRate(%q, %q) = %v, want nil", c.base, c.avg, err)
		}
		if !c.ok && !errors.Is(err, video.ErrVariableRate) {
			t.Errorf("constantRate(%q, %q) = %v, want ErrVariableRate", c.base, c.avg, err)
		}
	}
}

func TestSteadyFPSAllowsMillisecondDurations(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, base, avg, frames, duration string
		ok                                bool
	}{
		// ffprobe's answers for remuxed clips in the viewer's cache.
		{"rounded down", "60/1", "9239000/153983", "18478", "307.966000", true},
		{"rounded down again", "60/1", "8414000/140233", "16828", "280.466000", true},
		{"exact", "60/1", "60/1", "18879", "314.650000", true},
		{"one frame missing", "60/1", "9238500/153983", "18477", "307.966000", false},
		{"no frame count", "60/1", "9239000/153983", "", "307.966000", false},
		{"no duration", "60/1", "9239000/153983", "18478", "N/A", false},
	}
	for _, c := range cases {
		fps, err := steadyFPS(c.base, c.avg, c.frames, c.duration)
		if c.ok && (err != nil || fps != 60) {
			t.Errorf("%s: steadyFPS = %v, %v, want 60, nil", c.name, fps, err)
		}
		if !c.ok && !errors.Is(err, video.ErrVariableRate) {
			t.Errorf("%s: err = %v, want ErrVariableRate", c.name, err)
		}
	}
}
