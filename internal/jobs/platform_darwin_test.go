package jobs

import (
	"testing"

	"golang.org/x/sys/unix"
)

// These are the statfs results a macOS cache directory can report.
func TestStatfsDarwin(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		flags  uint32
		refuse bool
	}{
		{"apfs", unix.MNT_LOCAL, false},
		{"smbfs", 0, true},
		{"nfs", 0, true},
		{"afpfs", 0, true},
		{"macfuse", unix.MNT_LOCAL, true},
		{"osxfuse", unix.MNT_LOCAL, true},
	} {
		err := checkLocal("/cache", kindDarwin(c.name, c.flags))
		if (err != nil) != c.refuse {
			t.Errorf("%s flags %d: refused %v, want %v", c.name, c.flags, err != nil, c.refuse)
		}
	}
}
