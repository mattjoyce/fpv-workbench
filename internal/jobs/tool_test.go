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
	env := toolEnv{bound: 5 * time.Second, kill: func(pgid int) error {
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
	// Wait returned, so the child has exited; its new parent reaps it.
	for deadline := time.Now().Add(5 * time.Second); unix.Kill(child, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the child %d is still there", child)
		}
	}
}

// A group whose members have all exited but are not yet reaped holds nothing:
// no lock, no pipe, no CPU. So it is not alive, and a tool that left only
// zombies does not wedge the slot. kill(2) cannot tell: Linux answers for such
// a group as for a live one, and macOS refuses it with EPERM.
func TestAGroupOfZombiesIsNotAlive(t *testing.T) {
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
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if err == nil && strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d never became a zombie: %q %v", pid, state, err)
		}
	}
	if groupAlive(pid, pid, start) {
		t.Fatal("a group of zombies counts as alive")
	}
	reaped = true
	if err := cmd.Wait(); err == nil {
		t.Fatal("a killed sleep exited cleanly")
	}
	if groupAlive(pid, pid, start) {
		t.Fatal("a reaped group counts as alive")
	}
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
