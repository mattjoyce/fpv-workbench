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

// releaseSlot gives the slot up. It unlocks explicitly, because a concurrent
// fork may hold a copy of the descriptor for a moment before exec closes it. A
// wedged tool is the exception: its copy is meant to keep the slot taken, so the
// descriptor is only closed.
func releaseSlot(f *os.File, keep bool) error {
	if keep {
		return f.Close()
	}
	return errors.Join(unix.Flock(fd(f), unix.LOCK_UN), f.Close())
}

// startProcess starts a command. It is a variable so a test can make Start
// stall.
var startProcess = func(cmd *exec.Cmd) error { return cmd.Start() }

// RunTool starts an unstarted command in its own group and stops the group when
// the context ends.
//
// A job's context carries the heavy slot's lock file, and the tool inherits it.
// The lock belongs to the open file description, so it lives as long as any
// process holds a copy: if the workbench dies while the tool runs, the slot
// stays taken until the tool is gone. On Linux the kernel also kills the tool
// when the workbench dies.
//
// After the kill the tool has a bound to be reaped, and the group is killed
// again while it is still there. A group that is still there after the bound is
// wedged, and RunTool returns a *WedgedError after recording it. A group that is
// gone while Wait still blocks, because something holds the output pipe open,
// is not wedged: nothing is left running.
func RunTool(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	env := envFrom(ctx)
	cmd.SysProcAttr = sysProcAttr()
	if env.lock != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, env.lock)
	}
	// Start can stall, as on a mount that does not answer, and no context
	// reaches it. So it runs on its own, and a context that ends first returns
	// RunTool at once; whatever Start makes after that is killed on arrival and
	// reaped, so a late child is not left running.
	started := make(chan error, 1)
	go func() {
		// Linux signals the child when the thread that started it exits, so the
		// starting thread must not be one the runtime can retire while the
		// workbench still runs. Holding it only for Start leaves it a normal
		// pooled thread.
		runtime.LockOSThread()
		err := startProcess(cmd)
		runtime.UnlockOSThread()
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		go func() {
			if <-started == nil {
				_ = killGroup(cmd.Process.Pid)
				_ = cmd.Wait()
			}
		}()
		return ctx.Err()
	}
	pid := cmd.Process.Pid
	start := processStart(pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	reaped, waitErr, killErr := killUntilReaped(env, pid, start, done)
	if reaped {
		return errors.Join(ctx.Err(), waitErr)
	}
	if !groupAlive(pid, pid, start) {
		return errors.Join(ctx.Err(), killErr, errors.New("the tool was stopped but its output did not close"))
	}
	w := &WedgedError{PID: pid, PGID: pid, Start: start, At: time.Now().Format(time.RFC3339)}
	if env.wedged != nil {
		env.wedged(w)
	}
	return errors.Join(ctx.Err(), killErr, w)
}

// killUntilReaped kills the tool's group and waits for Wait, through done, for
// at most the bound. It reports whether Wait returned, and its error, and the
// first kill that failed.
//
// A kill reaches the members the group has when it is sent. On macOS a child
// the tool is forking at that moment can miss it and run on in the group,
// holding the output pipe and the slot. So the group is killed again until it
// is gone. The check before each kill keeps it from reaching a later group that
// was given the same id.
func killUntilReaped(env toolEnv, pid int, start string, done <-chan error) (reaped bool, waitErr, killErr error) {
	kill := env.kill
	if kill == nil {
		kill = killGroup
	}
	killErr = kill(pid)
	timer := time.NewTimer(env.bound)
	defer timer.Stop()
	again := time.NewTicker(killAgain)
	defer again.Stop()
	for {
		select {
		case err := <-done:
			return true, err, killErr
		case <-again.C:
			if groupAlive(pid, pid, start) {
				if err := kill(pid); err != nil && killErr == nil {
					killErr = err
				}
			}
		case <-timer.C:
			return false, nil, killErr
		}
	}
}

func killGroup(pgid int) error {
	err := unix.Kill(-pgid, unix.SIGKILL)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

// killAgain is how often RunTool kills a group again while it waits for it.
const killAgain = 50 * time.Millisecond

// groupAlive reports whether the process group still has a running member. The
// group id is its leader's pid, which the system may give to a later process,
// so a leader that is still there with a different start time means ours is
// gone.
//
// A zombie does not count: it has exited and holds no lock, pipe or CPU, and
// waits only for its parent to reap it. kill(2) cannot tell, since Linux answers
// for a group of zombies as for a live one and macOS refuses it with EPERM, so
// the members are listed. When they cannot be listed, kill's answer stands.
func groupAlive(pid, pgid int, start string) bool {
	err := unix.Kill(-pgid, 0)
	if errors.Is(err, unix.ESRCH) {
		return false
	}
	if now := processStart(pid); start != "" && now != "" && now != start {
		return false
	}
	if running, listErr := groupRunning(pgid); listErr == nil {
		return running
	}
	return err == nil || errors.Is(err, unix.EPERM)
}
