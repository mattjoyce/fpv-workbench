# Code Quality Review: CLI, Config, and Runtime

**Date:** 2026-12-19  
**Scope:** `cmd/workbench/`, `internal/config/`, `internal/jobs/`, `internal/resolver/`, `internal/writer/`, `internal/doctor/`, `internal/hygiene/`

## Scope & Strengths

**Files read:**
- `cmd/workbench/`: `main.go`, `align.go`, `aligned.go`, `cache.go`, `clean.go`, `config.go`, `doctor.go`, `events.go`, `explain.go`, `extract.go`, `propose.go`, `quality.go`, `serve.go`, `status.go`
- `internal/config/`: `config.go`, `check.go`, `config.schema.json`
- `internal/doctor/`: `doctor.go`, `space_unix.go`, `space_other.go`
- `internal/hygiene/`: `coords.go`
- `internal/jobs/`: `env.go`, `heavy.go`, `platform_darwin.go`, `platform_linux.go`, `platform_other.go`, `prune.go`, `queue.go`, `reader.go`, `scratch.go`, `slot.go`, `store.go`, `tool_unix.go` (plus `tool_test.go`)
- `internal/resolver/`: `resolver.go`
- `internal/writer/`: `writer.go` (plus `writer_test.go`)

**What is solid:**
- **Hung-mount isolation (`config.Within`):** Filesystem probes in `config`, `doctor`, and `writer.New` run under explicit deadlines so a dead NAS mount cannot hang one-shot commands.
- **Cache safety (`config`, `jobs`):** `config.Load` checks both lexical containment (`within`) and file-identity containment (`os.SameFile` after `EvalSymlinks`) to keep `cache_dir` outside `data_root`, and returns `*UnprovenCacheError` without a cache path when containment cannot be proved. `jobs.Store` refuses remote filesystems before `MkdirAll`, uses `os.OpenRoot` confinement, requires the `.fpv-workbench-cache` marker before `Prune`, and verifies output SHA-256 + byte length on cache hits.
- **Process-group & wedge handling (`jobs`):** `groupWatch` uses leader start-time pinning + monotonic continuity to avoid signaling recycled PGIDs, `ownership` cleanly defers `Job.Release` until both the dispatcher and any abandoned `Run` goroutine finish, and `Store.settle`/`publish` syncs files and directory metadata around atomic renames.
- **Secret hygiene (`config`, `doctor`):** `anam_url` rejects credentials at schema level and is redacted in validation errors; `CheckToken` never reads token bytes; `doctor` validates Anam's daemon version shape and checks `c.Echoes(version)` before printing it.
- **CLI contract (`cmd/workbench`):** Consistent JSON error reports and 0/1/2/3 exit-code mapping across subcommands, plus clean `signal.NotifyContext` handling in `main.go`.

---

## Findings

### 1. Use-after-close of `heavy.lock` and untracked late child when `ctx` cancels during `cmd.Start`
- **File and line:** `internal/jobs/tool_unix.go:63-94` (interacting with `internal/jobs/store.go:392` and `internal/jobs/heavy.go:25`)
- **Severity:** `important`
- **What's wrong:** `RunTool` appends `env.lock` to `cmd.ExtraFiles` (line 64) and runs `startProcess(cmd)` in a goroutine (lines 71-80), but does not register the launch with `env.groups.started()` until line 99 (after `<-started`). If `ctx.Done()` fires before `startProcess(cmd)` returns (lines 86-94), `RunTool` spawns an untracked cleanup goroutine and immediately returns `ctx.Err()`. Its caller (`Store.execute` or `Store.WithHeavySlot`) then sees `groups.settled() == nil` and executes `releaseSlot(lock, false)`, which calls `unix.Flock(fd(lock), unix.LOCK_UN)` and `lock.Close()` while `cmd.Start()` is still concurrently running with `lock` in `cmd.ExtraFiles`. In addition, the late-arrival goroutine only calls `killGroup` once without `groupWatch`/`killUntilReaped` and never writes `heavy.wedged` if the child survives `SIGKILL`.
- **Concrete case where it breaks:** A queued job or `WithHeavySlot` operation calls `RunTool(ctx, cmd)` and `ctx` times out or receives `SIGINT` while `cmd.Start()` is stalled (e.g., loading a binary under heavy I/O or a slow mount). `RunTool` returns immediately and `Store.execute` unlocks and closes `heavy.lock`:
  1. If `lock.Close()` runs before `cmd.Start()` forks, `cmd.Start()` either fails with `EBADF` or—in long-lived `workbench serve`—inherits a reused fd belonging to an unrelated open file/socket.
  2. If `cmd.Start()` forked just before `releaseSlot` ran, `unix.Flock(fd, LOCK_UN)` unlocks the shared open file description, releasing the heavy slot while the late child is still running (and if that child survives the single `killGroup`, the slot is never marked wedged).

### 2. `Queue.Do` can enqueue and run a heavy job for an already-canceled context
- **File and line:** `internal/jobs/queue.go:159-171`
- **Severity:** `important`
- **What's wrong:** `Queue.Do` does not check `if err := ctx.Err(); err != nil` before entering the `select` at line 159. When `ctx` is already canceled and the worker goroutine is idle waiting on `q.requests`, Go's `select` chooses pseudo-randomly between `q.requests <- r` and `<-ctx.Done()`. Because accepted jobs run under the queue's background context (not the caller's `ctx`), an already-canceled caller can still launch an uncached job.
- **Concrete case where it breaks:** An HTTP handler in `workbench serve` whose client already disconnected (or a CLI command whose `ctx` was canceled by `SIGINT`) calls `q.Do(ctx, job, false)` on a cache miss while the worker is idle. Roughly 50% of the time `q.requests <- r` is selected: `Do` returns `ctx.Err()` at line 176, while the worker acquires `heavy.lock` and runs `ffmpeg`/`blackbox_decode` for up to `policy.Timeout` (default 10m), blocking subsequent jobs.

### 3. `writer.Writer.Write` `sweep` deletes live temp files of concurrent writers
- **File and line:** `internal/writer/writer.go:193-220, 260-273`
- **Severity:** `important`
- **What's wrong:** `Writer.Write` does not serialize writers to the same target directory, yet after renaming its own temp file it calls `sweep(root, dir, file, tmp)` (line 219), which removes every entry in `dir` matching `"." + file + ".tmp-*"` except `tmp` (lines 267-272). Unlike `jobs.Store.sweepTemp` (which runs while holding `heavy.lock`), `writer.sweep` has no lock and cannot distinguish an abandoned temp file from one actively being written by another process.
- **Concrete case where it breaks:** Two `workbench propose <session>` processes run concurrently against the same session and output root when the proposal content has changed. Process A creates `.workbench-<session>-<source>.jsonl.tmp-<pidA>-<randA>` and Process B creates `...tmp-<pidB>-<randB>`. Process A finishes `root.Rename(tmpA, rel)` and runs `sweep`, deleting Process B's `tmpB` while Process B is still writing or syncing it. Process B then hits `root.Rename(tmpB, rel)` (line 206) and fails with `ENOENT`.

### 4. `quality` downgrades exit code from `3` to `1` if `quality.Analyze` fails after a dependency error
- **File and line:** `cmd/workbench/quality.go:95-99, 126-130`
- **Severity:** `nit`
- **What's wrong:** During the per-clip loop, `record` escalates `code` via `max(code, qualityReadCode(e))` (so a dependency error sets `code = 3`) and collects `issues`. However, if `quality.Analyze(clips, r.Params)` returns an error at line 127, `readQuality` returns `1, err` directly, overwriting `code` and discarding `issues`.
- **Concrete case where it breaks:** A session has one clip whose cache read fails with `extract.ErrCache` or `extract.ErrNoFFmpeg` (setting `code = 3`) and another clip that causes `quality.Analyze` to return an error. `workbench quality` exits `1` instead of `3` (dependency failure) and drops the dependency error from `r.Error`.

### 5. `doctor.runAll` ignores context cancellation while a non-context probe is blocked
- **File and line:** `internal/doctor/doctor.go:162-177`
- **Severity:** `nit`
- **What's wrong:** `runAll` wraps each probe in `config.Within(p.what, d+grace, ...)`, which only selects on its own timer and `done` channel—not `ctx.Done()`. For probes that ignore `pctx` (`dataRoot`, `tokenFile`, `cache`), canceling `ctx` does not unblock `runAll` until `d + grace` (5.25s) elapses.
- **Concrete case where it breaks:** Running `workbench doctor` against a hung NAS mount and pressing `Ctrl-C` immediately: the process does not exit until the 5.25s `config.Within` timer expires on the `dataRoot` probe.

### 6. `status` usage text still lists the removed per-file `proposed` column
- **File and line:** `cmd/workbench/main.go:75-76`
- **Severity:** `nit`
- **What's wrong:** The `usage` string describes `status <session> [--json]` as `per file: extracted, aligned, proposed, on Anam`, even though rung 2.4b removed the per-evidence `proposed` column in favour of the top-level proposals section.
- **Concrete case where it breaks:** Running `workbench --help` gives agents/users an outdated description of `status` output.
