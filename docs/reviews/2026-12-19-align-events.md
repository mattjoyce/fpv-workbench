# Code Quality Review: Align and Events

**Date:** 2026-12-19  
**Scope:** `internal/align/`, `internal/events/`

## Scope & Strengths

**Files read:**
- `internal/align/`: `align.go`, `pair.go`, `fit.go`, `place.go`, `verdict.go`, `clip.go`, `clipfit.go`
- `internal/events/`: `detect.go`, `rest.go`, `build.go`, `clip.go`, `radio.go`, `report.go`, `run.go`, `table.go`, `late_disarm_test.go`

**What is solid:**
- **Cross-architecture determinism:** Consistent `float64(a*b)` barriers in `fit.go` and `clipfit.go` prevent arm64 FMA vs amd64 rounding drift on tie-sensitive scores.
- **Topological flash ordering (`place.go`):** `flashOrder` and `flashGraph.cycleStart` correctly identify source SCCs in the condensation DAG to break dump-disagreement cycles deterministically without hoisting downstream nodes ahead of predecessors.
- **Clip clock/uncertainty geometry (`clip.go`, `clipfit.go`):** FFT zero-padding (`NextPow2(n+m)`), sign conventions between coarse/fine search, rate extrapolation distance (`max(0, -offset/rate) + overlapS/2/rate`), and shared-recorder clock inheritance with disagreement invalidation (`broken[k]`) are well structured.
- **Late-disarm continuity checks (`rest.go`):** Requiring `clean_end == "true"`, non-upright `arm.End`, zero throttle, complete accel/z, and checking `s.t[i]-s.t[i-1] > p.RestGapS` from `i = start` (which also catches clock gaps straddling `jolt + SettleS`) are well thought out.

---

## Findings

### 1. Late-disarm crash promotion misses the final incident when the group ends with a `Pull`
- **File and line:** `internal/events/detect.go:275-287`
- **Severity:** `important`
- **What's wrong:** `classify()` (`detect.go:370-398`) splits wide jolts (`WidthMs > p.PullWidthMs`) out of an incident group into separate `Pull` incidents, while still checking `lastJolt := jolts[end]` (the whole group's last jolt) so that a trailing wide jolt does not prevent the group's impact incident from being classified as an arm-ending `Crash`/`Landing`. The rung 4.1b promotion loop instead checks `inc.Class != Knock && inc.Class != Takeoff || inc.Jolts[len(inc.Jolts)-1].OffsetS != last` against `last := jolts[len(jolts)-1].OffsetS`. When the final jolt in the final group was split out as a `Pull`, the `Pull` fails the class check and the impact `Knock`/`Takeoff` fails the offset check, so neither is promoted.
- **Concrete case where it breaks:** An upright-start, clean-end arm has a sharp crash impact at `10.0 s` (width `20 ms`) followed by a wide tumble/skid pulse at `10.5 s` (width `200 ms > PullWidthMs=150`, within `GroupS=2 s`), then rests inverted at zero throttle until disarm at `30.0 s`. `classify()` produces `Knock` (`[10.0 s]`) and `Pull` (`[10.5 s]`). `Detect()` sets `last = 10.5`, skips both incidents, and leaves the crash as `Knock` (whereas disarming at `13.0 s` classifies the exact same incident as `Crash`).

### 2. Trailing sub-window (often 1 sample) in `series.rest()` bypasses window-median / RMS noise tolerance
- **File and line:** `internal/events/rest.go:34-68`
- **Severity:** `important`
- **What's wrong:** The windowing loop advances `b` until `s.t[b]-s.t[a] >= p.RestWindowS` (so `[a:b]` excludes `b`), then sets `a = b`. Whenever `s.t[n-1] - s.t[start]` is an exact multiple of `p.RestWindowS` (or slightly above one), the final iteration runs on a 1-sample (or few-millisecond) slice `[a:n]`. That degenerate tail window gets no median or RMS smoothing, contradicting `RestEvidence`'s contract ("ZMinG and ZMaxG bound window medians, not individual samples" and "Window medians tolerate motor vibration").
- **Concrete case where it breaks:** A 500 Hz log with impact at `10.0 s`, `SettleS = 2.0 s` (`s.t[start] = 12.000 s`), `RestWindowS = 0.25 s`, and clean disarm at `30.000 s` (`18.000 s = 72 * 0.25 s`). The final iteration evaluates `a = n-1, b = n` (1 sample). A single-sample vibration spike on that last frame (e.g., `gyro = 25 dps > StillGyroDPS = 20` or `acc = 1.25 g` on a tipped craft, or `z = 0.6 g` on an inverted craft) causes `rest()` to return `nil`, rejecting a valid late-disarm crash.

### 3. Context cancellation during the last file's load is missed in `align.run()`
- **File and line:** `internal/align/align.go:250-264`
- **Severity:** `important`
- **What's wrong:** `ctx.Err() != nil` is checked only before each `l.load(ev, kind)` call, not after the loop finishes (unlike `internal/events/run.go:157-161`, which explicitly guards this case). If `ctx` is cancelled while reading the final evidence file, `l.read` records `context.Canceled` as `StatusFailed` (`align.go:347-349`), the loop exits with `r.code == 0`, and `r.assemble()` runs full pairing and video `fitClips` (which does not take `ctx`).
- **Concrete case where it breaks:** Cancelling `ctx` while `l.tr.Read` is executing on the last file in `folder.Evidence()`. Instead of aborting with exit code `3` and `r.Error = "interrupted before the last file was read"`, `align.Run` proceeds to run `compute` and `fitClips` across all previously loaded files and returns exit code `1` (`Summary.Failed > 0`) with `r.Error == ""`.

### 4. Failed `evalRate` offsets in `refine()` pollute `scores[]` with `0.0`
- **File and line:** `internal/align/clipfit.go:394-411, 444-471`
- **Severity:** `pre-existing`
- **What's wrong:** `refine()` stores `scores[i] = f.r2` unconditionally, even when `evalRate` failed and returned `fineFit{}` (`f.n == 0, f.r2 == 0.0`). Both `subpixelOffset` (`clipfit.go:410`) and `curvature` (`clipfit.go:452-462`) consume those synthetic `0.0` entries as real `R²` measurements, and the argmax loop (`clipfit.go:399-407`) compares valid negative `r2` values against `0.0`.
- **Concrete case where it breaks:** Near an overlap boundary where shifting by a few milliseconds drops `regressors` below 8 frames (`f.n == 0`), `scores[i]` drops abruptly to `0.0`. (1) If `bi` is within `half = 8` steps of a failed offset, `curvature()` fits a parabola to the artificial cliff to `0.0`, inflating `c2` and underestimating `out.sigma` (and therefore `ClipPlacement.UncertaintyMs`). (2) If `fits[0].n == 0` and all valid offsets in the window have `r2 < 0` (possible under ridge + trimmed OLS), `bi` remains `0` and `refine()` returns `false` despite valid fits existing.

### 5. `Clips.Locate()` can fall back to `BasisRadioClock` on the same clip whose direct `BasisLog` fit rejected the event
- **File and line:** `internal/events/clip.go:107-137`
- **Severity:** `pre-existing`
- **What's wrong:** For a clip `cl` that has a direct placement `p` on `(at.File, at.Log)`, if the direct fit computes `t < 0` or `t > cl.durationS`, the inner loop finishes without returning and execution falls through to `if viaClock == nil && at.HasInstant` (`clip.go:124`) for the *same* clip `cl`, recomputing `t` from `cl.startMs` (which may come from a different log's placement).
- **Concrete case where it breaks:** Clip `C` is placed on both `log 1` and `log 2` with a `20 ms` spread (`cl.startMs` comes from `log 1`, which has lower chain uncertainty). An event at `OffsetS = 0` on `log 2` has `t = -0.005 s` under `C`'s direct fit to `log 2` (`p.OffsetMs = +5`), placing it 5 ms before `C` starts. Execution falls through to `viaClock` on `C` using `log 1`'s `cl.startMs`, computes `t = +0.015 s >= 0`, and attaches `C` with `BasisRadioClock` despite the direct fit contradicting it.

### 6. Unvalidated `time_us` in `newGyro()` (and `pair.go` / `radio.go`) corrupts integration and binary search on `traces.Missing`
- **File and line:** `internal/align/clipfit.go:67-75` (related: `internal/align/pair.go:26, 43`, `internal/events/radio.go:43`)
- **Severity:** `pre-existing`
- **What's wrong:** Unlike `events/detect.go:181-187`, `newGyro()` never checks `tc.Data[i] == traces.Missing` or non-monotonic timestamps before computing `g.t[i] = float64(v-tc.Data[0]) / 1e6`.
- **Concrete case where it breaks:** A blackbox log with a single row where `time_us == traces.Missing` (`math.MinInt64`) causes signed `int64` underflow in `v - tc.Data[0]`, producing a massive bogus `dt` that corrupts `g.ang[a][i]` for all subsequent samples and leaves `g.t` unsorted, breaking `slices.BinarySearch(g.t, t)` (`clipfit.go:108`) and `cursor.angle` (`clipfit.go:129-137`).

### 7. Truncation of `a.OffsetS * 1000` in event sorting can misorder events 1 ms apart
- **File and line:** `internal/events/report.go:222`
- **Severity:** `nit`
- **What's wrong:** `cmpInt(int64(a.OffsetS*1000), int64(b.OffsetS*1000))` truncates toward zero instead of rounding or comparing `float64` directly with `cmp.Compare`.
- **Concrete case where it breaks:** Two unplaced events (or two events with equal `AtMs`) in the same log at `OffsetS = 0.289` and `OffsetS = 0.290`. In IEEE-754 float64, `0.290 * 1000 == 289.99999999999994`, which truncates to `289`, comparing equal (`0`) to `0.289` and failing to sort `0.290` after `0.289`.

### 8. `Params.valid()` accepts `NaN` and `+Inf` float64 thresholds
- **File and line:** `internal/events/detect.go:70-78`
- **Severity:** `nit`
- **What's wrong:** `valid()` checks `p.JoltG <= 0`, `p.CountsPerG <= 0`, etc. In IEEE-754, `NaN <= 0` and `NaN < 0` are both `false`, and `+Inf` also passes.
- **Concrete case where it breaks:** Passing `Params{JoltG: math.NaN(), ...}` to `Detect()` passes validation and silently suppresses all jolt detection (`a >= NaN` is always `false`); `CountsPerG: math.Inf(1)` passes validation and zeroes all accelerations.
