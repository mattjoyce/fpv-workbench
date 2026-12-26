# HTTP API version 1

Version 1 is the Python explorer's API as it stood at fpv commit 4df4e28
(`explorer/server.py` in fpv's history; the explorer was retired in rung 5.2).
`workbench serve` answers it unchanged, and the
embedded page is its one client. The paths carry no version. `/api/v1/...` is
the same handlers under another name. A change to a route or a shape is a new
version, in its own rung.

Line numbers are into `explorer/server.py` at fpv commit 4df4e28 unless a file
is named.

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
  only the status (`explorer/static/app.js:88` at fpv 4df4e28).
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
| `thr_stick` | integer | mean throttle stick, 1000 to 2000: each frame's command with the throttle curve of the log header undone (`thr_mid`, `thr_expo`, `thr_hover`, `min_check` 1050). Left out unless the header states all three. A command at the curve's floor is read as 1000. Added in rung 5.3b |
| `roll`, `pitch`, `yaw` | integer | mean stick commands |
| `v` | float, 2 decimals | mean volts |
| `a` | float, 2 decimals | mean amps |
| `g` | float, 2 decimals | the largest total acceleration, in g (154, 168) |
| `z` | float, 2 decimals | mean Z acceleration, in g (155) |
| `gr`, `gp`, `gy` | integer | mean raw gyro |
| `mot` | integer | mean of the four motors' mean (158) |
| `m0`, `m1`, `m2`, `m3` | integer | mean command of motor 0 to 3, raw as the log has it (0 to 2047 for DShot; short logs show up to 2205). Added in rung 7.3 |
| `e0`, `e1`, `e2`, `e3` | float, 2 decimals, or null | mean eRPM of motor 0 to 3, in hundreds of electrical revolutions per minute (`e_unit`). Only readings above 0 are averaged, so a bin with none is null. Left out entirely when the log has no eRPM columns (no bidirectional DShot). Added in rung 7.3 |
| `e_unit` | string | `"100 erpm"`, present with `e0` to `e3` (a single value, not per bin) |
| `poles` | integer | the motor's magnet poles from the log header (`motor_poles`), a single value, not per bin. Left out unless it is an even number of 2 or more. Shaft rate in Hz is `e * 100 / 60 / (poles / 2)`. Added in rung 7.3 |

Rules. The bin of a frame is `int((time_us - first_time_us) / 1e6 / 0.04)`
(167). One g is 2048 raw (155, 168). Float means use
[CPython 3.12's Neumaier summation](https://github.com/python/cpython/blob/v3.12.0/Python/bltinmodule.c#L2444-L2473)
over the count (148). The final compensation is added only when it is nonzero
and finite, preserving infinity and NaN behavior. Rounding is Python's `round`,
half to even on the exact binary value. A
row with a cell that is not a number is skipped (161-164). A bin with no frame
has no entry.

The page reads `t`, `thr`, `mot`, `roll`, `pitch`, `yaw`, `v`, `a`, `g` and `z`
(`app.js:191`), and for the motor sound (rung 7.3) `m0` to `m3`, `e0` to `e3` and `poles`.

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
and whether the heavy worker is up. `skipped_facts` is an object mapping fact
types to the number of live facts skipped when building the published snapshot.
Facts without required join fields, with unusable field shapes, with a time
that is not RFC 3339, or with payloads that are not JSON objects are skipped. Only types with nonzero counts appear;
the object is empty before the first snapshot and when no facts were skipped.
Counts belong to the snapshot's W and survive a failed refresh with that snapshot.
One summary is logged when a refresh builds a snapshot with skipped facts.
The page calls this route every 10 seconds and shows W, how long ago it was
checked, and when Anam or the workbench is not answering.
