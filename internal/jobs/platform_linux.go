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
	switch uint32(stat.Type) { //nolint:gosec // Linux filesystem magic numbers occupy the low 32 bits.
	case unix.NFS_SUPER_MAGIC:
		return "nfs", nil
	case unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC:
		return "smbfs", nil
	case unix.CIFS_SUPER_MAGIC:
		return "cifs", nil
	case unix.FUSE_SUPER_MAGIC:
		return "fuse", nil
	default:
		return "local", nil
	}
}
