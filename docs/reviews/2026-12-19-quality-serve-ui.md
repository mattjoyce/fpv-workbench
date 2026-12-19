# Code Quality Review: Quality, Serve, and UI

**Date:** 2026-12-19  
**Scope:** `internal/picture/`, `internal/quality/`, `internal/serve/`, `internal/serve/static/`

## Scope & Strengths

**Files reviewed:**
- `internal/picture/`: `picture.go`, `trace.go`
- `internal/quality/`: `breakup.go`, `lanes.go`, `picture.go`, `summary.go`
- `internal/serve/`: `bundle.go`, `cache.go`, `flights.go`, `handlers.go`, `lanes.go`, `listen.go`, `refresh.go`, `remux.go`, `serve.go`, `session.go`, `telemetry.go`, `video.go`, `view.go`
- `internal/serve/static/`: `embed.go`, `index.html`, `app.css`, `lanes.js`, `app.js`

**What is solid:**
- **`internal/picture/` & `internal/quality/`:** Careful dimension/overflow/slice-length validation, `NaN`/`Inf` rejection in `validateParams`/`validateClip`, `max(0, ...)` variance clamping, strict `>` comparisons that behave cleanly under zero MAD / zero saturation baselines, exact integer rational-clock arithmetic, and explicit `float64(...)` rounding to avoid FMA divergence across architectures.
- **`internal/serve/` concurrency & media serving:** Immutable `View` snapshots swapped via `atomic.Pointer`, single-flight remux coalescing (`flights.go` + `remux.go`) that outlives cancelled clients and waits for queue release before freeing the key, digest verification of copied clips before `ffmpeg` runs, `http.ServeContent` range/conditional/HEAD handling on cached videos, weak ETag matching on `/api/v2/lanes`, and `resolver.Evidence` path-containment checks.
- **Recent UI additions (PR #42 & PR #43) and `lanes.js`:** Playback-rate persistence sets both `defaultPlaybackRate` and `playbackRate`, validates stored values against `<option>`s, and guards `localStorage`. The stick overlay cleanly handles letterboxing (`pictureRect`), DPR scaling, `stickKey` memoization, `Number.isFinite` clamping, `blur()` on toggle, and modifier-key exclusion on `G`. `lanes.js` avoids `innerHTML` entirely and properly aborts stale fetches via `AbortController` + generation counter.

---

## Findings

### 1. Stale `loadPack()` fetch overwrites `tele` before checking the cancellation guard
- **File and line:** `internal/serve/static/app.js:208-209`
- **Severity:** `important`
- **What's wrong:** `loadPack(f)` assigns `tele = { bb: bb.filter(Boolean), tx: tx.filter(Boolean) }` (without `tele.flat`) **before** checking `if (pack !== f) return;`. A slow earlier `loadPack` that finishes after a newer pack has already loaded wipes out `tele.flat` and replaces `tele` with stale pack data, then returns early without rebuilding charts.
- **Concrete case where it breaks:** User scrubs to pack 1 (triggering slow `/api/bb` or `/api/tx` requests), then scrubs to pack 2 before pack 1's requests finish. Pack 2 loads and sets `tele.flat`. When pack 1's `loadPack` resolves, line 208 overwrites `tele` without `.flat` and line 209 exits. `sticksNow()` immediately returns `null` (gimbals dim permanently), `readout()` blanks all values and sparklines, and switching to focus mode (`F`) or seeking in focus mode throws `TypeError: Cannot read properties of undefined (reading 'bb')` in `focusData()`.

### 2. Unparseable or empty `at` timestamp collapses `lanes.js` timeline to year 0001
- **File and line:** `internal/serve/view.go:136-139`; `internal/serve/static/lanes.js:43-52`
- **Severity:** `pre-existing`
- **What's wrong:** `instant(s)` ignores the `time.Parse(time.RFC3339Nano, s)` error and returns `float64(t.UnixMicro()) / 1e6`. For an empty or unparseable timestamp, `time.Time{}.UnixMicro() / 1e6` is `-62135596800` (year 0001). `lanes.js` pushes every `source.start` into `starts` and computes `t0 = Math.min(...starts)` without validating `source.start`.
- **Concrete case where it breaks:** If a session bundle includes any recording, blackbox, or radio fact with an empty or malformed `at` string (e.g., an unplaced recording), `t0` becomes `-62135596800`, `t1 - t0` spans ~2,026 years, and every valid lane is squashed into a single pixel column at the right edge of the 2000 px canvas.

### 3. Unescaped Anam/session/event/finding text interpolated into `innerHTML` (XSS & DOM corruption)
- **File and line:** `internal/serve/static/app.js:530, 543-545, 626-627, 695-697, 787`
- **Severity:** `pre-existing`
- **What's wrong:** Free-text fields from Anam facts (`s.title`, `site?.name`, `s.site_id`, `s.summary`, `s.conditions`, `s.note`, `f.title`, `f.statement`, `e.title`, `e.label`), recording filenames (`name`), and startup error messages (`e`) are interpolated directly into `innerHTML` / `insertAdjacentHTML` without HTML escaping.
- **Concrete case where it breaks:** Any Anam session note, condition, or finding containing `<img src=x onerror=...>` executes arbitrary JavaScript in the explorer origin; even benign text like `conditions: "wind < 10 kt"` or a filename containing `&` or `<` truncates or corrupts the rendered HTML/SVG in `drawNotes()` or `drawClipRow()`.

### 4. `drawClipRow()` enters an infinite loop if `rec.duration_s` is missing (`undefined`), and `drawStrip()`/`drawClipRow()` divide by zero on zero-duration or empty sessions
- **File and line:** `internal/serve/static/app.js:577-579, 600-604, 609, 618-621`
- **Severity:** `pre-existing`
- **What's wrong:** Unlike `refAt` (line 46) and `recAt` (line 138), which guard `r.duration_s || 0`, `drawStrip` and `clipSpan`/`drawClipRow` use `r.duration_s` directly. If `rec.duration_s` is `undefined`, `c1 = rec.start + undefined` evaluates to `NaN`, making the loop exit test `if (abs > c1) break;` (line 619) always `false` — an infinite loop. Similarly, `rec.duration_s === 0` gives `c1 - c0 === 0` (division by zero in `X`), and a session with no flights and no recordings gives `t0 = Infinity`, `t1 = -Infinity` in `drawStrip`.
- **Concrete case where it breaks:** A `media.recording` fact in Anam that omits `duration_s` (not required by `view.go:105-118`) is selected by `seek()`; `drawClipRow()` loops forever appending SVG text on lines 618-621 until the browser tab hangs/OOMs.

### 5. `fmt()` jumps backwards by ~1 second on `.95`–`.999` subseconds
- **File and line:** `internal/serve/static/app.js:29-34`
- **Severity:** `pre-existing`
- **What's wrong:** `fmt(t, d = 1)` formats the integer second with `new Date(t * 1000).toLocaleTimeString(...)` (which truncates subseconds) and independently computes `(t % 1).toFixed(d).slice(1)`. When `t % 1` rounds up to `1.0` (e.g., `>= 0.95` for `d = 1`), `.toFixed(1)` yields `"1.0"`, `.slice(1)` drops the `"1"`, and `s + frac` produces `HH:MM:SS.0` with the **previous** integer second.
- **Concrete case where it breaks:** At `t = 1767312005.96` (`10:00:05.96` AEDT), `fmt(t)` returns `"10:00:05.0"` instead of `"10:00:06.0"`. The header clock visibly ticks backwards from `.9` to `.0` every second during playback, and copied moment/span links created at `.95`–`.999` point ~1 s early.

### 6. `/api/session`, `/api/bb`, and `/api/tx` return HTTP 500 for client errors (missing/unknown `id`) and misreport Anam outage on `/api/session`
- **File and line:** `internal/serve/session.go:15-26, 35-52`; `internal/serve/bundle.go:33-37`; `internal/serve/cache.go:49-52`
- **Severity:** `pre-existing`
- **What's wrong:** `queryID(r)` returns a plain `errors.New("missing id")` rather than `problem(400, ...)`. While `lanes.go:32-34` converts it to 400, `session()` and `telemetry()` return it directly, so `boundary()` responds with 500 and logs an error. Likewise, `bundle()` returns plain `errors.New("unknown session")` (500 instead of 404), and `session()` does not check `v.Snap == nil` before calling `bundle()`, so an Anam outage is reported as `500 {"error":"unknown session"}` instead of `"Anam not answering"`.
- **Concrete case where it breaks:** `GET /api/session`, `GET /api/bb`, or `GET /api/session?id=nonexistent` all return `500 Internal Server Error` and emit `"HTTP request failed"` error logs. Calling `GET /api/session?id=session:1` before the first Anam refresh succeeds returns `500 {"error":"unknown session"}`.

### 7. Switching sessions leaves previous session's `tele`, `charts`, and `SPAN` intact when the new session has no flights
- **File and line:** `internal/serve/static/app.js:125-135`
- **Severity:** `pre-existing`
- **What's wrong:** `openSession()` resets `pack = null` and `rec = null`, but does not clear `tele`, destroy existing uPlot `charts`, or reset `SPAN`.
- **Concrete case where it breaks:** User views Session A (with flights/telemetry and an active span), then switches via the `#session` dropdown to Session B which has no flights (`B.flights = []`). `flightAt(t)` returns `null`, so `loadPack()` never runs: `#charts` continues showing Session A's charts, `tele.flat` retains Session A's data, and Session A's `SPAN` stays active.

### 8. `#loading` overlay stays stuck visible on video load failure or seeking to a no-video region
- **File and line:** `internal/serve/static/app.js:147-162`
- **Severity:** `pre-existing`
- **What's wrong:** `seek()` reveals `#loading` when setting `video.src`, and only hides it inside a `{ once: true }` `loadedmetadata` listener. It has no `error` handler and does not hide `#loading` in the no-video branch (lines 159-162) or `openSession()` (line 130).
- **Concrete case where it breaks:** User seeks to a clip whose `/video/<hex>` returns 404 or 503 (e.g., remux timeout), or seeks to a gap with no video while a clip is still loading. Because `#loading` follows `#novideo` in `index.html:33-34` with `position: absolute; inset: 0`, `"Preparing clip (first open remuxes it once)"` covers `#novideo` and remains stuck until another clip loads successfully.

### 9. `concat()` inserts a `NaN` timestamp when an arm's telemetry array is empty
- **File and line:** `internal/serve/static/app.js:218-226`
- **Severity:** `pre-existing`
- **What's wrong:** Between arms (`if (i)`), `concat` pushes `list[i - 1].t.at(-1) + 0.05`. If `list[i - 1].t` is empty (as `thinBlackbox` returns when all rows have missing cells), `at(-1)` is `undefined` and `undefined + 0.05` pushes `NaN` into `out.t`.
- **Concrete case where it breaks:** A pack has two blackbox arms where arm 0 has 0 usable rows (`t: []`) and arm 1 has valid rows. `out.t[0]` becomes `NaN`, violating the sorted-array invariant required by `lowerBound()` in `sticksNow()`, `at()`, `focusData()`, and `spark()`.

### 10. `scrubber` does not handle `pointercancel`, which can freeze playback UI updates
- **File and line:** `internal/serve/static/app.js:649-671`
- **Severity:** `nit`
- **What's wrong:** `scrubber` sets module-level `drag` on `pointerdown` and only clears it on `pointerup`. If the pointer gesture is cancelled (`pointercancel`), `drag` stays truthy, blocking `tick()` (line 185: `!drag`) from updating the playhead, clock, readout, and stick overlay during playback.
- **Concrete case where it breaks:** On a touch device or during a window blur/system gesture mid-scrub, `pointercancel` fires instead of `pointerup`; pressing Space plays video while the clock, charts, and sticks remain frozen and `#tip` stays visible.

### 11. `/video/` handler accepts arbitrary extra path segments
- **File and line:** `internal/serve/video.go:27-31`
- **Severity:** `nit`
- **What's wrong:** `video()` splits `r.URL.Path` on `/` and inspects only the last segment (`parts[len(parts)-1]`) instead of `strings.TrimPrefix(r.URL.Path, "/video/")`.
- **Concrete case where it breaks:** `GET /video/anything/here/cccccccccccc` serves `rec:cccccccccccc` with 200 instead of returning 400/404.

### 12. Repeated `errors.New("Anam not answering")` with `nolint` across four files
- **File and line:** `internal/serve/bundle.go:12`; `internal/serve/cache.go:47`; `internal/serve/lanes.go:38`; `internal/serve/video.go:25`
- **Severity:** `nit`
- **What's wrong:** The same error string and `//nolint:staticcheck` suppression are duplicated in four handlers instead of sharing one package-level sentinel error.
- **Concrete case where it breaks:** Doesn't break at runtime today, but callers/tests cannot match the error with `errors.Is` and any change to the message must be kept in sync in four places.
