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
// again while it is still there and still ours. A group that is still there
// after the bound is wedged: RunTool returns a *WedgedError and tells the job's
// store, which keeps the slot taken and marks it. A group that is gone while
// Wait still blocks, because something holds the output pipe open, is not
// wedged: nothing is left running.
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
	// The leader is not reaped until Wait, so its start time is read while the
	// pid is still ours.
	group := &groupWatch{pid: pid, start: processStart(pid)}
	env.groups.started()
	var wedge *WedgedError
	defer func() { env.groups.ended(wedge) }()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	reaped, waitErr, killErr := killUntilReaped(env, group, done)
	if reaped {
		return errors.Join(ctx.Err(), waitErr)
	}
	if group.look() == groupGone {
		return errors.Join(ctx.Err(), killErr, errors.New("the tool was stopped but its output did not close"))
	}
	wedge = &WedgedError{PID: pid, PGID: pid, Start: group.start, At: time.Now().Format(time.RFC3339)}
	return errors.Join(ctx.Err(), killErr, wedge)
}

// killUntilReaped kills the tool's group and waits for Wait, through done, for
// at most the bound. It reports whether Wait returned, and its error, and the
// first kill that failed.
//
// A kill reaches the members the group has when it is sent. On macOS a child
// the tool is forking at that moment can miss it and run on in the group,
// holding the output pipe and the slot. So the group is killed again while it
// is there, but only while the watch can show it is still ours.
func killUntilReaped(env toolEnv, group *groupWatch, done <-chan error) (reaped bool, waitErr, killErr error) {
	kill := env.kill
	if kill == nil {
		kill = killGroup
	}
	killIfOurs := func() {
		if group.look() != groupOurs {
			return
		}
		if err := kill(group.pid); err != nil && killErr == nil {
			killErr = err
		}
	}
	killIfOurs()
	timer := time.NewTimer(env.bound)
	defer timer.Stop()
	again := time.NewTicker(killAgain)
	defer again.Stop()
	for {
		select {
		case err := <-done:
			return true, err, killErr
		case <-again.C:
			killIfOurs()
		case <-timer.C:
			return false, nil, killErr
		}
	}
}

// groupState is what a look at a tool's process group found.
type groupState int

const (
	// groupUnknown is a group with running members that nothing shows is ours.
	groupUnknown groupState = iota
	// groupOurs is a group with running members whose id is still our group's.
	groupOurs
	// groupGone is a group with no running member, or whose id now names
	// another group. It is final.
	groupGone
)

// groupWatch follows one tool's process group from its kill on, so that a kill
// reaches only that group. The group id is the leader's pid. Neither Linux nor
// macOS hands out a pid that is still a group's id, so the id cannot pass to
// another group while any member of ours is there, leader or not. Hence:
//
//   - The leader there with its own start time, running or an unreaped zombie,
//     pins the id: the group is ours.
//   - With the leader reaped, the group is ours only if it was at the previous
//     look and never emptied in between. Looks are killAgain apart; emptying
//     the group and cycling the whole pid space to that id in between is not a
//     risk on either system, whose pids are handed out in turn.
//   - A group first seen with its leader already reaped cannot be shown to be
//     ours, as when the tool's leader exited long before the cancel and another
//     group could since have the id. It is not killed, and RunTool counts it
//     wedged, which keeps the slot taken while a member might be ours.
//   - Once a look finds the group gone, it stays gone: a later group with the
//     id is never ours.
//
// One race remains between a look and the kill after it: the group could empty
// and its id be given to a new group in that instant. That again needs the pid
// space to cycle. With no start time for the leader, as on a system that cannot
// report one, there is nothing to pin the id, and the group counts as ours while
// kill(2) finds it, as RunTool did before it watched the group.
type groupWatch struct {
	pid   int
	start string
	last  groupState
}

// look checks the group now and remembers what it found.
func (g *groupWatch) look() groupState {
	if g.last != groupGone {
		g.last = g.check()
	}
	return g.last
}

func (g *groupWatch) check() groupState {
	err := unix.Kill(-g.pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return groupGone
	}
	running, listErr := groupRunning(g.pid)
	if listErr != nil {
		running = err == nil || errors.Is(err, unix.EPERM) // kill's answer stands
	}
	if !running {
		return groupGone
	}
	switch now := processStart(g.pid); {
	case g.start == "" || now == g.start:
		return groupOurs
	case now != "":
		return groupGone // the id's leader is a later process
	case g.last == groupOurs:
		return groupOurs
	default:
		return groupUnknown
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
