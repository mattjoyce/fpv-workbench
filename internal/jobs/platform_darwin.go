package jobs

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func filesystem(f *os.File) (string, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd(f), &stat); err != nil {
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

// sysProcAttr puts a tool in its own group. macOS has no parent-death signal;
// the inherited lock keeps the slot taken while the tool runs instead.
func sysProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// processStart names when a process started, or "" if it is not there.
func processStart(pid int) string {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(k.Proc.P_pid) != pid {
		return ""
	}
	return fmt.Sprintf("%d.%06d", k.Proc.P_starttime.Sec, k.Proc.P_starttime.Usec)
}

// sZomb is a zombie's p_stat, from <sys/proc.h>.
const sZomb = 5

// groupRunning reports whether any process in the group is running, that is,
// is not a zombie waiting to be reaped.
func groupRunning(pgid int) (bool, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return false, err
	}
	for _, p := range procs {
		if p.Proc.P_stat != sZomb {
			return true, nil
		}
	}
	return false, nil
}
