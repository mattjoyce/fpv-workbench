# Code Quality Review: Propose and Explain

**Date:** 2026-12-19  
**Scope:** `internal/propose/`

## Scope & Strengths

**Files read:** All 19 production `.go` files in `internal/propose/` (`bars.go`, `explain.go`, `freshness.go`, `measure.go`, `payload.go`, `pending.go`, `place.go`, `propose.go`, `quality.go`, `record.go`, `records.go`, `records_events.go`, `records_finish.go`, `records_flights.go`, `records_match.go`, `records_payload.go`, `records_report.go`, `report.go`, `run.go`), plus supporting tests (`explain_test.go`, `kept_note_test.go`, `late_disarm_test.go`, `pending_test.go`, `quality_test.go`, `watermark_test.go`) and cross-package call sites in `internal/status/proposals.go` and `internal/anam/timeline.go`.

**What is solid:**
- **Determinism & canonicalization:** Payloads contain no raw floats (all numbers go through `wire.Num`), all JSONL lines pass through `wire.Canonical`, `time/tzdata` is embedded, and map-derived slices (`Carried`, `Assumptions`, `FlightModes`, `ClipPlacements`, `StaleSynced`, `ToResend`, `HeldOnAnam`, `NotFound`, `UnusedJudgement`, `qualityClips`) are explicitly sorted before rendering.
- **4.1b machine-default refresh vs. human-edit protection:** `refreshLateCrash` (`records_events.go:409-431`) checks every exact v1 machine-default field (`kind`, `severity`, `title`, `detail`, `note`, `inferred == true`, and `evidence == ["blackbox"]`) before refreshing a late-disarm crash under its existing ID, so any human edit blocks the refresh. `kept()` (`records_events.go:367-396`) accurately distinguishes human notes from earlier workbench default notes (`inferredByWorkbench`) and does not misreport refreshed fields as kept.
- **Schema & template validation:** `compile()` / `check()` (`record.go:44-99`) validates every line against live Anam JSON schemas with `AssertFormat()` enabled and verifies `meta.identity_template` with RFC 6901 pointer unescaping (`~1` before `~0`).
- **Pending file parsing:** `ReadPending` (`pending.go:26-98`) enforces header placement/uniqueness, source-to-type membership, duplicate-identity rejection, and exact `wire.Hash` matching against live facets.

---

## Findings

### 1. Missing `Source` and `Live()` filtering when matching or retiring facets from `b.facets.Entries`
- **File and line:**
  - `internal/propose/records_events.go:20-24` (`sessionEvents`)
  - `internal/propose/records_flights.go:94-99` (`heldFlights`)
  - `internal/propose/place.go:425-428` (`retire`)
  - `internal/propose/place.go:521-524` (`staleSynced`)
- **Severity:** `important`
- **What's wrong:** `liveIndex` (`internal/propose/pending.go:119-138`) is documented as the single ownership and ambiguity rule for builders and status, filtering `entries` to `e.Source == source && e.Live()`. However, `sessionEvents`, `heldFlights`, `retire`, and `staleSynced` iterate directly over `b.facets.Entries` (which includes entries from all Anam sources) and filter only by `e.Type`, without checking `e.Source` or `e.Live()`.
- **Concrete case where it breaks:**
  1. If another source (not `fpv-analysis`) holds a live `analysis.placement` for a blackbox log or recording of this session, `retire()` (`place.go:425-446`) treats it as an unplaced placement owned by `fpv-analysis` and writes a new `status: "unplaced"` line under `fpv-analysis` with that ID.
  2. If another source (not `fpv-records`) holds an `activity.flight` or `activity.flight-event` for this session with a distinct ID, `heldFlights()` / `sessionEvents()` matches the detected pack/event to the foreign-source entry, adopts its ID and judged fields in `settle()`, increments `Matched`, and then `diff()`/`predict()` (which checks `b.live` filtered to `SourceRecords`) predicts `OutcomeNew` — or if unmatched, `sessionEvents()` falsely reports the foreign event in `Records.NotFound`.

### 2. `explainPlacement` always leaves `rep.OnAnam` empty because it queries `recBuild.live`
- **File and line:** `internal/propose/explain.go:435-437` (with `internal/propose/records.go:263-268`)
- **Severity:** `important`
- **What's wrong:** In `explainPlacement`, `rep.OnAnam` is populated via `if e, ok := b.live[TypePlacement+"\x00"+id]; ok`. However, `b` is `*recBuild`, whose `readRecord()` (`records.go:263-268`) neither fetches `TypePlacement` from Anam (it requests only `TypeFlight, TypeEvent, TypeBlackbox, TypeRadio, TypeRecording`) nor indexes `fpv-analysis` entries (`b.live` is built with `liveIndex(got.Entries, SourceRecords)`). Consequently, the lookup can never succeed and `rep.OnAnam` is always `nil` for placements.
- **Concrete case where it breaks:** Explaining any `analysis.placement` that already exists live on Anam (for example, one whose `ExplainReport` shows `outcome: "unchanged"` or `outcome: "supersede"` with non-empty `changes`) produces a report with `on_anam` omitted/nil instead of the live Anam payload.

### 3. `retire()` retires all live clip placements as `no-partner` when `analysis.placement` is an unknown newer version
- **File and line:** `internal/propose/place.go:313-323` (`clipPlacements`), `internal/propose/place.go:425-446` (`retire`), and `internal/propose/place.go:480-489` (`retirement`)
- **Severity:** `important`
- **What's wrong:** When the live `analysis.placement` definition version is newer than `ClipPlacementVersion` (e.g. v3), `clipPlacements()` deliberately refuses to emit clip placements (`!b.clipVersionKnown()`, returning early without marking them in `b.placed`), while `recordings()` still records `b.state[recID] = "placed:" + best.Method` (`place.go:80`). When `retire()` runs next, every live clip placement on Anam for that recording has `b.placed[old.ID] == false`, `old.Target.Type == TypeRecording`, and `strings.HasPrefix(b.state[old.Target.ID], "placed:") == true`, causing `retirement()` (`place.go:484-486`) to return `ReasonNoPartner, true` and emit `status: "unplaced"` retirement lines for them.
- **Concrete case where it breaks:** Anam advances `analysis.placement` from v2 to v3 while holding live v2 clip placements for a session. Running `propose` on that session reports `"not written: the live analysis.placement is version 3, which this producer does not know (it knows 1 and 2)"` in `clip_placements`, yet appends `status: "unplaced", reason: "no-partner"` lines to the analysis JSONL that supersede and retire every live clip placement for the session.

### 4. `Pending.Fresh` silently fails to match `session_id` if passed a bare session name (unlike `ReadPending`)
- **File and line:** `internal/propose/freshness.go:199-208` (contrast with `internal/propose/pending.go:26,87`)
- **Severity:** `nit`
- **What's wrong:** `ReadPending(r, session, source)` requires a bare session name without the `"session:"` prefix (`headers["session"] != "session:"+session`). `Pending.Fresh(ctx, reader, current, session, source)` uses the same parameter name `session` and strips `"session:"` when constructing `folder` (`freshness.go:199`), which makes it appear to accept bare names, but lines 202 and 205 compare `p.SessionID == session` without normalizing the `"session:"` prefix. (The current caller in `internal/status/status.go:233` passes `r.AnamSession` which already includes `"session:"`, so `status` is currently unaffected.)
- **Concrete case where it breaks:** Any caller passing the same bare session name (e.g. `"2026-12-12-peace-park"`) to both `ReadPending` and `Fresh` will have `p.SessionID == session` evaluate to `false` for all `activity.flight` and `media.recording` facts, leaving `flights` empty. If a new flight or a manual event (with no `log_id`) is added to that session on Anam after the proposal's watermark, `Fresh()` returns `true` (fresh) instead of `false` (stale).
