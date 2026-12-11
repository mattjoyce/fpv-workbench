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
	return kindLinux(uint32(stat.Type)), nil //nolint:gosec // Linux filesystem magic numbers occupy the low 32 bits.
}

// kindLinux names a filesystem from its statfs magic number.
func kindLinux(magic uint32) string {
	switch magic {
	case unix.NFS_SUPER_MAGIC:
		return "nfs"
	case unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC:
		return "smbfs"
	case unix.CIFS_SUPER_MAGIC:
		return "cifs"
	case unix.FUSE_SUPER_MAGIC:
		return "fuse"
	default:
		return "local"
	}
}
