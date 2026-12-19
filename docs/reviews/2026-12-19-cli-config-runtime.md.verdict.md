# Verdict: 2026-12-19-cli-config-runtime.md

- 2026-12-19 [opus] Audit of the review at main 5634b0a. I read the code from `git archive origin/main` into a temp directory and ran throwaway tests there. Those tests are deleted. No code or review file was edited.

| # | Title | Verdict | Severity | Reason | Minimal fix |
|---|-------|---------|----------|--------|-------------|
| 1 | Late child after ctx cancel during `cmd.Start` | PARTLY | warning | Proven: the slot can be taken again while the late child, which holds the lock fd, is still alive. The late path kills once and never marks a wedge. Not shown: the reuse of an unrelated fd. A Start after the lock is closed just runs the child without fd 3. | Call `env.groups.started()` before the Start goroutine. Call `ended(nil)` if Start fails. In the ctx-done path, the late goroutine runs `killUntilReaped` and `mayRun`, then calls `ended(wedge)`. |
| 2 | `Queue.Do` accepts a job for an already-cancelled ctx | CONFIRMED | info | Proven: with a pre-cancelled ctx, 26 of 200 `Do` calls ran their job. The result is still cached, and in the CLI `Close` cancels it. | Put `if err := ctx.Err(); err != nil { own.settle(); return Manifest{}, err }` before the select at queue.go:159. |
| 3 | `writer.sweep` deletes a concurrent writer's temp file | CONFIRMED | info | Proven: with 4 goroutines writing one target, 459 of 1200 writes failed with `renameat ... no such file`. The target stayed whole and the failure is loud (exit 3). Two concurrent proposes of one session are rare. | Sweep only temp files older than some age (mtime, for example 10 min), or only those whose pid field is not a live process. |
| 4 | `quality` returns 1 and drops `issues` when `Analyze` fails | CONFIRMED | info | quality.go:126-128 returns `1, err` and drops any earlier exit 3 and the per-clip issues. It can happen: `PictureClip` does not check fps > 0 or finite measures, but `Analyze` (breakup.go:212-231) does. One bad clip also aborts the whole report. | `return max(code, 1), errors.Join(append(issues, err)...)`. Better: validate each clip before `Analyze` and pass failures to `record`. |
| 5 | `doctor.runAll` ignores ctx while a probe hangs | CONFIRMED | info | `config.Within` (check.go:39-55) selects only on its timer and `done`. The wait is bounded at 5.25 s. A second Ctrl-C kills the process at once, because main.go:30 calls `stop()` after the first. | In the collect loop of `runAll`, also select on `ctx.Done()` and fill the rows still missing as cancelled. |
| 6 | `status` usage still lists the per-file `proposed` column | CONFIRMED | info | `status.File` (status.go:80-90) has no proposed field. Card 2.4b's narrative says "Removed the per-evidence proposed column". main.go:75-76 still lists it. | Change the usage line to "per file: extracted, aligned, on Anam; per session: proposals waiting for fpv". |

## Notes

**#1.** The test `TestAuditSlotFreedWhileLateChildAlive` stubbed `startProcess` to fork and then stall, which is the shape of an exec on a hung mount. `WithHeavySlot` returned `context canceled`. Then `store.slot()` succeeded while `sleep 60` was alive with the inherited lock. The flock `LOCK_UN` in `releaseSlot` (tool_unix.go:35) frees the open file description the child shares. That breaks the guarantee in the RunTool comment at tool_unix.go:45-49. The root cause is that `groups.started()` runs at tool_unix.go:99, after `<-started`, so `settled()` (store.go:392, heavy.go:21) sees no open group.

A second test closed the slot before Start ran. Start returned nil and the child started cleanly. After Close, `Fd()` gives -1 and the child closes that slot. The "unrelated fd" case needs a stall between collecting the fd and forking, and I did not reproduce one. The real harm is small, because a child stuck in exec does no heavy work. The gap is that a child that survives the single `killGroup` is never marked wedged.

With the fix, the deferred `settled()` blocks until the stalled Start returns. That is correct: the slot should stay taken while a child may exist.

**#2.** serve/remux.go:79 waits on `<-released`, so a request whose context was cancelled before `Do` can still hold its handler until the job finishes. This is the same cost as a client leaving just after acceptance, which queue.go:144-145 accepts as the design.

**#3.** The doc comment at writer.go:258-259 means "an earlier run". Nothing serialises two live writers.

**Lenses.** For each finding I traced the claimed failure (root-cause chain) and then attacked the claim (adversarial). For #1 and #3 I asked whether the harm is reachable in this deployment. That is what moved #1 from important to warning and #3 to info.
