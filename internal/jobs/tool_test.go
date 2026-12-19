//go:build darwin || linux

package jobs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTimeoutKillsGroup(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 300 * time.Millisecond
	s, q := fixture(t, p)
	j := job()
	j.Run = func(ctx context.Context, f *os.File) error {
		// Wait's stdout pipe stays open until both the shell and its child exit.
		cmd := exec.Command("sh", "-c", "trap '' TERM; sleep 20 & echo ready; wait")
		var out strings.Builder
		cmd.Stdout = &out
		err := RunTool(ctx, cmd)
		if !errors.Is(err, ErrWedged) && out.String() != "ready\n" {
			return errors.New("child did not start")
		}
		return err
	}
	m := mustRun(t, q, j, false)
	if m.Result != "failed" || !strings.Contains(m.Reason, context.DeadlineExceeded.Error()) || strings.Contains(m.Reason, ErrWedged.Error()) {
		t.Fatal(m)
	}
	path, err := j.Path()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := fs.ReadDir(s.root.FS(), path); err != nil || len(left) != 1 || left[0].Name() != "manifest.json" {
		t.Fatalf("partial files after timeout: %v %v", left, err)
	}
	j.Run = job().Run
	if m = mustRun(t, q, j, true); m.Result != "ok" {
		t.Fatal(m)
	}
}

// A tool ended by SIGKILL, SIGTERM or SIGHUP was killed from outside, by the
// out-of-memory killer for one, so the input is not to blame. A tool that
// crashed, or that exits with an error, failed on its input.
func TestSignalledToolIsRetryable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		script    string
		retryable bool
	}{
		"killed":          {"kill -KILL $$", true},
		"terminated":      {"kill -TERM $$", true},
		"hung up":         {"kill -HUP $$", true},
		"segfault":        {"kill -SEGV $$", false},
		"bus error":       {"kill -BUS $$", false},
		"aborted":         {"kill -ABRT $$", false},
		"float exception": {"kill -FPE $$", false},
		"illegal op":      {"kill -ILL $$", false},
		"exits failed":    {"exit 3", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, q := fixture(t, policy())
			j := job()
			j.Run = func(ctx context.Context, _ *os.File) error {
				return RunTool(ctx, exec.Command("sh", "-c", tc.script))
			}
			m := mustRun(t, q, j, false)
			if m.Result != "failed" || m.Retryable != tc.retryable {
				t.Fatalf("%+v", m)
			}
		})
	}
}

type blockedWriter struct{ release chan struct{} }

func (w blockedWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }

// A tool that is dead but whose output reader is stuck leaves nothing running,
// so it must not mark the slot wedged.
func TestStuckOutputIsNotWedged(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 300 * time.Millisecond
	s, q := fixture(t, p)
	j := job()
	release := make(chan struct{})
	defer close(release)
	j.Run = func(ctx context.Context, _ *os.File) error {
		cmd := exec.Command("sh", "-c", "echo ready; exec sleep 26")
		cmd.Stdout = blockedWriter{release}
		return RunTool(ctx, cmd)
	}
	m := mustRun(t, q, j, false)
	if m.Result != "failed" || strings.Contains(m.Reason, ErrWedged.Error()) {
		t.Fatal(m)
	}
	if reason, err := s.Wedged(); err != nil || reason != "" {
		t.Fatalf("slot marked wedged with nothing running: %q %v", reason, err)
	}
	if _, err := s.root.Stat(wedgeFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("marker written: %v", err)
	}
	if _, err := s.Prune(time.Time{}); err != nil {
		t.Fatalf("the next job is refused: %v", err)
	}
}

// A callback that is slow to notice its cancel is abandoned. That alone does
// not wedge the slot or fail every later job.
func TestSlowCallbackIsNotWedged(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 100 * time.Millisecond
	s, q := fixture(t, p)
	s.env.bound = 50 * time.Millisecond
	j := job()
	release := make(chan struct{})
	defer close(release)
	j.Run = func(context.Context, *os.File) error { <-release; return nil }
	m := mustRun(t, q, j, false)
	if m.Result != "failed" || strings.Contains(m.Reason, ErrWedged.Error()) {
		t.Fatal(m)
	}
	if reason, _ := s.Wedged(); reason != "" {
		t.Fatalf("slot wedged by a slow callback: %q", reason)
	}
	other := job()
	other.Source = strings.Repeat("b", 64)
	if m := mustRun(t, q, other, false); m.Result != "ok" {
		t.Fatalf("a later job was refused: %+v", m)
	}
}

// A tool that survives its kill wedges the slot. The marker names its group and
// start time. It clears itself once the group is gone, and the job that was
// running stores no failure.
func TestSurvivingToolWedgesUntilItIsGone(t *testing.T) {
	t.Parallel()
	p := policy()
	p.Timeout = 300 * time.Millisecond
	s, q := fixture(t, p)
	s.env.bound = 100 * time.Millisecond
	s.env.kill = func(int) error { return nil } // a tool that cannot be killed
	pidfile := filepath.Join(t.TempDir(), "pid")
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error {
		return RunTool(ctx, exec.Command("sh", "-c", "echo $$ > "+pidfile+"; exec sleep 27"))
	}
	_, err := q.Do(t.Context(), j, false)
	if !errors.Is(err, ErrWedged) {
		t.Fatalf("got %v, want a wedge", err)
	}
	var pid int
	if b, err := os.ReadFile(pidfile); err != nil {
		t.Fatal(err)
	} else if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	w, ok := s.readWedge()
	if !ok || w.PID != pid || w.PGID != pid || w.Start == "" || w.At == "" {
		t.Fatalf("marker %+v", w)
	}
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a wedge stored a result for the input: %v", err)
	}
	for name, err := range map[string]error{"prune": func() error { _, err := s.Prune(time.Time{}); return err }(), "slot": func() error { _, err := s.slot(); return err }()} {
		if !errors.Is(err, ErrWedged) {
			t.Errorf("%s while the tool lives: %v", name, err)
		}
	}
	if reason, _ := s.Wedged(); reason == "" {
		t.Fatal("Wedged is empty while the tool lives")
	}
	// The tool dies, as it would when the stuck call returns.
	if err := unix.Kill(-pid, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if reason, _ := s.Wedged(); reason == "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if reason, _ := s.Wedged(); reason != "" {
		t.Fatalf("still wedged after the group is gone: %q", reason)
	}
	s.env.kill = nil
	if _, err := s.Prune(time.Time{}); err != nil {
		t.Fatalf("slot did not recover: %v", err)
	}
	if _, err := s.root.Stat(wedgeFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale marker kept: %v", err)
	}
	if m := mustRun(t, q, job(), false); m.Result != "ok" {
		t.Fatal(m)
	}
}

// A group kill reaches the members the group has when it is sent. On macOS a
// child the tool is forking at that moment can miss it and run on, holding the
// output pipe and the slot, as the signal test saw under load. RunTool kills the
// group again while it waits, so that child stops and nothing is marked wedged.
// The first kill here stops only the leader, which leaves the group as such a
// miss does: the leader gone and its child running.
func TestAChildThatMissedTheKillIsKilledAgain(t *testing.T) {
	t.Parallel()
	childFile := filepath.Join(t.TempDir(), "child")
	var kills atomic.Int32
	groups := newToolGroups()
	env := toolEnv{bound: 5 * time.Second, groups: groups, kill: func(pgid int) error {
		if kills.Add(1) == 1 {
			return unix.Kill(pgid, unix.SIGKILL)
		}
		return killGroup(pgid)
	}}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), envKey{}, env))
	defer cancel()
	cmd := exec.Command("sh", "-c", "sleep 31 & echo $! > "+childFile+"; wait")
	var out strings.Builder
	cmd.Stdout = &out // the child holds the pipe, as a decoder's does
	done := make(chan error, 1)
	go func() { done <- RunTool(ctx, cmd) }()
	child := readPID(t, childFile)
	t.Cleanup(func() { _ = unix.Kill(child, unix.SIGKILL) })
	// Cancel only once RunTool waits on the tool, so the kill goes through it
	// and not through the path for a Start that comes back late.
	for deadline := time.Now().Add(10 * time.Second); openGroups(groups) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("RunTool never started waiting on the tool")
		}
	}
	cancel()
	select {
	case err := <-done:
		if errors.Is(err, ErrWedged) || !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want the cancel and no wedge", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunTool did not return")
	}
	if n := kills.Load(); n < 2 {
		t.Fatalf("the group was killed %d times, want it killed again", n)
	}
	if w := groups.settled(); w != nil {
		t.Fatalf("the store heard of a wedge: %v", w)
	}
	if !exited(t, child) {
		t.Fatalf("the child %d is still running", child)
	}
}

// A group seen first with its leader already reaped cannot be shown to be the
// tool's: another group may have been given the id since. Such a group is never
// signalled. Here the leader exits on its own and leaves a child in the group,
// which is what a reused id with a dead leader would look like.
func TestAGroupThatCannotBeShownOursIsNotKilled(t *testing.T) {
	t.Parallel()
	pid, start, child := orphanedGroup(t)
	var kills atomic.Int32
	env := toolEnv{bound: 200 * time.Millisecond, kill: func(int) error { kills.Add(1); return nil }}
	group := &groupWatch{pid: pid, start: start}
	if reaped, _, _ := killUntilReaped(env, group, make(chan error)); reaped {
		t.Fatal("reaped with nothing to wait for")
	}
	if n := kills.Load(); n != 0 {
		t.Fatalf("a group that may not be ours was killed %d times", n)
	}
	if group.look() != groupUnknown {
		t.Fatalf("look %v, want unknown", group.look())
	}
	if unix.Kill(child, 0) != nil {
		t.Fatal("the child is gone")
	}
}

// orphanedGroup starts a group whose leader exits, and is reaped, leaving a
// child running in it. It returns the group id, the leader's start time and the
// child's pid.
func orphanedGroup(t *testing.T) (pid int, start string, child int) {
	t.Helper()
	childFile := filepath.Join(t.TempDir(), "child")
	cmd := exec.Command("sh", "-c", "sleep 34 & echo $! > "+childFile)
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid = cmd.Process.Pid
	start = processStart(pid)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	child = readPID(t, childFile)
	t.Cleanup(func() { _ = unix.Kill(child, unix.SIGKILL) })
	return pid, start, child
}

// A group whose id now belongs to a later leader is gone for good, and a group
// once seen gone is never killed, even if its id comes back.
func TestAGroupWithAnotherLeaderIsNotKilled(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "35")
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var kills atomic.Int32
	env := toolEnv{bound: 200 * time.Millisecond, kill: func(int) error { kills.Add(1); return nil }}
	for name, group := range map[string]*groupWatch{
		"another leader": {pid: cmd.Process.Pid, start: "not the start"},
		"seen gone":      {pid: cmd.Process.Pid, start: processStart(cmd.Process.Pid), last: groupGone},
	} {
		if reaped, _, killErr := killUntilReaped(env, group, make(chan error)); reaped || killErr != nil {
			t.Fatalf("%s: reaped %v, kill %v", name, reaped, killErr)
		}
		if n := kills.Load(); n != 0 {
			t.Fatalf("%s: killed %d times", name, n)
		}
		if group.look() != groupGone {
			t.Fatalf("%s: look %v, want gone", name, group.look())
		}
	}
}

// A run can be abandoned before RunTool has decided that its tool would not die,
// as when RunTool is slow to be scheduled. The store must not unlock the slot
// under that tool: it waits for the decision, keeps the lock the tool holds, and
// marks the slot before it returns. The job is cancelled only once RunTool waits
// on the tool, so the kill goes through the watch and not the late-Start path.
func TestAWedgeDecidedAfterTheRunIsAbandonedKeepsTheSlot(t *testing.T) {
	t.Parallel()
	s, _ := fixture(t, policy())
	s.env.bound = 100 * time.Millisecond
	var slow atomic.Bool
	s.env.kill = func(int) error {
		// The first kill takes longer than the run may, and no kill works.
		if slow.CompareAndSwap(false, true) {
			time.Sleep(500 * time.Millisecond)
		}
		return nil
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	waiting := make(chan struct{})
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error {
		ran := make(chan error, 1)
		go func() { ran <- RunTool(ctx, exec.Command("sh", "-c", "echo $$ > "+pidFile+"; exec sleep 28")) }()
		for openGroups(envFrom(ctx).groups) == 0 {
			select {
			case err := <-ran:
				return err // never waited on a tool; the test fails on waiting
			case <-time.After(5 * time.Millisecond):
			}
		}
		close(waiting)
		return <-ran
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	executed := make(chan error, 1)
	go func() { _, err := s.execute(ctx, j, false); executed <- err }()
	select {
	case <-waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("RunTool never started waiting on the tool")
	}
	pid := readPID(t, pidFile)
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	cancel()
	if err := <-executed; !errors.Is(err, ErrWedged) {
		t.Fatalf("got %v, want a wedge", err)
	}
	if _, ok := s.readWedge(); !ok {
		t.Fatal("no marker when the wedge was returned")
	}
	f, err := s.root.OpenFile("heavy.lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := tryLock(f); !errors.Is(err, ErrBusy) {
		t.Fatalf("the slot was unlocked under a running tool: %v", err)
	}
}

// With no start time for the leader there is nothing to pin the group's id, so
// the group cannot be shown ours. It gets the one kill every group got before
// the watch, and no more.
func TestAGroupWithNoStartTimeIsKilledOnce(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "36")
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var kills atomic.Int32
	env := toolEnv{bound: 300 * time.Millisecond, kill: func(int) error { kills.Add(1); return nil }}
	group := &groupWatch{pid: cmd.Process.Pid}
	if reaped, _, killErr := killUntilReaped(env, group, make(chan error)); reaped || killErr != nil {
		t.Fatalf("reaped %v, kill %v", reaped, killErr)
	}
	if n := kills.Load(); n != 1 {
		t.Fatalf("killed %d times, want once", n)
	}
	if group.look() != groupUnknown || !group.mayRun() {
		t.Fatalf("look %v, may run %v; want unknown and running", group.look(), group.mayRun())
	}
}

// A group whose leader is reaped stays ours only shortly after a look showed it
// ours: by the monotonic clock, not by how often the watch looks.
func TestAReapedLeadersGroupStaysOursOnlyBriefly(t *testing.T) {
	t.Parallel()
	pid, start, _ := orphanedGroup(t)
	recent := &groupWatch{pid: pid, start: start, last: groupOurs, seen: time.Now()}
	if got := recent.look(); got != groupOurs {
		t.Fatalf("seen ours just now: %v, want ours", got)
	}
	stale := &groupWatch{pid: pid, start: start, last: groupOurs, seen: time.Now().Add(-2 * continuity)}
	if got := stale.look(); got != groupUnknown {
		t.Fatalf("seen ours long ago: %v, want unknown", got)
	}
}

// A list of the members never makes a group gone: only kill(2) does. A group of
// only zombies is still there, still killed while it is ours, and may still run
// for the wedge decision, since a list cannot prove no member is running.
func TestAGroupOfZombiesIsThereAndMayRun(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "37")
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	pid := cmd.Process.Pid
	group := &groupWatch{pid: pid, start: processStart(pid)}
	if err := unix.Kill(pid, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !zombie(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d never became a zombie", pid)
		}
	}
	if got := group.look(); got != groupOurs {
		t.Fatalf("look %v at an unreaped zombie leader, want ours", got)
	}
	if !group.mayRun() {
		t.Fatal("a group of zombies was decided not running from a list")
	}
	reaped = true
	_ = cmd.Wait()
	if got := group.look(); got != groupGone {
		t.Fatalf("look %v once reaped, want gone", got)
	}
}

// A group whose members have all exited but are not yet reaped still counts as
// alive: only the kernel can prove a group gone, and it answers for zombies as
// for live members. Once they are reaped the group is gone.
func TestAGroupOfZombiesIsAliveUntilReaped(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "32")
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	start := processStart(pid)
	if !groupAlive(pid, pid, start) {
		t.Fatal("a running group is not alive")
	}
	if err := unix.Kill(pid, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// Nothing reaps it until Wait, so it stays a zombie.
	for deadline := time.Now().Add(5 * time.Second); !zombie(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d never became a zombie", pid)
		}
	}
	if !groupAlive(pid, pid, start) {
		t.Fatal("a group of zombies counts as gone")
	}
	reaped = true
	if err := cmd.Wait(); err == nil {
		t.Fatal("a killed sleep exited cleanly")
	}
	if groupAlive(pid, pid, start) {
		t.Fatal("a reaped group counts as alive")
	}
}

// openGroups counts the tool groups started and not yet decided.
func openGroups(g *toolGroups) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// exited waits up to five seconds for a process to exit, and reports whether it
// did. A zombie has exited: whether its new parent reaps it promptly, as a
// container's first process may not, is not the tool's doing.
func exited(t *testing.T, pid int) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if unix.Kill(pid, 0) != nil || zombie(pid) {
			return true
		}
	}
	return false
}

// zombie reports whether ps shows a process as a zombie.
func zombie(pid int) bool {
	state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(state)), "Z")
}

// readPID waits for a process to write its pid to a file and returns it.
func readPID(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
	}
	t.Fatalf("no pid in %s", path)
	return 0
}

// A marker whose leader pid now belongs to a different process, or that nobody
// can read, names nothing to wait for.
func TestStaleMarkersClear(t *testing.T) {
	t.Parallel()
	s, _ := fixture(t, policy())
	cmd := exec.Command("sleep", "25")
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	real := processStart(cmd.Process.Pid)
	if real == "" {
		t.Fatal("no start time for a running process")
	}
	for name, marker := range map[string]string{
		"leader pid reused":  fmt.Sprintf(`{"pid":%d,"pgid":%d,"start":"not the start","at":"x"}`, cmd.Process.Pid, cmd.Process.Pid),
		"group long gone":    `{"pid":2147483000,"pgid":2147483000,"at":"x"}`,
		"unreadable marker":  "heavy slot wedged: written by an older version",
		"marker with no pid": `{}`,
	} {
		if err := s.root.WriteFile(wedgeFile, []byte(marker), 0o600); err != nil {
			t.Fatal(err)
		}
		// The group is not ours, so only the live leader case can look alive.
		if _, err := s.Prune(time.Time{}); err != nil {
			t.Errorf("%s: slot refused: %v", name, err)
		}
		if _, err := s.root.Stat(wedgeFile); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: marker kept", name)
		}
	}
	// With the right start time the same marker is live, and refuses.
	live := fmt.Sprintf(`{"pid":%d,"pgid":%d,"start":%q,"at":"x"}`, cmd.Process.Pid, cmd.Process.Pid, real)
	if err := s.root.WriteFile(wedgeFile, []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prune(time.Time{}); !errors.Is(err, ErrWedged) {
		t.Fatalf("a live group did not refuse: %v", err)
	}
}

// running says whether a process is there and not a zombie. A killed tool whose
// parent is gone stays a zombie until init reaps it, and it holds nothing, not
// even the slot, so it counts as gone.
func running(pid int) bool {
	if unix.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat") // Linux only
	if err != nil {
		return true
	}
	i := strings.LastIndex(string(b), ") ")
	return i < 0 || len(b) <= i+2 || b[i+2] != 'Z'
}

// A tool must not outlive the workbench with the slot free. The test runs the
// workbench side in a child process, kills that process outright, and then looks
// for the tool: it may be gone, or it may be running with the slot still taken.
func TestToolKeepsTheSlotWhenTheWorkbenchDies(t *testing.T) {
	t.Parallel()
	if cache := os.Getenv("WORKBENCH_TEST_ORPHAN"); cache != "" {
		s, err := Open(cache)
		if err != nil {
			t.Fatal(err)
		}
		q, err := NewQueue(s, Policy{time.Minute, 1, time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		j := job()
		j.Run = func(ctx context.Context, _ *os.File) error {
			return RunTool(ctx, exec.Command("sh", "-c", "echo $$ > \"$WORKBENCH_TEST_PIDFILE\"; exec sleep 29"))
		}
		_, _ = q.Do(t.Context(), j, false)
		return
	}
	cache := t.TempDir()
	pidfile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestToolKeepsTheSlotWhenTheWorkbenchDies$")
	cmd.Env = append(os.Environ(), "WORKBENCH_TEST_ORPHAN="+cache, "WORKBENCH_TEST_PIDFILE="+pidfile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for range 500 {
		if b, err := os.ReadFile(pidfile); err == nil {
			if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the tool never started")
	}
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	s, err := Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for range 150 {
		lock, err := s.slot()
		if err == nil {
			// The slot is free, so the tool is gone or on its way out: the kernel
			// closes its descriptors a moment before it finishes exiting.
			for range 100 {
				if !running(pid) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if running(pid) {
				t.Fatal("the heavy slot is free while the orphaned tool still runs")
			}
			if err = releaseSlot(lock, false); err != nil {
				t.Fatal(err)
			}
			return
		}
		if !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Still busy after 3 s: the tool holds the slot, as it should on macOS.
	if !running(pid) {
		t.Fatal("the slot is held but the tool is gone")
	}
}

// Closing the queue, as the command line does on Ctrl-C, stops the tool and
// leaves no scratch file and no failure behind.
func TestCloseStopsTheToolAndStoresNothing(t *testing.T) {
	t.Parallel()
	s, q := fixture(t, policy())
	pidfile := filepath.Join(t.TempDir(), "pid")
	j := job()
	j.Run = func(ctx context.Context, _ *os.File) error {
		return RunTool(ctx, exec.Command("sh", "-c", "echo $$ > "+pidfile+"; exec sleep 28"))
	}
	done := make(chan error, 1)
	go func() { _, err := q.Do(t.Context(), j, false); done <- err }()
	var pid int
	for range 500 {
		if b, err := os.ReadFile(pidfile); err == nil {
			if pid, err = strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the tool never started")
	}
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	q.Close()
	if err := <-done; err == nil {
		t.Fatal("the job reported success after close")
	}
	for range 100 {
		if !running(pid) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if running(pid) {
		t.Fatal("the tool survived the close")
	}
	if _, err := s.Lookup(j.Key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an interrupted job left a result: %v", err)
	}
	path, _ := j.Path()
	if left, err := fs.ReadDir(s.root.FS(), path); err != nil || len(left) != 0 {
		t.Fatalf("scratch files left: %v %v", left, err)
	}
	if reason, err := s.Wedged(); err != nil || reason != "" {
		t.Fatalf("a clean stop marked the slot wedged: %q %v", reason, err)
	}
}

// Start can stall where no context reaches, as on a mount that does not answer.
// RunTool then returns when its context ends instead of waiting, and the child
// that Start makes late is killed as it arrives. Not parallel: it replaces the
// function that starts a process.
func TestRunToolReturnsWhileStartIsStuckAndKillsALateChild(t *testing.T) {
	entered, release, pids := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	startProcess = func(cmd *exec.Cmd) error {
		close(entered)
		<-release
		err := cmd.Start()
		if err == nil {
			pids <- cmd.Process.Pid
		}
		return err
	}
	t.Cleanup(func() { startProcess = func(cmd *exec.Cmd) error { return cmd.Start() } })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunTool(ctx, exec.Command("sleep", "60")) }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%v", err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("RunTool waited on a Start that was stuck")
	}
	close(release)
	pid := <-pids
	deadline := time.Now().Add(5 * time.Second)
	for unix.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = unix.Kill(-pid, unix.SIGKILL)
			t.Fatalf("the child that started late, %d, is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stallAfterStart makes startProcess fork the child and then stall, the shape of
// an exec on a mount that does not answer. It reports the child's pid and gives
// back the channel that lets Start return. Not parallel: it replaces the
// function that starts a process.
func stallAfterStart(t *testing.T) (pids <-chan int, release chan struct{}) {
	t.Helper()
	p, release := make(chan int, 1), make(chan struct{})
	startProcess = func(cmd *exec.Cmd) error {
		err := cmd.Start()
		if err == nil {
			p <- cmd.Process.Pid
		}
		<-release
		return err
	}
	t.Cleanup(func() { startProcess = func(cmd *exec.Cmd) error { return cmd.Start() } })
	return p, release
}

// A child that Start made before the context ended still holds the slot's lock,
// so the slot stays taken until the late path has killed it. Before the fix the
// store unlocked the slot as soon as RunTool returned, with the child alive.
func TestSlotStaysTakenWhileALateChildLives(t *testing.T) {
	pids, release := stallAfterStart(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- s.WithHeavySlot(ctx, func(ctx context.Context) error {
			return RunTool(ctx, exec.Command("sleep", "60"))
		})
	}()
	pid := <-pids
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	cancel()
	select {
	case err := <-finished:
		close(release)
		t.Fatalf("the slot was given up while a late child could exist: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := s.slot(); !errors.Is(err, ErrBusy) {
		t.Fatalf("the slot was free under a late child: %v", err)
	}
	close(release)
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if !exited(t, pid) {
		t.Fatalf("the late child %d is still running", pid)
	}
	if reason, _ := s.Wedged(); reason != "" {
		t.Fatalf("a killed late child marked the slot wedged: %q", reason)
	}
}

// A late child that survives its kill wedges the slot, as a running tool would.
func TestALateChildThatSurvivesWedgesTheSlot(t *testing.T) {
	pids, release := stallAfterStart(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	s.env.bound = 100 * time.Millisecond
	s.env.kill = func(int) error { return nil } // a tool that cannot be killed
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- s.WithHeavySlot(ctx, func(ctx context.Context) error {
			return RunTool(ctx, exec.Command("sleep", "60"))
		})
	}()
	pid := <-pids
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	cancel()
	close(release)
	if err := <-finished; !errors.Is(err, ErrWedged) {
		t.Fatalf("got %v, want a wedge", err)
	}
	if reason, _ := s.Wedged(); reason == "" {
		t.Fatal("a late child that survived did not mark the slot wedged")
	}
}
