package jobs

import (
	"testing"

	"golang.org/x/sys/unix"
)

// These are the statfs results a Linux cache directory can report.
func TestStatfsLinux(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		magic  uint32
		refuse bool
	}{
		{unix.EXT4_SUPER_MAGIC, false},
		{unix.TMPFS_MAGIC, false},
		{unix.NFS_SUPER_MAGIC, true},
		{unix.SMB_SUPER_MAGIC, true},
		{unix.SMB2_SUPER_MAGIC, true},
		{unix.CIFS_SUPER_MAGIC, true},
		{unix.FUSE_SUPER_MAGIC, true},
	} {
		err := checkLocal("/cache", kindLinux(c.magic))
		if (err != nil) != c.refuse {
			t.Errorf("magic %#x: refused %v, want %v", c.magic, err != nil, c.refuse)
		}
	}
}
