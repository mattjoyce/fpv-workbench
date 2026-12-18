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
