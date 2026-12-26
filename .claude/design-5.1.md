# Rung 5.1 design: `workbench serve`

Repo root is `/Volumes/Projects/fpv-workbench` (main at 8d20717). Cites below are relative to it. Nothing was edited, built or run in the repo.

## What was checked, and what was not

**Read in full.** The card, LADDER, CLAUDE.md, ARCHITECTURE, the rung 1.4 review items, `legacy/explorer/server.py`, the page (`index.html`, `app.js`), `docs/research/placement-facet.md`, `definitions/analysis.placement.json`, and the Go packages `jobs`, `anam`, `config`, `session`, `extract`, `resolver`, `traces`, `radiolog`, `wire`, plus `cmd/workbench/main.go`.

**Verified by command.**
- The three page files in `legacy/explorer/static` are byte-identical to fpv's live copies (sha256 below). The two `server.py` files differ in four placeholder lines only.
- Live Anam, read only, at W 549:
  - 7 sessions, 18 flights, 85 events, 9 recordings, 58 blackbox logs, 62 radio logs, 73 findings, 28 weather rows, 31 placements.
  - Every entry is `admitted`. No answer was paged.
  - Payloads and order are the same under `zone=UTC` and `zone=Australia/Sydney` (checked on two types).
  - `/v1/status` gives the same `w` as the timeline.
  - Every time string carries an offset.
  - No payload already holds a key the server adds.
- fpv's Python cache is stale. Six of the twenty 12-12 telemetry files start 2 to 11 ms away from the fact's current `at`.
- The Python remux outputs for 12-12 are 358 to 414 MB each.
- The 12-06 radio facts name files under `RadioMasterPocket/`, and the 12-06 evidence folder has no `RadioLogs`.
- 12-11 has no recordings. The 12-05 facts carry absolute paths.
- Python's float binning differs from integer binning on 253 of 2000 exact multiples of 40 ms.

**Not verified.**
- Which Biome rules today's `app.js` fails. Biome is not installed and I did not install it.
- Anything on the ThinkPad (data root path, free disk, systemd version, linger, Tailscale interface, where the binary lives).
- The body of the shared `go-check.yml` workflow.
- How long a browser waits for the first byte of a video.
- Whether `info.acc_1g` is 2048 in the cached traces.
- How the Go radio parser stores an empty `FM` cell.
- `internal/anam/fake_test.go`, which I did not read.

**Lenses.** Hickey x Armstrong and Fielding x Nygard, applied by hand. I did not load the Luminaries skill files or enumerate the skills library before the turn limit.

---

## 1. Before pass

### Hickey (values and places, simple and easy)

1. **The snapshot is one value at one W.** Python keeps a cache per type, each read at its own moment, and reports the largest W (`legacy/explorer/server.py:33-51`), so a bundle can mix watermarks. **Decision.** One read of every type through `anam.Reader.Facets` (`internal/anam/reader.go:254-275`), which pins W on the first answer and refuses a moved one (`internal/anam/timeline.go:80-92`).
2. **A bundle is a new value.** Python writes `url`, `start`, `has_csv`, `t` and `end` into the cached payloads (`server.py:85-97`). **Decision.** The snapshot keeps each payload as raw JSON. The bundle builder decodes into a fresh map, adds fields and encodes. A test builds two bundles and checks the snapshot's bytes did not change.
3. **Telemetry complects evidence with placement.** Python caches thinned telemetry with absolute times under the fact id (`server.py:119-121, 149, 174-175`), so a superseded `at` never reaches it. This is live today, as the six stale 12-12 files show. **Decision.** The thinned series is a pure function of the cached traces, in bin numbers. The handler adds `start` from the snapshot on each request. Nothing placed is ever cached.
4. **Identity is content.** Python finds a CSV by parsing the fact's path (`server.py:105-115`). The blackbox, radio and recording facts all carry a sha256 (live, all of them). **Decision.** Cache keys come from the fact's digest and the fact's type through `extract.KeyFor` (`internal/extract/extract.go:194-199`). Serve never sniffs a path to decide a kind.
5. **Easy is not simple on the video path.** Calling `Queue.Do` for every request looks right because it "returns a cached result". But its hit path hashes the whole output (`internal/jobs/store.go:544-560, 300-326`), which is about 400 MB per range request. **Decision.** Two paths. Reads use `Store.Lookup` and `Store.OpenOutput` (`store.go:259-279, 368-381`), which take no slot and hash nothing. Only a miss calls `Queue.Do`.
6. **The page is a value too.** "Unchanged" is a claim until something checks it. **Decision.** A test pins the sha256 of the three embedded files.
7. **The page reads a clip's clock at rate 1.** It maps time as `rec.start + video.currentTime` (`app.js:119-139`). All eleven clip placements on Anam carry `rate_ppm` 1000 and the 12-12 clips run 280 to 325 s, so late in a clip the picture and the charts are up to 325 ms apart. This is inferred from the definition and the code, not measured in a browser. Python has the same error. **Decision.** Keep it in 5.1, write it down as a version 1 limit, and fix it in the first rung after parity (question Q4).
8. **The policy is data.** Python's 20 s is a constant in code (`server.py:39`). **Decision.** One config key, `anam_refresh`.
9. **One shared datum.** What handlers need together is the snapshot, Anam's state and the tool versions. **Decision.** One immutable `View`, swapped whole.

### Armstrong (failure, supervision, what restarts what)

1. **The tree.** systemd user unit, then the `serve` process, then three parts (the HTTP server, the refresher goroutine, and the `jobs.Queue` supervisor with its worker and the ffmpeg process group). **Decision.** Serve holds nothing that cannot be rebuilt, so a crash of the process is the unit's to restart, and nothing inside recovers a panic.
2. **Anam down is a state.** **Decision.** A failed refresh keeps the last view and records since when and what kind (`anam.ErrNotAnswering`, `ErrTokenMissing`, `ErrTokenRefused`, `ErrUnexpected`, `internal/anam/errors.go:10-25`). Serve starts with Anam down and never exits for it.
3. **A poison record must not become a crash loop.** **Decision.** The snapshot builder is total. A payload it cannot use is an error that keeps the old view. Tests feed it junk.
4. **A hung NAS reaches no context.** Python reads `site_markers.json` from the share inside the bundle request (`server.py:82-84`). **Decision.** Every data root read in a handler runs under `config.Within` (`internal/config/check.go:39-55`). A silent share gives `markers` null and one log line.
5. **A busy slot answers at once.** `tryLock` is non-blocking (`internal/jobs/tool_unix.go:19-25`), and card 2.2's narrative says so. The page cannot retry a video. **Decision.** The video handler retries `Queue.Do` every 2 s while the request lives, up to `job_timeout`, then answers 503.
6. **A caller that leaves does not cancel accepted work.** That is already true (`internal/jobs/queue.go:144-178`). A request still waiting for the worker when its browser leaves is dropped, which is right.
7. **Worker down.** After the restart budget, `Queue.Down()` is true for good (`queue.go:180-198`). **Decision.** Serve keeps answering cached reads, says so in `/api/status`, and is restarted by hand. It does not exit by itself.
8. **A failed remux is a result.** A clip ffmpeg refuses stays failed until the key changes (`store.go:552`). Serve has no retry flag. **Decision.** Accept for 5.1 and say so in the README.
9. **Shutdown.** The signal context exists (`cmd/workbench/main.go:28`). **Decision.** `Shutdown` with a 5 s deadline, then `Queue.Close` (which kills the tool's group), then `Store.Close`.

### Fielding x Nygard (the third pair)

I chose this pair because the seam is a frozen HTTP contract with one known client, served by a new process that sits between four things that fail (Anam, the share, ffmpeg, a CDN). Fielding asks what the contract is. Nygard asks what each integration point does to the others.

1. **The contract is what the one client reads.** **Decision.** `docs/api-v1.md` lists Python's routes and shapes, and marks which fields the page reads.
2. **Version 1 has no version in its paths.** The page calls `/api/sessions` and friends (`app.js:91, 108, 186, 188`), while ARCHITECTURE's contract row says `/api/v<n>`. **Decision.** The bare paths are version 1 for good. `/api/v1/...` is an alias to the same handlers, so the row is true.
3. **No request names a W.** The page takes a bundle at one W and asks for telemetry later, when the server may hold another. **Decision.** A stated limit of version 1.
4. **Failure codes.** Python turns every exception into 500 (`server.py:280-284`). **Decision.** Keep Python's codes, since the rung forbids API changes. Better codes are version 2.
5. **Ranges follow the RFC.** Python never answers 416 and breaks on some headers (`server.py:293-306`). **Decision.** `http.ServeContent`. Python's bugs are not carried.
6. **Validators.** **Decision.** `ETag` is the manifest's `output_sha256`, quoted, with no `Last-Modified`. This adds a header and changes nothing the page sees.
7. **Bulkhead.** **Decision.** The read path and the heavy path share no lock. A test holds the slot from outside and proves a cached range still answers.
8. **Timeouts.** **Decision.** `ReadHeaderTimeout` 10 s and `IdleTimeout` 120 s. No write timeout, since a first open can wait minutes and a clip streams for as long as it plays.
9. **Steady state.** Each clip adds 360 to 414 MB to a local cache, and `cache prune` goes by entry age, not last use (`internal/jobs/prune.go:88-124`). **Decision.** Document it. `doctor`'s `cache_space` check already warns.
10. **Out of our hands and unchanged.** The page loads uPlot and Leaflet from a CDN (`index.html:7-8, 86-87`) and map tiles from OpenStreetMap (`app.js:540`). It also puts Anam text into `innerHTML` (`app.js:403-406, 555-557`). Both are today's behaviour and belong to a page rung.

---

## 2. `docs/api-v1.md`

```markdown
# HTTP API version 1

Version 1 is the Python explorer's API as it stood at fpv commit 4df4e28
(`legacy/explorer/server.py`). `workbench serve` answers it unchanged, and the
embedded page is its one client. The paths carry no version. `/api/v1/...` is
the same handlers under another name. A change to a route or a shape is a new
version, in its own rung.

Line numbers are into `legacy/explorer/server.py` unless a file is named.

## Conventions

- Methods are GET and HEAD. HEAD is GET without the body (247-248, 241-242).
- JSON answers have `Content-Type: application/json` and
  `Cache-Control: no-cache` (233-240). Key order and whitespace mean nothing.
- A number is a JSON number. A client must not care whether a whole float is
  spelled `5` or `5.0`.
- An instant added by the server is a float, seconds since the Unix epoch,
  from the fact's ISO 8601 text with its offset (54-55). In Go this is
  `float64(t.UnixMicro()) / 1e6`.
- An error is `{"error": "<text>"}`. The text is for people. The page reads
  only the status (`legacy/explorer/static/app.js:88`).
- Query parameters. The last value of a repeated name wins, and an empty value
  counts as missing (252).

## Routes

| Route | 200 | Other answers |
|---|---|---|
| `GET /` | the page, `text/html; charset=utf-8` (254-255, 290) | |
| `GET /static/<name>` | the file. `.js` is `text/javascript`, `.css` is `text/css` (256-257, 286-291) | 404 `not found` |
| `GET /api/sessions` | the session list (258-260) | 500 |
| `GET /api/session?id=<session id>` | the session bundle (261-262, 58-99) | 500 for a missing or unknown id |
| `GET /api/bb?id=<blackbox log id>` | blackbox telemetry (263-266, 118-176) | 404 `no decoded log`, 500 for a missing id |
| `GET /api/tx?id=<radio log id>` | radio telemetry (267-270, 179-201) | 404 `no radio log`, 500 for a missing id |
| `GET /video/<12 hex digits>` | the clip as MP4, with byte ranges (271-276, 207-223, 293-324) | 206, 400 `bad id`, 404 `no video` |
| anything else | | 404 `not found` (277) |

Any failure not listed is 500 with the error text (280-284).

## `GET /api/sessions`

`{"w": integer, "sessions": [Session, ...]}`, newest first by `at` (259).

`w` is the Anam watermark the answer was read at (50-51).

Each Session has exactly these keys, null when the fact has none (260).

| Key | Type |
|---|---|
| `id` | string |
| `title` | string |
| `at` | string, ISO 8601 with offset |
| `ended_at` | string or null |
| `site_id` | string or null |
| `packs` | integer or null |

The page reads `id`, `at`, `title` and `packs` (`app.js:91-98`).

## `GET /api/session?id=`

One object with twelve keys (98-99).

| Key | Type | What it is |
|---|---|---|
| `w` | integer | the watermark |
| `session` | object | the `activity.session` payload, as Anam holds it |
| `site` | object or null | the `place.site` payload whose `id` is the session's `site_id` (61) |
| `flights` | array | `activity.flight` payloads whose `session_id` is the id, sorted by `at`. Each gains `start` and `end` (62, 93-95) |
| `events` | array | `activity.flight-event` payloads whose `flight_id` is one of those flights, sorted by `at`. Each gains `t` (64, 91-92) |
| `recordings` | array | `media.recording` payloads whose `session_id` is the id, then those a flight names in `recordings[].recording_id`. Each gains `url` and `start` (65-67, 85-87) |
| `blackbox` | array | `activity.flight.betaflight` payloads a flight names in `arms[].log_id`. Each gains `start` and `has_csv` (68-69, 88-90) |
| `radio` | array | `activity.flight.edgetx` payloads with `at` from 600 s before the session's `at` to 600 s after its `ended_at` (or `at`), and `context` absent or `flight`. Each gains `start` (70-72, 96-97) |
| `findings` | array | `record.finding` payloads whose `about` names the session or one of its flights (73) |
| `weather` | array | `place.weather.open-meteo` payloads for the site, with `time` from 4200 s before the session's `at` to 600 s after its end (74) |
| `markers` | object or null | the JSON of `<folder>/evidence/site_markers.json`, when there is one (82-84) |
| `folder` | string or null | `flights/<name>`, from the first recording `path` or blackbox `file.path` that starts so (75-81) |

Fields the server adds.

| Field | On | Type | Value |
|---|---|---|---|
| `start` | flights, recordings, blackbox, radio | float | the instant of `at` |
| `end` | flights | float | the instant of `ended_at`, or of `at` |
| `t` | events | float | the instant of `at` |
| `url` | recordings | string | `/video/<the 12 hex digits of the id after "rec:">` (86) |
| `has_csv` | blackbox | boolean | the log's decoded telemetry is there to serve |

Sorting is by the `at` text, stable (62, 64).

Every other field is the Anam payload passed through, and its shape is Anam's
definition of that type. The page reads these.

| From | Fields the page reads | Where |
|---|---|---|
| `session` | `id`, `at`, `title`, `ended_at`, `site_id`, `summary`, `conditions`, `note`, `pilot_position.lat`, `pilot_position.lon` | `app.js:38, 53, 56, 546-547, 554-556` |
| `site` | `lat`, `lon`, `name` | `app.js:542, 555` |
| `flights` | `id`, `pack`, `arms[].log_id` | `app.js:48-50, 183, 401` |
| `events` | `id`, `kind`, `severity`, `title`, `detail`, `note`, `flight_id`, `log_id`, `values.peak_g`, `values.g` | `app.js:10-11, 401-409, 445` |
| `recordings` | `path`, `duration_s` | `app.js:46, 49, 119` |
| `blackbox` | `id`, `duration_s`, `file.path` | `app.js:47, 50` |
| `radio` | `id` | `app.js:184, 188` |
| `findings` | `title`, `statement` | `app.js:557` |
| `markers` | `markers[].lat`, `.lon`, `.kind`, `.label`, and `box` | `app.js:543-549` |

The page does not read `weather` or `folder`.

## `GET /api/bb?id=`

Thinned blackbox telemetry for one log. One object of parallel arrays, one
entry per 40 ms bin that holds a frame (135, 174).

| Key | Type | Per bin |
|---|---|---|
| `id` | string | the log's id |
| `t` | float, 3 decimals | the log's `start` plus the bin number times 0.04 (149) |
| `thr` | integer | mean throttle command, 1000 to 2000 |
| `roll`, `pitch`, `yaw` | integer | mean stick commands |
| `v` | float, 2 decimals | mean volts |
| `a` | float, 2 decimals | mean amps |
| `g` | float, 2 decimals | the largest total acceleration, in g (154, 168) |
| `z` | float, 2 decimals | mean Z acceleration, in g (155) |
| `gr`, `gp`, `gy` | integer | mean raw gyro |
| `mot` | integer | mean of the four motors' mean (158) |

Rules. The bin of a frame is `int((time_us - first_time_us) / 1e6 / 0.04)`
(167). One g is 2048 raw (155, 168). A mean is the plain sum over the count
(148). Rounding is Python's `round`, half to even on the exact binary value. A
row with a cell that is not a number is skipped (161-164). A bin with no frame
has no entry.

The page reads `t`, `thr`, `mot`, `roll`, `pitch`, `yaw`, `v`, `a`, `g` and `z`
(`app.js:191`).

## `GET /api/tx?id=`

Radio telemetry for one log, one entry per row of the log (189, 199).

| Key | Type | Per row |
|---|---|---|
| `id` | string | the log's id |
| `t` | float, 2 decimals | the row's wall clock, read with the UTC offset of the fact's `at` (188, 191, 193) |
| `rq` | number or null | `RQly(%)` |
| `rssi` | number or null | `1RSS(dBm)` |
| `tqly` | number or null | `TQly(%)` |
| `pwr` | number or null | `TPWR(mW)` |
| `fm` | string | `FM`, empty when the cell is |

The page reads `t`, `rq`, `rssi` and `fm` (`app.js:192, 345`).

## `GET /video/<hex>`

The clip of recording `rec:<hex>`, remuxed once to MP4 with AAC sound, video
copied (220-221). `Content-Type: video/mp4`, `Accept-Ranges: bytes` (307-313).
A `Range: bytes=a-b`, `bytes=a-` or `bytes=-n` header gets 206 with
`Content-Range` (297-312). The first request for a clip waits while it is made.

## Links

The page keeps its place in the URL hash, and links pasted into notes must keep
opening (`app.js:53, 97-104, 593-597`).

- `s` is a session id.
- `t` and `to` are radio clock times as `HH:MM:SS` with an optional fraction,
  or `HH:MM`, read on the session's date and offset, or epoch seconds
  (`app.js:36-41`).
- `axis=focus` selects the focus axis.

The server never sees the hash. What it owes a link is the same origin, the
page at `/`, and a session id that still resolves.

## Limits of version 1

- No request names a watermark. Telemetry is placed with the snapshot the
  server holds when asked, which can be newer than the bundle on screen.
- The page takes a clip's clock to run at rate 1. A recorder that stamps NTSC
  frames as 60 a second (`rate_ppm` 1000 on its placements) drifts 1 ms per
  second of clip, about 0.3 s by the end of a 12-12 clip.
- `has_csv` says telemetry is there now. It does not say it can be made.

## Where the Go server differs from the Python one

| Python | Go | Why |
|---|---|---|
| each type read at its own W, largest reported (33-51) | every type at one W | review H7 |
| facts with status `admitted` only (45) | `admitted` and `endorsed` | Anam calls both live. None is endorsed at W 549 |
| first page of an answer only (42-45) | every page, or the read fails | rung 2.15 |
| 500 once Anam stops answering | the last snapshot, 200 | review A6 |
| telemetry cached with its times, by id | times added on each request | a superseded `at` reaches the charts |
| `has_csv` means a CSV under `work/blackbox` (105-115) | the decoded traces are in the cache | the cache replaced `work/` |
| a fact's absolute path is opened as written (211) | refused, 404 | a fact must not name a file outside the data root |
| no 416, and some `Range` headers break (293-306) | RFC 9110 ranges | `http.ServeContent` |
| other methods 501 | 405 | the standard library |
| no validators on video | `ETag` | additive |

## Not part of version 1

`GET /api/status` reports the snapshot's W, its age, whether Anam is answering
and whether the heavy worker is up. The version 1 page does not call it.
```

---

## 3. The Go design

### Layout

| Path | Holds |
|---|---|
| `cmd/workbench/serve.go` | flags, `config.Load`, calls `serve.Run`. One usage line in `main.go` |
| `internal/serve/serve.go` | `Run(ctx, cfg, opts)`, which wires, listens and shuts down |
| `internal/serve/view.go` | `View`, `Snapshot`, the holder |
| `internal/serve/refresh.go` | the refresher goroutine |
| `internal/serve/bundle.go` | pure functions for the session list and the bundle |
| `internal/serve/telemetry.go` | pure functions for the blackbox thinning and the radio series |
| `internal/serve/video.go` | the hit path, the remux job, the wait on a busy slot |
| `internal/serve/handlers.go` | the mux, one error boundary that logs once and writes the answer |
| `internal/serve/listen.go` | resolving `tailnet` to an address |
| `internal/serve/static/` | `index.html`, `app.js`, `app.css`, copied from `legacy/explorer/static`, and `embed.go` |
| `docs/api-v1.md`, `deploy/systemd/fpv-workbench-serve.service`, `biome.json` | as named |

### What is reused

- **`anam.Client` and `anam.Reader.Facets`** (`internal/anam/client.go`, `reader.go:254-275`) give the whole record at one W. `Client.Status` (`client.go:315-329`) gives the cheap W probe.
- **`session.Reader.ReadSnapshot` is not used.** It reads one session and has no site, weather or session list (`reader.go:44-55`).
- **`jobs.Store`** provides `Lookup`, `ReadVerified` and `OpenOutput`. **`jobs.Queue.Do` and `jobs.RunTool`** carry the remux.
- **`extract.KeyFor`, `extract.DecodeJob`, `extract.RadioJob`** give the trace keys, so serve and extract cannot disagree. **`traces.Read`** parses.
- **`blackbox.Version` and `video.Version`** (`internal/blackbox/decode.go:37`, `internal/video/version.go:25`) give the tool versions in the keys.
- **`resolver.Evidence`** (`internal/resolver/resolver.go:23-51`) resolves a fact's path. It already refuses absolute paths and escapes.
- **`wire.Round`** (`internal/wire/wire.go:80-89`) is Python's `round(x, n)`.
- **`config.Within`** bounds reads of the share.
- **Not used in 5.1.** `align`, `propose` and `events`. Version 1 shows what Anam holds and computes none of it again.

Interfaces are declared in `serve`, where they are used, each with the two or three methods serve calls. Tests use a real `jobs.Store` in a temp directory and an `httptest` Anam.

### The view

```go
type View struct {
    Snap      *Snapshot // nil until the first good read
    CheckedAt time.Time // when Anam last confirmed Snap.W is current
    Anam      AnamState // Answering, Since, Problem (a fixed phrase per error kind)
    Tools     Tools     // decoder and ffmpeg versions for cache keys, or why not
}

type Snapshot struct {
    W      uint64
    ReadAt time.Time
    // per type, in Anam's order: raw payload plus the few fields the joins read
}
```

It is held in an `atomic.Pointer[View]`. The refresher is the only writer. Each handler loads it once and uses that value for the whole request.

**Why an atomic swap.**
- The datum is one pointer to a value nobody edits, so readers need no lock and can never see half an update.
- A mutex would do the same job and invite holding it while a snapshot is built.
- A channel-owned actor would add a hop to every request to hand out a value that is safe to share anyway.
- CLAUDE.md's rule is one mechanism per shared datum, and this is the shared-memory one with no channel carrying the same thing. The repo already does this (`internal/jobs/store.go:388`).

### The refresh policy

New config key `anam_refresh`, a duration, default `20s` (today's freshness). The policy it names is probe, then read on change.

- At start, and every `anam_refresh` after, ask `/v1/status` for W.
- If W equals the snapshot's, store a view with a new `CheckedAt`.
- If W moved, or there is no snapshot, call `Facets` for the ten types under a 30 s deadline, build a new `Snapshot` and store it.
- On any error, store a view that keeps the old snapshot and sets `Anam` to not answering, with the time of the first failure and a phrase for the kind. The full error is logged once. The phrase is fixed text, so nothing Anam sent reaches the browser.
- Tool versions are read at start, and again when a tool binary's size or modification time changes.

"Age" is therefore time since Anam last confirmed the W, which is the honest number. An idle serve costs Anam one small GET per interval.

### Handlers

- **Sessions and bundle.** Pure functions of the snapshot, a `has_csv` lookup per blackbox fact, and the markers file. `has_csv` is `Store.Lookup` on the decode key, true for an ok result with a digest. That is twenty small local reads for 12-12 and no slot.
- **`/api/bb`.**
  - Find the fact, build the key from `file.sha256` and the decoder version, then `ReadVerified` and `traces.Read`.
  - Pick the log whose index is the fact's `log_index`, thin it, add `start`.
  - Thinning follows the contract exactly: the float bin expression, a plain running sum, `math.RoundToEven` for the integer fields, `wire.Round` for the rest.
  - Write squares as `float64(ax*ax)` so arm64 does not fuse them.
  - No disk cache and no memo. Add an in-process memo only if the largest 12-12 log takes over 200 ms on the ThinkPad.
- **`/api/tx`.** The same through the radio key. `t` is `(time_ms - offset of the fact's at) / 1000`, rounded to 2.
- **Telemetry never starts a job.** A miss is 404, as a missing CSV is today.

### Video

**Hit.** `Lookup` the key `{Source: recording sha256, Job: "clip-remux", Version: "1", Tools: {ffmpeg: version}}`. If ok, `OpenOutput`, check the file's size against `OutputBytes`, set `Content-Type` and `ETag`, and call `http.ServeContent` with a zero time. No slot, no hash, no share.

**Miss.** Resolve the source with `resolver.Evidence` under `config.Within`. A source that is not there is 404 `no video`. Otherwise call `Queue.Do` with a job that:
1. empties and remakes `<cache>/tmp` (the rule in ARCHITECTURE, as `internal/extract/run.go:172-181` does);
2. copies the clip from the share to a named file there, hashing as it goes, and fails without retry if the digest is not the fact's;
3. runs ffmpeg through `jobs.RunTool` with Python's arguments plus `-nostdin -f mp4`, writing a named `out.mp4`, since `+faststart` needs a seekable file;
4. copies `out.mp4` into the job's output file.

Then serve it as a hit.

- **Two requests for one clip.** They are already safe, because the worker checks the cache again under the slot (`store.go:397`).
- **Busy slot.** Retry every 2 s as in Armstrong item 5.
- **Failures.** A failed result is 500 with the reason. A wedged slot or a down worker is 503.

I would put the scratch-directory helper in `jobs` so the delete-everything code exists once.

### Bind

`listen_address` gains a host word. `tailnet:8810` resolves at start to the machine's one IPv4 address in 100.64.0.0/10. With none, or more than one, serve exits 3 and says so. It never falls back to all interfaces.

The key becomes optional with default `tailnet:8810`. `config.example.yaml` keeps `127.0.0.1:8810` for a development machine.

After 5.2 serve must sit on the same host and port the Python one has now. Pasted links carry the origin (`app.js:53`) and ARCHITECTURE says they resolve forever.

### The page, W, its age and "Anam not answering"

**This cannot be done with the page unchanged.**

- The page writes W in one place, once per session open, as `Anam W ${B.w}` (`app.js:111`).
- It has no timer that reads it again, no element for an age, and no path for "not answering". A failed first load prints `Error: /api/sessions: 500` (`app.js:88, 600`).
- Every server-side trick I could find breaks the other bullet:
  - a string in `w` changes a version 1 type, and its age would go stale on screen;
  - a made-up entry in `findings` puts server state among facts;
  - injecting a script changes the page as delivered.

So the card's second and third bullets collide. Only Matt can settle a Done when.

**What I recommend.** Build the server half now (the view, the policy, `/api/status`). Prove parity on the byte-identical page and record the commit on the card. Then, as the rung's last commit and only with Matt's word, add about fifteen lines to `app.js` that poll `/api/status` every 10 s and write into the existing `#w` span. The text would be `Anam W 549, 12 s old`, or `Anam not answering since 05:12, showing W 549`. No change to `index.html` or to any version 1 route.

If Matt would rather keep the page untouched for the whole rung, the same commit becomes rung 5.15 and he moves the bullet. The work and its order are the same either way.

### `analysis.placement`

Version 1 does not read it. The bundle uses the evidence facts' `at`, as `docs/research/placement-facet.md` says of the server's timeline. So 5.1 adds no placement reader, and the strict decoder (`DisallowUnknownFields`, versions 1 and 2, refuse what it does not understand) lands with the first reader, which I expect to be the rung that fixes the clock rate.

One thing to know: `internal/propose/place.go:264-271` already reads held placements leniently. It is the producer comparing its own output, so I rate it as information and outside this rung.

---

## 4. The unit and the lint

### `deploy/systemd/fpv-workbench-serve.service`

Installed as `~/.config/systemd/user/fpv-workbench-serve.service`.

```ini
[Unit]
Description=fpv-workbench serve, the flight explorer
StartLimitIntervalSec=0

[Service]
Type=exec
ExecStart=%h/.local/bin/workbench serve --config %h/.config/fpv-workbench/config.yaml
Restart=always
RestartSec=5
TimeoutStopSec=20
KillMode=control-group
NoNewPrivileges=yes

[Install]
WantedBy=default.target
```

- Once on the ThinkPad, run `loginctl enable-linger <user>`, then `systemctl --user enable --now fpv-workbench-serve`. Linger is what brings it back after a reboot with nobody logged in, which is how Anam was down on 12-12.
- A user unit cannot be ordered after `tailscaled`. So serve exits 3 when it has no tailnet address or the data root is silent, and the unit tries again every 5 s. `StartLimitIntervalSec=0` stops systemd giving up during a slow boot.
- `KillMode=control-group` takes ffmpeg down with serve.
- The binary path, the config path and the ThinkPad's systemd version are guesses to confirm on the machine. If ffmpeg or the decoder are not on the unit's PATH, name them in the config.

### Biome

`biome.json` at the root, limited to the embedded page, formatter off, so `legacy/` is excluded as card 1.5 asks.

```json
{
  "files": { "includes": ["internal/serve/static/**/*.js"] },
  "formatter": { "enabled": false },
  "linter": { "enabled": true, "rules": { "recommended": true } }
}
```

A third job in `.github/workflows/quality.yml`, beside `quality` and `ffmpeg tests`.

```yaml
  page-lint:
    name: page lint
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: biomejs/setup-biome@v2
        with:
          version: "<pin an exact release when wiring>"
      - run: biome lint --error-on-warnings internal/serve/static
```

- Check the `includes` key and the action tag against the pinned release when wiring. I could not run Biome here.
- Matt or an admin adds `page lint` to the required checks on `main`.
- `.githooks/pre-push` runs the same command before the Go gate when `biome` is on the PATH, and prints one line when it is not. CI is the authority.
- If today's `app.js` fails recommended rules, the unchanged page wins. Switch each failing rule off by name in `biome.json` and list them with counts in the card's narrative. They come back on in the first rung that edits the page. I expect some to fail (for example the assignments inside arrow bodies at `app.js:110, 568-569, 573`), but that is a guess.
- Add `./internal/serve` to the `ffmpeg tests` package list (`quality.yml:30`).

---

## 5. Parity test plan

### The oracle

Run the Python server from a scratch tree, so it never writes into fpv. `ROOT` comes from the file's own path (`server.py:23`).

```
oracle/explorer/server.py     copy of legacy/explorer/server.py
oracle/explorer/static/       copy
oracle/flights                symlink to <data_root>/flights
oracle/RadioMasterPocket      symlink to <data_root>/RadioMasterPocket
oracle/work/blackbox          symlink to <data_root>/work/blackbox
oracle/work/explorer-cache/   real, empty, local
```

Start it with `FPV_ANAM=<the Anam URL> python3 -I oracle/explorer/server.py --host 127.0.0.1 --port 8811`. The empty cache matters, because fpv's own is stale. Do not ask the oracle for a clip it has not cached, or it will run ffmpeg on fpv's clips.

### Tests that run in CI (no data, no Anam)

- **Goldens made once by the oracle against a fake Anam.**
  - A synthetic record under `internal/serve/testdata/v1/`: one session, two flights, events, one recording, three logs, findings, weather, coordinates to three decimals at most (the hygiene test forbids more).
  - Run the oracle with `HOME` set to a scratch folder holding a dummy token, so the real token is never sent.
  - Save its answers for `/api/sessions`, `/api/session`, `/api/bb` and `/api/tx`.
  - The Go test serves the same record from `httptest` and compares decoded JSON, numbers exact.
- **A synthetic blackbox CSV for the oracle, and the same rows as traces for Go.** Include frames on exact 40 ms multiples such as 1,160,000 us, a bad row, a gap, and a mean that lands on a rounding tie.
- **Snapshot tests.** Two bundles leave the snapshot's bytes unchanged. Junk payloads give an error and keep the old view. Anam down keeps W and says so, then recovers.
- **Video tests with real ffmpeg.**
  - A small clip is remuxed through the real queue.
  - Ranges `0-1`, a middle range, `-n` and one past the end give 206, 206, 206 and 416.
  - A second request does not run ffmpeg again.
  - With the slot held by another descriptor, a cached range still answers within a second.
- **The embedded files** hash to the pinned values:
  - `app.css` 32ba30b7f41cf16ca786c9b3996dd963b2e9dd7b0c56ac5cee3e97f47561b994
  - `app.js` 7d8c27941d89a27d4978e3c50705403ec4184ccb2269547d0ee18704bfe3de9e
  - `index.html` 282841638497f2a6a851f952df5a0fcd193088ea6a1a1eac27e684bf9aea7a92

### The live test

It skips unless `FPV_WORKBENCH_PARITY_ORACLE` is set and the config's data root and Anam answer. Run `workbench extract` for 12-12, 12-11 and 12-06 first. Compare only when both servers report the same `w`, and retry otherwise.

- **`/api/sessions`** and **`/api/session`** for the three sessions. Decoded JSON equal, numbers exact, key order ignored.
- **`/api/bb`** for all 34 logs (20, 9 and 5). Same lengths. Count the cells that are not identical, and fail on any beyond one unit in the last place.
- **`/api/tx`** for all 40 logs (22, 11 and 7). Exact. The seven of 12-06 follow whatever Matt decides on Q2.
- **Status codes** for an unknown and a missing id, a bad video id and an unknown path.
- **The page files** byte for byte, with their content types.
- **Video.** Go's remux of each 12-12 clip against the MP4 Python already made, by `ffprobe` (duration, streams, frame count). Not by bytes.

### Browser checklist

Run both servers on the ThinkPad, side by side.

1. 12-12. Click an event, and the video starts 3 s before it. `[` and `]` step events.
2. Shift-drag a span on the bottom timeline, then I, O and Esc. Copy span and Copy moment give the same text on both servers apart from the origin.
3. F and the selector switch the focus axis. A link with `&axis=focus` opens in it.
4. The sidebar sparklines move with playback.
5. Both rows of the bottom timeline scrub, and playback resumes on release.
6. 12-11 loads, with charts and map and "No video at this moment".
7. 12-06 loads. Its two clips are made on first open, which is heavy ffmpeg on fpv's clips, so do it when the cleaner and grader are idle.
8. Links. `#s=<12-12 id>&t=05:40:58&to=05:41:12` opens there with the span. A link with only `s` and `t`. One with epoch seconds in `t`.
9. The header shows W.
10. Stop Anam. The page still loads, and `/api/status` (or the status line, if Matt allows it) says Anam is not answering and since when.
11. Run `workbench extract` on another session while a cached clip plays and scrubs. Nothing stalls.

The browser tooling did not connect in my session, so none of this was tried.

---

## 6. Build order, then questions

### Commits

1. Claim the card, add a narrative line, and commit this pass as `reviews/luminary-5.1-2026-12-16/before.md` with `docs/api-v1.md`.
2. Config. Add `anam_refresh`, the `tailnet` host word and the optional `listen_address`, with schema, `Keys`, example and tests.
3. `internal/serve/static` with the embed and the hash test, `workbench serve` listening and shutting down, static routes, 404 for the rest.
4. `Snapshot` and its builder from `Facets`, with the value tests.
5. The holder, the refresher and `/api/status`, with the Anam down and back tests.
6. `/api/sessions` and `/api/session`, with the goldens.
7. Thinning, the radio series, `/api/bb`, `/api/tx` and `has_csv`, with the goldens.
8. Video hit path with ranges and `ETag`.
9. Video miss path with the remux job, the busy wait and the bulkhead test.
10. Tailnet address resolution, as a pure function with tests.
11. `biome.json`, the CI job, the hook line.
12. The unit file and a README section.
13. The live parity test. Run it on a machine with the data and record the numbers on the card.
14. The browser checklist on the ThinkPad, recorded on the card.
15. Only with Matt's word, the status line in the page.
16. The After pass, the ARCHITECTURE edits (the HTTP API row points at `docs/api-v1.md`, the policy is named), the gate, the pull request.

### Questions for Matt, each with a default

| # | Question | Default |
|---|---|---|
| Q1 | The page cannot show W's age or "not answering" unchanged (`app.js:111`). Change it in 5.1 after parity, or in a rung of its own? | After parity, as the last commit of 5.1, about fifteen lines in `app.js` |
| Q2 | 12-06's seven radio logs sit outside its evidence folder, so `extract` never sees them and Go would show no link chart where Python does | Ingest copies them into `flights/2026-12-06-.../evidence/RadioLogs` with their sums. The digests match the facts, so nothing on Anam changes. Until then it is a recorded difference |
| Q3 | Should a telemetry miss decode on demand? | No. Python never did, and `extract` is stage 2's job |
| Q4 | The page drifts up to 325 ms late in a clip because it ignores the clock rate | Keep for parity. Fix in the first rung after, with the strict placement reader, and before 5.2 if it bothers you |
| Q5 | Failure status codes | Python's, exactly. Better ones in version 2 |
| Q6 | `/api/v1/...` as an alias | Yes |
| Q7 | Default bind | `tailnet:8810`, exit 3 when the machine has no tailnet address. Run Go on 8811 during parity and move it to Python's address at 5.2 so old links hold |
| Q8 | `anam_refresh` | `20s`, probe W and read on change |
| Q9 | Where the binary and config live on the ThinkPad, and linger | `~/.local/bin/workbench`, `~/.config/fpv-workbench/config.yaml`, linger on |
| Q10 | Biome rules that today's page fails | Off by name, listed on the card, back on when the page is first edited |
| Q11 | Local disk for clips, about 1.9 GB for 12-12 alone | Check free space on the ThinkPad before the first run |
| Q12 | fpv's `work/explorer-cache`, 1.9 GB on the share | Leave it until 5.2 |
| Q13 | `endorsed` facts | Go shows them. None exists today |

### Risks

- **A first open of a clip may take minutes.** ARCHITECTURE puts the copy off the share at about 90 s on the Mac, and the remux adds to that. Whether the browser waits that long is untested. If it does not, an agent can warm a session with HEAD requests.
- **The live telemetry comparison may differ.** fpv's CSVs were decoded by hand on 12-12, so they may not match the traces row for row. If lengths differ, that is a finding about the two decodes, to resolve then.
- **Serve cannot start while the data root is silent.** `config.Load` refuses a cache it cannot prove lies outside it (`internal/config/config.go:173-181`). The unit retries.
- **A page on the public web might reach the API through DNS rebinding.** The bundle carries site and pilot coordinates. This is a hypothesis I did not test. A `Host` check is small but could break a bookmark by name, so I left it out of 5.1.

### Files

- `/Volumes/Projects/fpv-workbench/docs/cards/5.1-serve.md`
- `/Volumes/Projects/fpv-workbench/docs/ARCHITECTURE.md`
- `/Volumes/Projects/fpv-workbench/reviews/luminary-ladder-2026-12-12/review.md`
- `/Volumes/Projects/fpv-workbench/legacy/explorer/server.py`
- `/Volumes/Projects/fpv-workbench/legacy/explorer/static/app.js`
- `/Volumes/Projects/fpv-workbench/legacy/explorer/static/index.html`
- `/Volumes/Projects/fpv-workbench/internal/jobs/queue.go`
- `/Volumes/Projects/fpv-workbench/internal/jobs/store.go`
- `/Volumes/Projects/fpv-workbench/internal/jobs/tool_unix.go`
- `/Volumes/Projects/fpv-workbench/internal/anam/reader.go`
- `/Volumes/Projects/fpv-workbench/internal/anam/client.go`
- `/Volumes/Projects/fpv-workbench/internal/anam/timeline.go`
- `/Volumes/Projects/fpv-workbench/internal/extract/extract.go`
- `/Volumes/Projects/fpv-workbench/internal/extract/run.go`
- `/Volumes/Projects/fpv-workbench/internal/config/config.go`
- `/Volumes/Projects/fpv-workbench/internal/config/config.schema.json`
- `/Volumes/Projects/fpv-workbench/internal/wire/wire.go`
- `/Volumes/Projects/fpv-workbench/docs/research/placement-facet.md`
- `/Volumes/Projects/fpv-workbench/definitions/analysis.placement.json`
- `/Volumes/Projects/fpv-workbench/.github/workflows/quality.yml`
- `/Volumes/Projects/fpv-workbench/.githooks/pre-push`
