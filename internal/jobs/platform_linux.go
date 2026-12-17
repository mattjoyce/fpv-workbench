package jobs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func filesystem(f *os.File) (string, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd(f), &stat); err != nil {
		return "", err
	}
	return kindLinux(uint32(stat.Type)), nil //nolint:gosec // Linux filesystem magic numbers occupy the low 32 bits.
}

// kindLinux names a filesystem from its statfs magic number. A magic number
// this list does not know is reported as it is and treated as local.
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
	case unix.V9FS_MAGIC:
		return "9p"
	case unix.CEPH_SUPER_MAGIC:
		return "ceph"
	case unix.AFS_SUPER_MAGIC:
		return "afs"
	case unix.EXT4_SUPER_MAGIC:
		return "ext4"
	case unix.XFS_SUPER_MAGIC:
		return "xfs"
	case unix.BTRFS_SUPER_MAGIC:
		return "btrfs"
	case unix.F2FS_SUPER_MAGIC:
		return "f2fs"
	case unix.TMPFS_MAGIC:
		return "tmpfs"
	case unix.OVERLAYFS_SUPER_MAGIC:
		return "overlayfs"
	default:
		return fmt.Sprintf("unknown (magic %#x)", magic)
	}
}

// sysProcAttr puts a tool in its own group, and has the kernel kill it if the
// workbench dies.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// processStart names when a process started, in clock ticks since boot, or ""
// if it is not there. The field is the 22nd of /proc/<pid>/stat.
func processStart(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	fields := statFields(b)
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}

// statFields splits a /proc/<pid>/stat line into the fields after the command
// name, which may itself hold spaces and brackets: the state is the first and
// the process group the third. It returns nil for a line it cannot split.
func statFields(b []byte) []string {
	i := strings.LastIndex(string(b), ") ")
	if i < 0 {
		return nil
	}
	return strings.Fields(string(b)[i+2:])
}

// groupRunning reports whether any process in the group is running, that is,
// is neither a zombie waiting to be reaped nor dead. A process that ends while
// /proc is read is skipped, and so is one this user may not read, as /proc
// mounted with hidepid shows another user's: a tool the workbench starts runs
// as the workbench's user. Any other failure is returned, and the caller falls
// back on kill(2).
func groupRunning(pgid int) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	group := strconv.Itoa(pgid)
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue // not a process
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, fs.ErrPermission) {
			continue
		}
		if err != nil {
			return false, err
		}
		if f := statFields(b); len(f) >= 3 && f[2] == group && f[0] != "Z" && f[0] != "X" {
			return true, nil
		}
	}
	return false, nil
}
