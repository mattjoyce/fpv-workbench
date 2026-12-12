//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// fd returns the descriptor number the unix calls take.
func fd(f *os.File) int { return int(f.Fd()) } //nolint:gosec,nolintlint // File descriptors fit in an int; older gosec flags it.

func tryLock(f *os.File) error {
	err := unix.Flock(fd(f), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}

// Explicit unlock also releases the slot while a concurrent fork still has
// a copy of the descriptor before exec closes it.
func releaseSlot(f *os.File) error {
	return errors.Join(unix.Flock(fd(f), unix.LOCK_UN), f.Close())
}

// RunTool starts an unstarted command in its own group and bounds timeout cleanup.
//
// A job's context carries the heavy slot's lock file, and the tool inherits it.
// The lock belongs to the open file description, so it lives as long as any
// process holds a copy: if the workbench dies while the tool runs, the slot
// stays taken until the tool is gone. On Linux the kernel also kills the tool
// when the workbench dies.
func RunTool(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.SysProcAttr = sysProcAttr()
	if lock, ok := ctx.Value(slotKey{}).(*os.File); ok {
		cmd.ExtraFiles = append(cmd.ExtraFiles, lock)
	}
	// Linux signals the child when the thread that started it exits, so the
	// starting thread must not be one the runtime can retire while the workbench
	// still runs. Holding it only for Start leaves it a normal pooled thread.
	runtime.LockOSThread()
	err := cmd.Start()
	runtime.UnlockOSThread()
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	killed := make(chan error, 1)
	go func() {
		err := unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
		if errors.Is(err, unix.ESRCH) {
			err = nil
		}
		killed <- err
	}()
	bound := time.NewTimer(time.Second)
	defer bound.Stop()
	select {
	case err := <-killed:
		if err != nil {
			return errors.Join(ErrWedged, err)
		}
	case <-bound.C:
		return ErrWedged
	}
	select {
	case err := <-done:
		return errors.Join(ctx.Err(), err)
	case <-bound.C:
		return ErrWedged
	}
}
