//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func tryLock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}

// Explicit unlock also releases the slot while a concurrent fork still has
// a copy of the descriptor before exec closes it.
func releaseSlot(f *os.File) error {
	return errors.Join(unix.Flock(int(f.Fd()), unix.LOCK_UN), f.Close())
}

// RunTool starts an unstarted command in its own group and bounds timeout cleanup.
func RunTool(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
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
