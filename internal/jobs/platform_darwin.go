package jobs

import (
	"os"

	"golang.org/x/sys/unix"
)

func filesystem(f *os.File) (string, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &stat); err != nil {
		return "", err
	}
	return kindDarwin(unix.ByteSliceToString(stat.Fstypename[:]), stat.Flags), nil
}

// kindDarwin names the filesystem, or "remote" when the mount is not local.
func kindDarwin(name string, flags uint32) string {
	if flags&unix.MNT_LOCAL == 0 {
		return "remote"
	}
	return name
}
