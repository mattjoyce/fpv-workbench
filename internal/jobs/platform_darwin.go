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
	name := unix.ByteSliceToString(stat.Fstypename[:])
	if stat.Flags&unix.MNT_LOCAL == 0 {
		return "remote", nil
	}
	return name, nil
}
