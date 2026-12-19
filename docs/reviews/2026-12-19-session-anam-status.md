# Code Quality Review: Session, Anam, Wire, and Status

**Date:** 2026-12-19  
**Scope:** `internal/session/`, `internal/anam/`, `internal/wire/`, `internal/status/`

## Scope & Strengths

**Files read:**
- `internal/session/`: `session.go`, `folder.go`, `metadata.go`, `session.schema.json`, `classify_test.go`, `session_test.go`
- `internal/anam/`: `client.go`, `changes.go`, `definitions.go`, `errors.go`, `files.go`, `reader.go`, `timeline.go`, `changes_test.go`, `files_test.go`
- `internal/wire/`: `wire.go`, `wire_test.go`
- `internal/status/`: `status.go`, `proposals.go`, `text.go`, `proposals_test.go`
- Cross-checked contracts in `internal/propose/pending.go`, `internal/propose/freshness.go`, `internal/resolver/resolver.go`, `internal/config/check.go`

**What is solid:**
- **`internal/wire`:** `Num`, `Fixed`, `Round`, `Repr`, `FSum`, `Sum`, `Canonical`, `Hash`, and `NoFloats` are clean, well-scoped, and verified against CPython bit-identical test tables. `Canonical` preserves exact numeric lexemes via `json.Decoder.UseNumber()`, rejects trailing tokens, disables HTML escaping, and sorts object keys deterministically.
- **`internal/session`:** Root confinement via `os.OpenRoot`, rejection of symlinks/non-regular files in both `readMetadata` (`Lstat`) and `inventory` (`d.Type().IsRegular()`), deterministic sorted error reporting in `missingEvidence`, and defensive slice/map cloning on `Folder`, `Snapshot`, and `Metadata` accessors.
- **`internal/anam`:** Token hygiene is carefully designed (no redirects, no proxy, per-call token reads, redaction of server-controlled text on authenticated errors, fail-closed `Echoes`). Watermark pinning in `read.pin` and strict receipt page continuity checks (`Hash`, `Offset`, `ReturnedCount`, `TotalCount`, empty-page guard) prevent silent truncation or cross-watermark mixing.
- **`internal/status`:** Read-only discipline (never mutates cache or data root), value-returning source goroutines that cannot race with `Report` after abandonment, and fail-closed proposal handoff (`Send` cleared whenever any proposal file is `stale` or `unknown`).

---

## Findings

### 1. `Holdings` unmarshals non-file fact types into `filePayload` and discards the result
- **File and line:** `internal/anam/files.go:57-66` (with `filePayload` at `internal/anam/files.go:31-39`)
- **Severity:** `important`
- **What's wrong:** `Reader.Holdings` calls `live[filePayload](ctx, rd, typ, window{})` for all seven types (`activity.flight.betaflight`, `activity.flight.edgetx`, `media.recording`, `analysis.placement`, `media.video-quality`, `activity.flight`, `activity.flight-event`), even though lines 64–66 immediately `continue` without reading `it.p` for the last four types. Unlike `Reader.Facets` (`internal/anam/reader.go:269-287`), this couples four non-file fact schemas to `filePayload`'s field types (`id`, `path`, `sha256` as strings; `file` as an object).
- **Concrete case where it breaks:** If any live facet of `analysis.placement`, `media.video-quality`, `activity.flight`, or `activity.flight-event` anywhere in the ledger (e.g., from another session, producer, or future schema revision) has a `"file"` field that is a JSON string (such as `"file": "VID00001.MOV"`) or a non-string `"path"`/`"sha256"`/`"id"`, `json.Unmarshal(e.Payload, &p)` in `live[filePayload]` fails and aborts the entire `Holdings` call with `ErrUnexpected`. That leaves both the `on_anam` column and `proposals` in `status` as `unknown` (exit code 3) even though `Holdings` never inspects `filePayload` for those types.

### 2. `checkFreshness` runs full historical `FacetsAt` scans for already-unchanged proposal files, which can time out and block pending files
- **File and line:** `internal/status/proposals.go:131-142` and `internal/status/proposals.go:164-174`
- **Severity:** `important`
- **What's wrong:** `checkFreshness` calls `f.pending.Fresh(...)` unconditionally on every proposal file in `view.files` (ordered `fpv-analysis` before `fpv-records`) before `Predict` is run. For a file whose facts are all already admitted (`counts.New + counts.Supersede == 0`), `markProposals` ignores `WatermarkMatches` when deciding the verdict (`ready` / `unchanged`), yet a `freshErr` still forces the file to `Unknown` (line 164) and wipes `r.Proposals.Send` for all subsequent files (exit code 3). Because `Fresh` calls `reader.FacetsAt` for both sides of every intervening ledger event `(headerW, currentW]`, an old admitted `fpv-analysis` file can burn the entire remaining `sourceCtx` deadline on historical reads it does not need.
- **Concrete case where it breaks:** A session has an already-admitted `workbench-<session>-fpv-analysis.jsonl` with header `watermark: 100` (all facts unchanged) and a newly generated `workbench-<session>-fpv-records.jsonl` with header `watermark: 300` (current head `W = 300`). `checkFreshness` runs `Fresh` on `fpv-analysis.jsonl` first, issuing `FacetsAt` across 200 intervening events (~6–7 timeline requests per uncached watermark) under the remaining `opt.Deadline`. When `sourceCtx` expires mid-scan, `fpv-analysis.jsonl` gets `freshErr = context.DeadlineExceeded`, `markProposals` marks it `unknown` and clears `Send`, blocking the fresh `fpv-records.jsonl` handoff and exiting 3.

### 3. `linked` in `ReadSnapshot` inserts empty IDs into join maps, causing false-positive joins
- **File and line:** `internal/anam/reader.go:177-192` (used by `events`, `recordings`, `blackbox`, `findings` at `internal/anam/reader.go:194-219`)
- **Severity:** `important`
- **What's wrong:** `linked` unconditionally adds `it.p.ID`, `r.RecordingID`, and `a.LogID` to `l.flights`, `l.recordings`, and `l.logs` without guarding against empty strings (contrast `internal/propose/freshness.go:205,212,217`, which explicitly checks `!= ""`).
- **Concrete case where it breaks:** If a live `activity.flight` for the session contains an arm entry without `log_id` (e.g., `{"id":"flight:1","session_id":"session:x","arms":[{}]}`), `l.logs[""]` is set to `true`. `rd.blackbox` (`reader.go:206`: `named[p.ID]`) then matches every live `activity.flight.betaflight` facet across all sessions whose payload omits `"id"` or has `"id":""`, pulling unrelated facts into the session snapshot. The same applies to empty `recording_id` or empty flight `id` for recordings, events, and findings.

### 4. `status.Run` and `start` ignore caller `ctx` cancellation and shorter caller deadlines while waiting in `config.Within`
- **File and line:** `internal/status/status.go:191` and `internal/status/status.go:307-316`
- **Severity:** `important`
- **What's wrong:** `config.Within` (`internal/config/check.go:39-55`) waits solely on `time.NewTimer(d)` and does not observe `ctx.Done()`. At `status.go:191`, `readLocal` is wrapped in `config.Within("data root", opt.Deadline, ...)` without passing `ctx` at all. At `status.go:307-316`, `start` passes a derived `rctx` to `read`, but still waits `d + grace` in `config.Within` (and `proposalDone` at line 229 ignores `rctx` entirely).
- **Concrete case where it breaks:** A caller invokes `status.Run(ctx, cfg, name, Options{})` (default 30s `Deadline`) with a `ctx` that has a 2s timeout or is canceled via SIGINT while `cfg.DataRoot` or `cfg.CacheDir` is on a stalled mount (or a proposal file is a blocked FIFO). `Run` ignores the canceled `ctx` and blocks for the full 30s (at line 191) or 30.25s (at line 312) before returning.

### 5. `split` on an unpinned first-request `413` can fail spuriously if head advances before the first `200 OK` leaf
- **File and line:** `internal/anam/timeline.go:119-121` and `internal/anam/timeline.go:139-165`
- **Severity:** `pre-existing`
- **What's wrong:** `read.pin` only runs on a `200 OK` response (`timeline.go:129`). If the very first timeline request of a snapshot (`r.pinned == false`) returns `413`, `r.w` remains unpinned across recursive `split` calls until the first `200 OK` leaf pins `r.w` to whatever head is active then. If a write of that type lands between the initial `413` and that first `200 OK` leaf, the sum of the two halves at the new `W` disagrees with `f.TooLarge.Matched` from the earlier `W`, causing `split` to fail at line 161 with `ErrUnexpected`. (It fails closed rather than returning inconsistent data.)
- **Concrete case where it breaks:** `Reader.Facets(ctx, "activity.flight.betaflight")` makes its first unpinned request at head `W = 100`, receiving `413` with `too_large.matched = 500`. Before the left half `[rootFrom, mid)` executes, a new blackbox fact is admitted (`W = 101`). The left half pins `r.w = 101`, both halves return 501 total entries at `W = 101`, and `split` fails with `the halves of a activity.flight.betaflight window hold 501 entries, Anam counted 500`.

### 6. `startFreshness` clamps timeout to `1ms` if `ctx` has no deadline
- **File and line:** `internal/status/proposals.go:124-125`
- **Severity:** `nit`
- **What's wrong:** `deadline, _ := ctx.Deadline()` ignores `ok`. Safe today because `status.Run` always constructs `sourceCtx` with `context.WithTimeout`, but if `startFreshness` is ever called with a context without a deadline, `time.Until(time.Time{})` is negative and `max(..., time.Millisecond)` silently clamps the freshness timeout to `1ms`.
- **Concrete case where it breaks:** Any future caller or unit test passing `context.Background()` to `startFreshness` gets an immediate 1 ms timeout and `unknown` proposal freshness.

### 7. `readLocal` misclassifies a non-directory `data_root` as exit code 2 instead of exit code 3
- **File and line:** `internal/status/status.go:196-200`, `internal/status/status.go:345-352`, and `internal/session/folder.go:39-45`
- **Severity:** `nit`
- **What's wrong:** `readLocal` only checks `_, err := statRoot(dataRoot)` without verifying `info.IsDir()`. If `dataRoot` exists as a regular file, `statRoot` succeeds, `session.ReadFolder` fails at `os.OpenRoot(dataRoot)` with `syscall.ENOTDIR`, and `session.classify` (`folder.go:41`) intentionally exempts `ENOTDIR` from `ErrUnreadable`. `status.Run` therefore leaves `r.code = 2` (caller input error) instead of `3` (data root dependency error).
- **Concrete case where it breaks:** `cfg.DataRoot` points to an existing regular file instead of a directory. `status.Run` returns `ExitCode() == 2` ("unknown session or invalid evidence") rather than `3` ("data root dependency failed").

### 8. `Client.transportError` reports `c.timeout + c.margin` even when a shorter caller `ctx` deadline expired
- **File and line:** `internal/anam/client.go:141-143` and `internal/anam/client.go:167-170`
- **Severity:** `nit`
- **What's wrong:** `fetch` always sets `Anam-Timeout` to `c.timeout` and `transportError` always formats `Detail` as `"no answer within " + (c.timeout + c.margin).String()`, even when the caller's `ctx` had a shorter remaining deadline (for example, `startFreshness` in `internal/status/proposals.go:125`).
- **Concrete case where it breaks:** `Client` is configured with `DefaultTimeout` (10s, `margin` 2s) and `status.Run` calls `startFreshness` with 500ms remaining on `sourceCtx`. When the 500ms deadline fires, `transportError` reports `no answer within 12s`, misstating the actual timeout bound.
