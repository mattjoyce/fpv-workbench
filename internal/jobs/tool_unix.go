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
	// reaped, so a late child is not left running. The group counts from here,
	// before Start, so the store keeps the slot's lock open until the late path
	// has decided it too: a child that Start makes after RunTool returned still
	// holds the lock.
	env.groups.started()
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
			env.groups.ended(nil)
			return err
		}
	case <-ctx.Done():
		go func() { env.groups.ended(stopLateChild(env, cmd, started)) }()
		return ctx.Err()
	}
	pid := cmd.Process.Pid
	// The leader is not reaped until Wait, so its start time is read while the
	// pid is still ours.
	group := &groupWatch{pid: pid, start: processStart(pid)}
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
	if !group.mayRun() {
		return errors.Join(ctx.Err(), killErr, errors.New("the tool was stopped but its output did not close"))
	}
	wedge = newWedge(group)
	return errors.Join(ctx.Err(), killErr, wedge)
}

func newWedge(group *groupWatch) *WedgedError {
	return &WedgedError{PID: group.pid, PGID: group.pid, Start: group.start, At: time.Now().Format(time.RFC3339)}
}

// stopLateChild waits for a Start that outlived its context. A child it made is
// killed and reaped as a running tool would be, and a group that survives the
// bound is wedged. It returns the wedge, or nil when nothing is left running.
func stopLateChild(env toolEnv, cmd *exec.Cmd, started <-chan error) *WedgedError {
	if <-started != nil {
		return nil
	}
	pid := cmd.Process.Pid
	group := &groupWatch{pid: pid, start: processStart(pid)}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if reaped, _, _ := killUntilReaped(env, group, done); reaped || !group.mayRun() {
		return nil
	}
	return newWedge(group)
}

// killUntilReaped kills the tool's group and waits for Wait, through done, for
// at most the bound. It reports whether Wait returned, and its error, and the
// first kill that failed.
//
// A kill reaches the members the group has when it is sent. On macOS a child
// the tool is forking at that moment can miss it and run on in the group,
// holding the output pipe and the slot. So the group is killed again while it
// is there, but only while the watch can show it is still ours. The first kill
// also goes to a group that cannot be shown ours for want of a start time, as
// every kill did before the watch; it is not repeated.
func killUntilReaped(env toolEnv, group *groupWatch, done <-chan error) (reaped bool, waitErr, killErr error) {
	kill := env.kill
	if kill == nil {
		kill = killGroup
	}
	if first := group.look(); first == groupOurs || first == groupUnknown && group.start == "" {
		killErr = kill(group.pid)
	}
	timer := time.NewTimer(env.bound)
	defer timer.Stop()
	again := time.NewTicker(killAgain)
	defer again.Stop()
	for {
		select {
		case err := <-done:
			return true, err, killErr
		case <-again.C:
			if group.look() != groupOurs {
				continue
			}
			// macOS refuses a group left with only zombies with EPERM.
			if err := kill(group.pid); err != nil && !errors.Is(err, unix.EPERM) && killErr == nil {
				killErr = err
			}
		case <-timer.C:
			return false, nil, killErr
		}
	}
}

// groupState is what a look at a tool's process group found.
type groupState int

const (
	// groupUnknown is a group that is there but cannot be shown to be ours.
	groupUnknown groupState = iota
	// groupOurs is a group that is there and whose id is still our group's.
	groupOurs
	// groupGone is a group kill(2) no longer finds, or whose id now belongs to
	// a later leader. It is final.
	groupGone
)

// continuity is how long a group whose leader is reaped stays ours after the
// look that last showed it ours.
const continuity = 500 * time.Millisecond

// groupWatch follows one tool's process group from its kill on, so that a kill
// reaches only that group. The group id is the leader's pid. Neither Linux nor
// macOS hands out a pid that is still a group's id, so the id cannot pass to
// another group while any member of ours is there, leader or not. Hence:
//
//   - The leader there with its own start time, running or an unreaped zombie,
//     pins the id: the group is ours.
//   - With the leader reaped, the group stays ours only if a look showed it ours
//     at most continuity before, by the monotonic clock, so a descheduled or
//     stopped workbench does not stretch the gap. In that time the group would
//     have to empty and the system hand out its whole pid space to reach the id
//     again, which it does in turn.
//   - A group whose leader is reaped and was not shown ours within continuity
//     cannot be shown ours: another group may have the id by now. Nor can a
//     group whose leader's start time could not be read. Such a group is not
//     killed again, and RunTool counts it wedged if a member may run, which
//     keeps the slot taken while a member might be ours.
//   - Only kill(2) finding no group, which it answers at one instant, or the
//     leader's pid held by a later process makes the group gone, and gone is
//     final. A list of the members is not taken at one instant, and can miss a
//     child forked while it is read by a member that exits before its own entry
//     is read, so the list never makes a group gone. It serves only the wedge
//     decision, in mayRun.
//
// One race remains between a look and the kill after it: the group could empty
// and its id reach a new group in that instant, which again needs the pid space
// to cycle.
type groupWatch struct {
	pid   int
	start string
	last  groupState
	seen  time.Time // when a look last showed the group ours
}

// look checks the group now and remembers what it found.
func (g *groupWatch) look() groupState {
	if g.last == groupGone {
		return groupGone
	}
	err := unix.Kill(-g.pid, 0)
	leader := processStart(g.pid)
	now := time.Now()
	state := groupUnknown
	switch {
	case errors.Is(err, unix.ESRCH):
		state = groupGone
	case g.start == "":
	case leader == g.start:
		state = groupOurs
	case leader != "":
		state = groupGone // the pid went to a later process, so our group emptied
	case g.last == groupOurs && now.Sub(g.seen) <= continuity:
		state = groupOurs
	}
	if state == groupOurs {
		g.seen = now
	}
	g.last = state
	return state
}

// mayRun reports, for the wedge decision after the bound, whether the group may
// still have a running member. Only the kernel can prove a group gone: a list of
// the members can miss a child forked while it is read, however often it is
// taken, so a group that is still there counts as running even when every
// member listed is a zombie. That keeps the slot, which is the safe direction.
func (g *groupWatch) mayRun() bool {
	return g.look() != groupGone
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
// Only the kernel decides. A list of the members could show only zombies, but it
// can miss a child forked while it is read, so a group of zombies still counts
// as alive (Linux answers kill(2) for it as for a live one, macOS with EPERM).
// That keeps the slot until the parent reaps them, the safe direction.
func groupAlive(pid, pgid int, start string) bool {
	err := unix.Kill(-pgid, 0)
	if errors.Is(err, unix.ESRCH) {
		return false
	}
	if now := processStart(pid); start != "" && now != "" && now != start {
		return false
	}
	return err == nil || errors.Is(err, unix.EPERM)
}
