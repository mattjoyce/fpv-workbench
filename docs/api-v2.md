# HTTP API version 2

Version 2 adds source-relative quality lanes. [Version 1](api-v1.md) and its
bare routes keep their existing shapes.

## `GET /api/v2/lanes?id=<fact id>`

Reads the verified trace cache for a radio, blackbox or recording fact in the current
snapshot. It starts no job, opens no source media and never takes the heavy
slot. A blackbox fact selects its log index, defaulting to 1. Radio selects
log 1. Decoder version and source digest select the same cache key as extract.
Recordings select log 1 from `picture-stats` and `camera-motion`, keyed by the
recording sha256, each job version and ffmpeg version with binary digest.
Either cached job can contribute independently. Missing, damaged and failed
entries contribute no lanes; if neither usable log exists the answer is 404.
An unavailable ffmpeg version also answers 404.

The response has exactly `schema`, `id`, `bin_s` and `lanes`.

```json
{"schema":"workbench.lanes/1","id":"tx:example","bin_s":1,"lanes":[{"key":"rx_lq_min","label":"RX link quality","unit":"%","lo":0,"hi":100,"bad":"low","v":[99,null,85]}]}
```

Second n contains samples in [n, n+1) seconds from the source's first sample.
The final partial second is included, so a log shorter than one second gives
one bin. Empty seconds and seconds with only Missing cells are null. Missing
cells are skipped independently for each lane. Absent columns omit their lane.
An empty log gives an empty lanes array. Clock gaps beyond 2^20 seconds and
clocks that go backwards answer 422, bounding memory for damaged traces.

No source times or placements travel in this response. Place bin n at the
bundle's current `start + n * bin_s`. Superseding a fact's placement leaves the
response and its validator unchanged. The page renders any returned lane,
including future recording lanes, without a list of known lane keys.

| Key | Cached column | Unit | Aggregate | Display lo to hi | bad |
|---|---|---|---|---|---|
| rx_lq_min | rqly | % | minimum | 0 to 100 | low |
| rx_rssi_min | rss1 | dBm | minimum | -120 to -30 | low |
| rx_snr_min | rsnr | dB | minimum | -20 to 20 | low |
| tx_lq_min | tqly | % | minimum | 0 to 100 | low |
| tx_rssi_min | trss | dBm | minimum | -120 to -30 | low |
| tx_power_max | tpwr | mW | maximum | 0 to 1000 | none |
| throttle_mean | rc_throttle | % | mean of (command - 1000) / 10 | 0 to 100 | none |
| current_mean | current | A | mean | 0 to 100 | none |
| vbat_min | vbat | V | minimum | 0 to 26 | none |
| acc_z_mean | acc_z | g | mean of raw / 2048 | -8 to 8 | none |
| brightness | luma_mean | code | median | 0 to 255 | none |
| contrast | luma_sd | code | median | 0 to 128 | none |
| saturation | sat | code | median | 0 to 256 | none |
| sharpness | hf | code | median | 0 to 255 | none |
| motion | diff_prev | code | median | 0 to 255 | none |
| match | camera-motion quality | peak | median | 0 to 1 | low |
| breakup | union of picture signatures | share | flagged frames / picture frames | 0 to 1 | high |
| colour_loss | sat below colour_ratio of baseline | share | colour-loss frames / picture frames | 0 to 1 | high |
| colour_noise | chroma_hf and hf_exc outliers with low match | share | colour-noise frames / picture frames | 0 to 1 | high |
| tearing | rowjit relative to baseline | share | tearing frames / picture frames | 0 to 1 | high |
| snow | hf_exc and incoming camera match | share | snow frames / picture frames | 0 to 1 | high |
| frozen | diff_prev | share | frozen frames / picture frames | 0 to 1 | high |
| black | luma_mean | share | black frames / all frames | 0 to 1 | high |
| no_picture | flat, black or receiver-static measures | share | no-picture frames / all frames | 0 to 1 | high |

Recording picture lanes use full-size 8-bit code values. Match is the existing
camera-motion phase-correlation peak height, not an alignment score. Its sample
starts on the earlier frame of each consecutive pair, as the motion trace
records it. All lanes bin on their trace's own clock. Motion skips the Missing
frame-zero diff_prev. Medians skip Missing cells and average the middle two
values for an even count; an all-Missing second is null. The last match bin can
end before the last picture bin because there is one fewer frame pair.

Breakup lanes require a complete picture-stats log. They are appended after the
existing raw lanes and computed with `quality.DefaultParams`, also named by the
`workbench.quality/1` report. The report contract in [ARCHITECTURE](ARCHITECTURE.md)
defines the baseline, thresholds, failure selection and states. Breakup bins use
the clip's rational frame rate from frame zero. All eight shares lie in [0,1].
Damage shares divide by picture frames, excluding no-picture frames. Black and
no_picture divide by all frames. With zero picture frames the state is no-picture,
report damage shares are zero and damage lanes are null. Empty seconds are null.

The baseline normally comes from that clip's picture frames. If more than half
its frames fail under that baseline, the route also reads other recording caches
in the same session, through direct session membership or flight recording links,
and pools eligible picture frames from the same recorder,
identified by dimensions and nominal rational rate. Missing or failed donor
caches are skipped. No donor leaves the clip baseline in use. A donor cache
change can therefore change this recording's response and ETag. Placement times
still have no effect. Nothing is persisted and no job starts.

Colour loss uses saturation below 0.1 times baseline median. Colour noise requires
chroma_hf above baseline plus 3 MAD and hf_exc above baseline plus 6 MAD,
with incoming match below 0.1. Tearing requires rowjit above baseline plus 3 MAD
and the same low match. Regional tearing and colour noise also use picture
version 3 band maxima with incoming match strictly below 0.3. A regional
chroma burst measures positive colour change beyond co-located luminance
motion. It selects the largest row median in the maximum-chroma-HF window,
subtracts the median across all rows and clamps at zero. Equal-HF ties choose
the larger local burst. The row background reduces broad colour shifts and row medians reject minority text. It must
exceed the larger clip and symmetric one-second-radius local median plus 6 times the larger unscaled MAD. A clip without measured bursts has a zero burst reference. Missing or measured-zero burst cannot flag even at that zero threshold. Combining it
with band luma jitter above 6 MAD establishes regional tearing. Combining it
with band chroma HF above 6 MAD establishes regional colour noise independently
of snow. Snow requires excess HF and low match independently of
chroma, so snow does not imply a colour frame. Plain hf only identifies receiver
static, with hf at least 25, sat at most 1 and measured frame difference at least
30. Flat and black frames also count as no-picture. These frames are excluded
from baselines and damage. The reported Params use breakup_min_frames 3 and regional_min_frames 1. The report state uses zero picture frames or at least
0.8 no-picture share first, then at least three flagged picture frames or one corroborated regional frame,
otherwise clean. The report includes a regional share and regional_measured_frames coverage. The original integer bar
still tolerates one or two isolated whole-frame flags. Transition picture shares remain
visible even in a no-picture second.

The raw match lane keeps its original earlier-frame clock. Damage signatures
attach each pair's match to its later picture frame. Frame zero and absent
motion have no match. Snow is null without any matched picture frames in the
bin. Partial coverage makes match-gated damage shares lower bounds over all
picture frames. Colour loss and frozen remain available without motion. Regional evidence
requires measured incoming match and chroma burst, with the same lower-bound coverage caveat.
VID00002 s101 retains colour_loss 4/60 and colour_noise 3/60. The retained colour
ratio was selected on training clips, not to meet a requested s101 share.
Known misses, including steady-picture narrow damage, remain in the oracle. The regional path catches colour bands and does not yet catch light tearing. The 12-12 footage was reused across about 12 design candidates and is training data.

Recording responses with picture quality add `basis`, containing baseline_basis,
baseline_clips, optional baseline_note and optional skipped donor id/reason
pairs. Missing, failed, unverifiable, unreadable or invalid donor traces are
skipped and named here. Target failures keep the status contract below. A zero
saturation baseline has a note that colour_loss is disabled. Basis participates
in the response digest and ETag. No job starts.

Column decimals are applied before conversion. Values are neither clamped nor
normalised. `lo` and `hi` are fixed display hints, without per-log baselines.
`bad` is the direction of concern, `low`, `high` or `none`. The page colors
concern towards red and neutral context by blue intensity. Power, battery,
current, throttle and acceleration have no inferred quality threshold.

The response is JSON with `Cache-Control: no-cache`. A strong `ETag` is the
quoted SHA-256 hex digest of the exact response bytes. `If-None-Match` accepts
that tag, lists, weak equivalents and `*`, returning 304 with no body. A
nonmatching validator returns 200. HEAD has the same headers without a body.

| Status | Meaning |
|---|---|
| 200 | Cached trace read successfully, including an empty lanes array |
| 304 | Representation matches If-None-Match |
| 400 | Missing or empty id |
| 404 | Unknown or unsupported fact, absent or damaged cache, failed job, unavailable decoder version, or absent log index |
| 422 | The cached trace's clock goes backwards or spans over 2^20 seconds |
| 500 | No snapshot, an invalid cached trace, or a cache I/O failure |

Repeated query parameters use the last value. Errors are `{"error":"text"}`.
Unexpected failures are logged once at the HTTP boundary.

## `GET /audio/<12 hex digits>`

The stereo mix of the sound recording `rec:<hex>`, as AAC in MP4, with byte
ranges and an `ETag`. In a session bundle a recording of kind `sound` carries
this path as `audio_url`, and has no `url`. The first request makes the mix in
the cache, under the heavy slot, keyed by the recording's sha256, the job
version and the ffmpeg version. The recording must be an A-format WAV with the
tracks FLU, FRD, BLD and BRU. Left and right are two cardioids facing the mic's
sides, exchanged when the header says the mic was upside down. The first sample
of the mix is the first sample of the recording.

| Status | Meaning |
|---|---|
| 200, 206 | The mix, or the range asked for |
| 400 | Not 12 hex digits |
| 404 | No such fact, a fact that is not a sound recording, or no file in the data root |
| 500 | The mix failed: a digest that differs, a layout that is not A-format, or ffmpeg |
| 503 | The job worker or the heavy slot did not answer in time |

## Remote jobs (`/api/v2/jobs`)

When `jobs_token_file` is configured on `workbench serve`, an authenticated
HTTP command channel runs allow-listed `workbench <command>` child processes
beside the server's disks and cache. Viewer routes (`/`, `/static/`, `/video/`,
`/audio/`, `/api/v1/*`, `/api/v2/lanes`, `/api/status`) stay open to the
tailnet with no login.

Every `/api/v2/jobs` request must present `Authorization: Bearer <token>`
matching the single-line secret in `jobs_token_file` (re-read per request and
compared in constant time). If `jobs_token_file` is unset or unreadable, every
job route answers `503 Service Unavailable`. A missing or mismatched token
answers `401 Unauthorized` with `WWW-Authenticate: Bearer realm="fpv-workbench"`.

### `POST /api/v2/jobs`

Starts an allow-listed workbench command as a child process in its own process
group using the server's configured `--config` file.

```json
{"command":"extract","session":"2026-12-12-peace-park","args":["--no-video"]}
```

Only listed commands and flags are accepted; arbitrary file paths, `--config`,
`--out`, `clean -in/-out/-bbl`, `clean --profile @file.json`, `serve`, and
`config` are refused with `400 Bad Request`:

| Command | Allowed shape |
|---|---|
| `version` | no arguments |
| `doctor` | `[--json]` |
| `status` | `<session> [--json]` |
| `extract` | `<session> [--no-video] [--no-audio] [--retry]` |
| `align`, `events`, `quality` | `<session>` |
| `propose` | `<session> [--dry-run]` |
| `remux` | `<session> [--clip rec:<12 hex>]` |
| `clean` | `--list-profiles` or `<session> [--profile <id>] [--clip rec:<12 hex>]` |
| `hash` | `<session> [--verify]` |
| `explain` | `<id> [--session <session>]` |
| `cache` | `show [--json]` or `prune (--all \| --older-than <positive-duration>)` |

Returns `202 Accepted` with `Location: /api/v2/jobs/<id>` and a
`workbench.job/1` body. At most 4 jobs may run concurrently (`429 Too Many
Requests` when full); heavy commands still coordinate through the shared heavy
slot.

### `GET /api/v2/jobs`

Returns `200 OK` with `schema: "workbench.jobs/1"` and a list of running and
recent job summaries (up to 64 completed jobs retained, newest first).

### `GET /api/v2/jobs/{id}`

Returns `200 OK` with `schema: "workbench.job/1"`, including `state`
(`running`, `succeeded`, `failed`, `canceled`), `started_at`, `finished_at`,
`exit_code`, live progress `log` (stderr, capped at 4 MiB), `stdout` (when
finished, capped at 16 MiB), and parsed JSON `report` when `stdout` is a valid
JSON document. Unknown job IDs answer `404 Not Found`.

### `DELETE /api/v2/jobs/{id}`

Stops a running job by sending `SIGTERM` to its process group (escalating to
`SIGKILL` after 5 seconds) and returns `200 OK` with the job snapshot. Calling
`DELETE` on an already-finished job returns `200 OK` idempotently.

### CLI client

```sh
workbench --remote http://<unraid-tailnet>:8810 doctor --json
workbench --remote http://<unraid-tailnet>:8810 extract 2026-12-12-peace-park
workbench --remote http://<unraid-tailnet>:8810 propose 2026-12-12-peace-park --dry-run
```

By default the client reads its bearer token from
`~/.config/secrets/fpv-workbench/jobs.token` (overridable with
`--remote-token-file <path>` or `FPV_WORKBENCH_REMOTE_TOKEN_FILE`). It streams
remote progress logs to stderr while polling, cancels the remote job on local
`SIGINT`/`SIGTERM`, writes the remote `stdout` verbatim, and exits with the
remote command's exit code (or exit 2 for local usage/allow-list errors, exit 3
for transport/auth/server errors).

## Cleaner Studio, Profiles & Queue (`/api/v2/profiles`, `/api/v2/studio/*`, `/api/v2/queue/*`)

Added in rung 6.5c to let the browser UI test analog video cleanup and colour
grading interactively, manage custom profiles, and enqueue full transforms and
SHA-256 sidecar hashing into an embedded loopback Ductile instance.

### Profiles (`/api/v2/profiles`)

- `GET /api/v2/profiles` — lists all built-in and custom profiles (from
  `profiles_dir`, if configured) plus `writable: true|false` and
  `profiles_dir_set: true|false`.
- `POST /api/v2/profiles` — validates and atomically writes a custom profile
  JSON file into `profiles_dir`. Built-in profile IDs are protected and return
  `409 Conflict`. Returns `503 Service Unavailable` when `profiles_dir` is not
  configured or not writable.
- `DELETE /api/v2/profiles/{id}` — removes a custom profile from
  `profiles_dir`. Built-in IDs return `409 Conflict`.

### Exact Previews (`/api/v2/studio/*`)

Bounded by an in-process preview concurrency semaphore (2) and never competes
for the heavy-slot lock. Prefers the NVMe cached remux when present so slider
changes do not touch spinning disks.

- `POST /api/v2/studio/preview-frame` — accepts `{session, recording_id,
  at_s, profile}` and runs the exact Go cleaner pipeline (`execute` +
  stationary OSD mask restore + 3D LUT grade) around `at_s`, returning
  `before_jpeg` and `after_jpeg` (base64 JPEG), frame dimensions, and timings.
- `POST /api/v2/studio/preview-clip` — accepts `{session, recording_id,
  at_s, duration_s, profile}` (clamped to `1..10s`, default `5s`) and renders a
  short MP4 clip using the configured encoder (`clean_encoder`), returning
  `video/mp4`.

### Embedded Ductile Queue (`/api/v2/queue/*`)

When `queue_url` and `queue_token_file` are configured (loopback Ductile
instance inside the container), these routes proxy queue inspection, submission,
and SSE events without exposing the Ductile bearer token to the browser:

- `GET /api/v2/queue/status` — returns Ductile health (`available`, `version`,
  `queue_depth`, `plugins_loaded`) and recent jobs/logs.
- `POST /api/v2/queue/clean` — enqueues a full `workbench clean` job
  (`{session, profile, clip?}`) via Ductile (`202 Accepted`).
- `POST /api/v2/queue/hash` — enqueues a `workbench hash` SHA-256 sidecar job
  (`{session, verify?}`) via Ductile (`202 Accepted`).
- `GET /api/v2/queue/events` — proxies Ductile's `/events` SSE stream so the
  Studio queue table and Explorer version list refresh automatically when a
  queued job finishes.
