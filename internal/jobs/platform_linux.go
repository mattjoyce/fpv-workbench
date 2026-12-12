package jobs

import (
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

// sysProcAttr puts a tool in its own group, and has the kernel kill it if the
// workbench dies.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// processStart names when a process started, in clock ticks since boot, or ""
// if it is not there. The field is the 22nd of /proc/<pid>/stat, counted after
// the command name, which may itself hold spaces and brackets.
func processStart(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	i := strings.LastIndex(string(b), ") ")
	if i < 0 {
		return ""
	}
	fields := strings.Fields(string(b)[i+2:])
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}
