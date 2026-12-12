# fpv-workbench architecture (draft, 2026-12-12)

Worked out with Matt on 2026-12-12 after the 12-12 Peace Park session, where every stage below was done by hand. Primary lens: Hickey x Armstrong. The Before pass of rung 1.4 is in `reviews/luminary-ladder-2026-12-12/review.md`; finding ids in brackets below point there.

## One binary, two faces

- **`workbench <command>`**, for stages 2 to 4. Invoked by Claude working in the fpv folder, or any AI agent, given the session folder and Anam. Plain commands, JSON out, deterministic, safe to rerun.
- **`workbench serve`**, stage 5: the explorer Matt uses in his browser.

## The stages of a session

| Stage | Who | What | Anam |
|---|---|---|---|
| 0. Drop | Matt | copy or LocalSend into `fpv/inbox/` on the ThinkPad | none |
| 1. Ingest | Claude in fpv, with a skill | file into `flights/<date-site>/evidence/` with SHA256SUMS; check clocks (phone against radio from a photo of the radio, the Zoom's clock); EXIF times and GPS; site; weather; street map and aerial; Matt's journal | **first submission**: import, session (stated or bounded times), site, photos and documents, radio logs (the radio's clock is set), weather |
| 2. Extract | `workbench extract` | per file, pure: decode blackbox, parse radio, clip and WAV facts, features (throttle, gyro, accelerometer traces; OSD ticks; camera motion; per-second quality indices; audio loudness and motor-tone band) | none: derived cache |
| 3. Align | `workbench align` | joins onto the radio clock: blackbox to radio (throttle fit), video to blackbox (gyro against camera motion, OSD timer as a check), audio to blackbox (predicted motor tone from eRPM against the spectrogram); packs from power-ons | **second**: blackbox logs, clips and WAVs with `synced` placements and residuals; packs |
| 4. Interpret | `workbench events`, confirmed by Claude or Matt | crash, knock, turtle, pull, blocked arm, mode change; flight summaries | **third**: events, first findings |
| 5. Explore | Matt in the browser, Claude in conversation | spans, findings, notes | ongoing; corrections supersede |

Stage 1 is the gate: alignment hangs off the radio log, so ingest must confirm the radio logs are there and the phone-to-radio offset is known. With stage 1 right, stages 2 to 4 run unattended.

## The seam: the workbench proposes, fpv disposes

- The workbench writes **proposed** facts files (JSONL, the envelope `anam_submit.py` already takes) into the session's place in fpv, and derived files into its own cache. It never posts to Anam.
- fpv keeps the record's writing side: the facts files, placements, and `anam_submit.py`, next to the data they describe (Matt, 2026-12-12).
- Anam is read by the workbench with the reader token, for what is already known (an earlier submission, a superseded time).

Hickey's reading of the per-day builder scripts (`work/<date>/build_facts.py`): they complect measurement, hand-typed judgement, a pack mapping and id rules. Split them: the measured part becomes the workbench's general code; the judgement becomes data, a small **session file** Claude fills in at ingest (pack order such as 32415, battery names, where Matt stood, notes) that the workbench reads.

Rules for the seam (review 1.4):

- **Judgement is input, never edited output** (H1). The session file also carries a judgement section keyed by fact id (title, summary, outcome, note), written by Claude or Matt after a look, read by `propose`. A proposal is the measured fields plus that section. Nobody edits a generated facts file; a correction goes into the session file and `propose` runs again.
- **One producer per fact type per session** (H4). The workbench and `scripts/anam_measure.py` never both write facts of one type for one session. Which one owns the `fpv-analysis` types is a question for Matt (review, Q2).
- **One file per Anam source** (H5). A facet's source is part of its identity and each token writes only its own types, so proposals for `fpv-analysis` and for `fpv-records` are separate files.
- **Ids do not move when evidence improves** (H2). An event already on Anam keeps its id; a new one is named from things a better alignment cannot change. So proposing events needs Anam, and `propose` refuses to mint event ids while Anam is down.
- **A proposal is a pure function** (H6) of the evidence, the session file, the workbench version and the ids on Anam. No run time in a payload, lines in a fixed order, fixed rounding per field. Rerunning gives the same bytes, so resending is a no-op.

## Where state lives

The one copy of this table (LADDER.md points here).

| What | Kind | Owner | Workbench may |
|---|---|---|---|
| Anam ledger | facts, immutable, superseded by id | Anam daemon on the ThinkPad | read (reader token) |
| Evidence and SHA256SUMS | raw files, immutable, sha256 in Anam | fpv folder (NAS) | read |
| Session file, with its judgement section | judgement, written at ingest and after review | fpv folder, Claude and Matt | read only |
| Proposed facts files | the record's input, generated | fpv folder | write its own files only, by the writer in "Armstrong" below |
| Placements files (`anam/placements-<date>.json`) | the record's input, written by hand or script today; their `csv` and `event` fields point into fpv's ignored `work/` | fpv folder | read, as history and test oracle |
| Test oracles (12-12 events, placements, counts) | expected outputs for parity | fpv today, `events.json` only under ignored `work/` (the only copy); `testdata/` here after rung 1.5 | copy, with provenance |
| Derived: decoded traces, features, indices, MP4 remux, audio mixes | values computed from evidence | workbench cache, on local disk | create, delete, rebuild; keyed by source sha256, job version and tool version |
| Failed-job results | values, the reason a job failed on one input | workbench cache, same key as a success | create, delete |
| Temp files and the heavy-slot lock | in-flight work | workbench cache | create, remove; a stale temp file is garbage |
| Anam snapshot in `serve` | a value at a watermark W, in memory | `serve` process | rebuild from Anam at any time |
| Config for one machine | data root, Anam URL, token path, cache, address | that machine, outside git; example in the repo | read |
| Reader token | secret | `~/.config/secrets/anam_fpv/` on each machine | read by path, never print |
| Links (`#s=...&t=...&to=...`) | values held by Matt's notes and Anam findings | wherever they were pasted | keep resolving, forever |
| The workbench | code, example config, small test data | fpv-workbench repo | everything |

Nothing in the workbench is the only copy of anything.

## A placement is a value with its evidence

Every alignment produces a placement: the file, its start on the radio clock, the method, the residual, the cross-checks, and a confidence. Placements are data, not numbers inside scripts. When an aligner improves, rerun it and resend: Anam supersedes, every view follows.

12-12 gives the test set: radio and blackbox by throttle (`scripts/radio_bbl_match.py`), five clips by OSD tick read by eye (good to about 0.2 s), and a known check (clip 6 at 200 s reads 02:52 with CRASH FLIP).

## Armstrong: each part fails alone

- Every extract, align and index step is a job on one file or one pair, run one at a time (Matt's rule), with a timeout, written to a temp file and renamed on success. A failed job costs one result and reports why.
- **One heavy slot per machine** (A1). `serve` and the command line are separate processes, so sharing queue code is not enough. A heavy job (decode, remux, frame work) first takes an exclusive lock file in the cache directory, and the tool it starts inherits that descriptor, so the slot stays taken while the tool runs even if the workbench is killed. Temp file names are unique per process. The cache is on local disk, never the NAS, because locks over the share are unreliable. Decode scratch files go under `<cache>/tmp`, which the next job holding the slot empties. Extract reads each evidence file from the share once, copying it into a file in `<cache>/tmp` that is unlinked as soon as it is made, and hashes it on the way; the job reads that copy, so memory stays flat whatever the log's size, a cache hit costs the copy and nothing more, and no copy outlives the process. The queue owns that copy from the moment the job is handed to it, through the job's `Release`, and closes it only once the worker is done and the job's function has returned, so a caller cancelled during the copy does not take the input from under the job.
- **Only a cache miss takes the slot.** Cached reads and byte ranges in `serve` never wait on it. `align` only reads the cache, and the one tool it starts is `blackbox_decode --help`, for the decoder's version that names the cache entries, so it never takes the slot.
- **A failure is a result** (A2). A job that fails on its input stores the reason under the same key a success would use and is not retried until the key changes (new job or tool version) or the caller asks. A failure the environment caused, a timeout, a full disk, an input file the share would not deliver or a tool killed from outside by SIGKILL, SIGTERM or SIGHUP (the out-of-memory killer, a shutdown), is stored with `retryable` set and tried again by the next request. A tool that crashed on its own signal (SIGSEGV, SIGBUS, SIGABRT, SIGFPE, SIGILL), as a decoder does on a malformed log, failed on its input and is not retryable. A stop asked for by the caller, and a tool that will not die, store nothing for the input. In `serve`, the supervisor restarts a dead worker up to a limit in a window, then reports it down.
- **The caller supervises one-shot commands** (A5). An agent reads the JSON report and the exit code and decides what to rerun; the report says which failures a retry could fix.
- **Which commands need Anam** (A6). `extract` and `align` read only the session folder and the session file, so they run with Anam down. `status` and `serve` degrade and say so, with the last W they saw. `propose` writes measured facts and marks its diff against Anam unknown, and refuses to mint event ids.
- **The error kernel** (A7) is the one write into fpv. A single writer holds an allow-list of output paths, writes a temp file and renames it in the target directory, and never writes under `evidence/`. Every other part may crash.

| Failure | Noticed by | What happens | Restarted by |
|---|---|---|---|
| Anam down (it was, after a reboot, on 12-12) | the reader, typed error | as "Which commands need Anam" above | Matt or a unit on the ThinkPad; the workbench retries on the next call |
| Token missing, refused or expired | the reader, typed error, token named never printed | same as Anam down, reported as a token problem | Matt copies the token |
| Anam answers with an unknown definition version or field | the reader | reads tolerate added fields; `propose` validates against the live definition and stops on a mismatch | a workbench change |
| Anam answer cut short (pagination, if /v1 pages) | the reader follows every page; a broken cursor is an error, never a short list | command fails with exit 3 | the caller |
| Data root unreachable or the mount hung | a probe in a goroutine abandoned after a timeout | "data root not answering"; no job starts | the caller, once the NAS is back |
| ffmpeg or blackbox_decode hangs | the job timeout | process group killed, temp removed, result `failed` with the reason; if the kill does not return, the slot is marked wedged and `doctor` says so | the supervisor (serve) or the caller (CLI) |
| ffmpeg or blackbox_decode dies, or a log will not decode | non-zero exit or unreadable output | stored as a failed result (A2) | not retried until the key changes |
| Evidence sha256 differs from SHA256SUMS | the job, before use | refused, reported; evidence is never "fixed" | Matt or ingest |
| Two processes want a heavy job | the heavy-slot lock | the second waits with a timeout, or reports busy | nobody needed |
| A placement's residual too large | align | reported, not proposed | a better aligner, or a person |
| Measured packs disagree with the session file | align | reported; packs not proposed for that session | the session file is corrected |
| A browser drops mid-stream | the write fails | handler ends; a remux it started finishes for the next caller | nobody needed |
| Cache disk full | the write fails | nothing partial (rename on success), job `failed`, `doctor` shows space, `workbench cache` prunes | the caller |
| `serve` itself crashes | systemd | restarted from nothing; all its state is rebuildable | a systemd user unit on the ThinkPad (rung 5.1) |

## Contracts

Each is a message between two parts that change at different times, so each carries a version and has one owner.

| Contract | Between | Owner | Version |
|---|---|---|---|
| CLI report | workbench and the agent that called it | workbench | `schema` field, `workbench.<command>/<n>` |
| Session file | ingest skill and Claude (fpv) and the workbench | workbench defines, fpv writes | a version field in the file |
| Proposed facts files | workbench and `anam_submit.py` | fpv's envelope, Anam's definitions | Anam definition version, checked at `propose`; a `//` header names source, workbench version and session |
| Cache entries | one workbench version and the next | workbench | path `<cache>/v<n>/<job>/...`; a manifest per entry (source sha256, job version, tool versions, result) |
| Trace files | `extract` and the commands that read its output (`align`, `serve`) | workbench | `schema` field in the file header, `workbench.traces/1` |
| Placements | `align` and the commands that read them (`propose`, `explain`, `serve`) | workbench | `schema` field in each placement, `workbench.placement/2`; the report that carries them is `workbench.align/1` |
| HTTP API | `serve` and the page | workbench | `/api/v<n>`; version 1 is today's Python routes and shapes (rung 5.1) |
| Links in the URL hash | the page and every note a link was pasted into | workbench | none; old forms keep resolving |

**The CLI report.** Stdout is one JSON document; logs go to stderr. It names the schema, the session and the workbench version, and lists one result per job (`ok`, `failed` or `skipped`, with a reason and whether a retry could help). The exit code is 0 when every job is ok, 1 when some jobs failed and the report is still valid, 2 for usage or config, and 3 when a dependency is not answering (data root, Anam, a tool). A run with both failed and skipped jobs exits 3, since the dependency has to be fixed first.

**The cache reports.** `workbench cache show --json` writes `workbench.cache.show/1`: size, entries, failures, damaged manifests, the filesystem the cache is on (a Linux filesystem the program does not know is named with its statfs magic number) and a wedged slot if there is one. `workbench cache prune` always writes `workbench.cache.prune/1` with the count of entries removed. Both carry `version`, `ok` and, when something failed, `error`, and print that document when the config will not load or the cache cannot be opened or pruned. Exit codes are as above: 2 for config or a directory that is not a cache, 3 when the heavy slot is busy or wedged.

**The extract report** (`workbench.extract/1`) adds the tool versions used, one result per file and a count of each status. A result names the job (`blackbox-decode` or `radio-parse`), the file relative to the data root, the sha256 of the bytes read (checked against `SHA256SUMS`, and `digest_declared` says whether one was listed), `status`, `cached`, `reason`, `retry_may_help`, the `cache_entry` path, a `logs` list and `warnings`. A blackbox file can hold several logs, so a result lists each: its index, frames, duration in seconds, firmware, flight modes and whether the log ended cleanly. A log the decoder wrote nothing usable for, such as one with a cut header, is listed with no frames and `unreadable` set, its reason is among the warnings, and the other logs of the file are kept. A radio log lists rows instead of frames. A warning is not a failure: it says what a reader of the traces must know, such as a firmware without a mode table. A file that differs from its `SHA256SUMS` entry is a failed result that is not retryable, never stored, and reported on each run.

**The align report** (`workbench.align/1`) has the common report fields and, for the session, `radio_utc_offset` (from the session file, absent when there is none, and then every time is the radio's own clock), `search` (how far and in what step a log was looked for), `radio_logs` (each radio log as `paired`, `never armed` or `no blackbox log`), `packs` and a `summary` with the placements and duplicates counted. It lists one result per file. A blackbox file's result (job `blackbox-align`) holds the `placements` of its logs, the `duplicates` it dropped, the logs it could not place (`unplaced`, each with its reason, which makes the file `failed`) and `warnings`. A radio log's result (job `radio-read`) says only whether its traces could be read. A file with no cached traces is `skipped` and retrying helps once `extract` has run; that is a step the caller missed and nothing is down, so the exit code is 2, the usage code. A decoder or data root that does not answer is `skipped` with exit code 3, which wins over 2. Once the data root has not answered, every later file that would need it again (one with no declared digest) is skipped without a read, so a hung mount costs one timeout and not one per file; a file with a declared digest needs only the cache and is still read. A file whose extract job failed is `failed` with that reason. Align reads the cache and the session folder only, starts no tool but `blackbox_decode --help` (the decoder's version is part of a blackbox log's cache key) and takes no slot, so it is not a heavy job and runs beside a decode. The same inputs give the same bytes.

Align pairs the armed radio logs with the blackbox logs in time order. The blackbox logs are in flash order: files by name with each run of digits read as a number, so `btfl_1000` follows `btfl_101`, and logs by index; every file of several logs, such as a whole-flash dump, also orders the logs it holds or repeats, so a log found only inside one, or only in an earlier partial dump that a later full dump repeats, takes its real place. The order is a topological one over both, taking the first by name of the logs free to go next; dumps that contradict each other are settled by name. A radio log is armed unless every flight mode in it ends in `!`. A pair must be about the same length, within 5 s and 5 per cent, since a radio log runs from the arm and a blackbox log ends with it. The pairing that matches the most logs wins, and among those the one with the least difference in length. A log with no partner is reported, never guessed. A log whose decoded content, leaving out `energy`, equals another's is a duplicate and is neither paired nor placed again. A log in a file of its own is the original, and the same log inside a file of several is the copy, whatever the files are called. `energy` is left out because the decoder adds it up across the logs of one file, so a log inside a combined file carries the energy of those before it.

**Placements** (`workbench.placement/2`). A placement is a value and nothing edits it, and a better aligner makes a new one. It has `file`, `sha256` and `log` for the blackbox log; `radio_file`; `start`, the log's first frame on the radio clock, and `power_on`, the FC's power-on, each as text and as `start_ms` and `power_on_ms`. `start_ms` and `power_on_ms` are the radio's local wall clock, read as if it were UTC, as in the radio traces; they are not UTC, and the text carries the zone when the session file gives one. `offset_ms` is `start_ms` less the first row of the paired radio log, the reference, as a signed integer: the offset `analysis.placement` carries. `uncertainty_ms` bounds the start in whole milliseconds rounded up: the 10 ms search step for a `throttle-fit` or `sticks-fit`; for a `pack-power-on`, the pack's `power_on_spread_ms` plus the step plus how far the log's own stick fit is from the pack when there is one; and absent for a `first-row`, where it is unknown. Then `method`; `correlation`; `residual_us` for a `throttle-fit` only and `sticks_residual_us` for the other fitted methods, so a residual of the sticks is never read as the throttle's; `cross_checks`; `confidence`; `pack`, and `battery` when the session file names it; and `notes`. `correlation` and the residuals keep full precision, and the fixed scale Anam wants (three decimals and one) is applied when a placement becomes a fact, at rung 3.3; the cross-checks are rounded for reading. Version 2 added `offset_ms` and `uncertainty_ms` and moved the sticks' residual out of `residual_us`, which version 1 used for both, so a version 1 reader would misread it; hence the new number. The align report keeps `workbench.align/1`, since its own fields did not change and each placement names its version. The search is the legacy matcher's. The first frame is taken to be within 3 s of the radio's first row and tried in 10 ms steps, so a placement is good to the step. Of shifts that score the same, the one nearest zero wins. Every product that is summed is rounded before the add, so arm64, which would otherwise fuse the two, and amd64 give the same bits.

- `throttle-fit`: the radio throttle (CH3) against `rc_throttle`, by the best correlation. `correlation` and `residual_us` are the throttle's, the residual being the RMS difference in microseconds of pulse width. It needs the throttle to have moved on both sides (a standard deviation of 20 us, the legacy test) and a correlation of 0.95 or better, and the best shift must stand 0.05 above the best other peak of the search more than 100 ms away, so that a log the data cannot place, such as one punch with a like punch in the radio log beside it, is not placed by that fit, and a note says why.
- `pack-power-on`: for a log whose throttle did not move, as in a turtle. The blackbox clock counts from the FC's power-on and every log of a pack shares it, so the log is placed by the pack's power-on, the mean of the power-ons its throttle-fitted logs gave. A fit of the sticks that moved is a check on it. `correlation` and `sticks_residual_us` are the sticks' at that placement, and a note says how far the stick fit is from the pack. A stick fit more than 50 ms from the pack is used instead, with a note, since the pack's clock then does not explain the log; the note names the pack the log stays in, as the power-on its fit gives is within the 2 s that makes a pack.
- `sticks-fit`: for a log whose throttle did not move and whose pack has no throttle-fitted log, the sticks that moved are fitted, by their mean correlation, and it must reach 0.98 and stand out from its next peak as a throttle fit must. `correlation` and `sticks_residual_us` are those sticks'.
- `first-row`: nothing to fit and no pack, so the first frame is taken as the radio's first row. `correlation` is null, and neither residual nor `uncertainty_ms` is there.

`cross_checks` lists roll, pitch, yaw and throttle at the placement, each with its correlation, the gain and offset of the blackbox against the radio, RMS and largest difference in microseconds, and whether the radio stick moved. A stick that did not move has no correlation or gain. Yaw is compared with its sign reversed, as Betaflight's `rcCommand` has it. `confidence` is `high` for a throttle fit with a throttle correlation of 0.99 or better and every stick that moved at 0.9 or better, and for a `pack-power-on` whose pack has two or more throttle fits within 50 ms and at least one stick that moved, all at 0.98 or better; `low` for a `first-row` and for a `pack-power-on` with a stick that moved below 0.9; and `medium` otherwise, which is every `sticks-fit` and a log in which nothing moved. A stick the radio moved that the blackbox shows still has no correlation, and rules out `high`. The thresholds are compared with the correlations before they are rounded for the report.

Packs are the logs that share an FC power-on to within 2 s, numbered in time from 1, with the power-on, how far apart the logs put it (`power_on_spread_ms`) and the method that gave it. With a pack order in `session.yaml`, pack k is the battery `battery_names[pack_order[k] - 1]`. The count of packs measured must equal the entries in `pack_order`; the order itself cannot be measured, so it is taken from the file. When the count differs, `packs.status` is `disagree`, the reason says both counts, no pack is `proposed` and no placement has a battery, until the session file is corrected. Without a pack order `packs.status` is `unnamed`, so the packs are numbered and not named. The placements do not depend on the names.

**Trace files** (`workbench.traces/1`) are what `extract` leaves in the cache, as `<cache>/v1/<job>/<hash>/output`. The file is gzip. Its first line is one JSON header: the schema, a kind (`blackbox` or `radio`) and a list of logs. Each log has an index, its row count, `duration_us`, an `info` map of strings, `notes`, and its columns. A column has a name, a unit, a type, `decimals` (the real value is the stored integer divided by ten to that power) and, for a label column, `strings` (the stored integer indexes that list). After the header line come the data, log by log and column by column in header order, little-endian with no padding: `i32` columns take 4 bytes per row and `i64` columns take 8. An `i64` column is a clock and stores its first value and then each step from the one before. The value `-2147483648` in an `i32` column means no reading. A file written twice from the same input has the same bytes. The 20 blackbox logs of 12-12 take 5.6 MB and its 22 radio logs 77 KB. A new column or a different unit is a new job version, a change to this layout is a new schema number.

Blackbox columns, from `blackbox_decode --unit-rotation raw --unit-vbat V --unit-amperage A --save-headers`: `time_us` (since FC power-on), `rc_throttle` (1000 to 2000), `rc_roll`, `rc_pitch`, `rc_yaw` (centred on 0), `gyro_roll`, `gyro_pitch`, `gyro_yaw` and `acc_x`, `acc_y`, `acc_z` (raw; `info.acc_1g` is one g), `vbat` (V) and `current` (A) at three decimals, `energy` (mAh; the decoder adds it up across the logs of one file, so a log after the first starts from the total of those before it), `rssi`, `motor_0` to `motor_3`, `erpm_0` to `erpm_3` (hundreds of electrical rpm), `rx_signal`, `flags_raw` (the decoder's flag labels, as `strings`) and `flight_mode` (see below). A column the decoder did not write is left out and noted. Radio columns: `time_ms` (the radio's wall clock as written, read as if it were UTC, so differences are real time and no zone is guessed; the session's `radio_utc_offset` gives the zone), `rss1` (dBm), `rqly`, `tqly` (%), `tpwr` (mW), `fm` (labels), and the sticks as pulse widths in us, `stick_roll`, `stick_pitch`, `stick_throttle`, `stick_yaw` (radio channels 1 to 4, AETR). GPS is not extracted: the decoder's GPS files are not read.

**Completeness.** The decoder writes one CSV row for each valid main frame and prints the count as `Frames N` in its summary for the log, so rows and count agree on all 20 logs of 12-12 and on the 20 inside `btfl_all.bbl`. A decoder that cannot finish writing, on a full disk, still exits 0, so the rows written for each log are compared with its count and a CSV that stops in the middle of a row is refused. The rows written are those kept and those the parser skipped (a cell it cannot read in the time column, a CSV error, a row of the wrong width), so one bad row is a note and not a failed file. Every log the decoder printed a count above zero for must have a CSV, so a log missing whole, beside others or alone, is caught too. Either is a transient failure and nothing is stored as ok. A log the decoder printed no count for is kept with a note.

**Mode flags.** On Betaflight 2026.6.0-alpha the decoder labels `flightModeFlags` with an older bit layout, one bit off: it prints ARM as `ANGLE_MODE`, ANGLE as `HORIZON_MODE` and HORIZON as `MAG`. A table keyed by the firmware named in the log header (`Betaflight 2026.6.0-alpha`) maps each label to what it means, after decoding. Armed with angle set is `angle`, with horizon set `horizon`, otherwise `acro`, and anything without the arm bit is `disarmed`. A firmware that is not in the table gets no `flight_mode` column, a warning, and its raw labels in `flags_raw`. The table is in `internal/blackbox/modes.go`, and its revision is part of the decode job's version.

**Tool versions.** `blackbox_decode` has no version option; its help banner has only a build time. The tool version in the cache key is that time plus the first digits of the binary's sha256, so two builds never share results. The decoder used on the Mac and the ThinkPad is Betaflight's blackbox-tools at commit `49e18ca`. Its path, and those of `ffmpeg` and `ffprobe`, are set in the machine config and default to a PATH lookup.

**Session file.** Ingest writes `flights/<date-site>/session.yaml`. Version 1 uses YAML, validated by Ashlar. The day’s `radio_utc_offset` is a signed local-minus-UTC offset such as `"+05:30"`. Each entry in `pack_order` is a one-based index into `battery_names`. Repeated entries record reuse. The author supplies `pilot_position` and `notes` as text and keys `judgement` by Anam payload fact ID. Each judgement supplies one or more of `title`, `summary`, `outcome` and `note`. Empty lists, empty text and an empty judgement mapping allow an incomplete ingest. An older folder without the file has unknown metadata. A malformed file fails the read. [Schema](../internal/session/session.schema.json) · [Example](session.example.yaml)

The local inventory lists regular files under `evidence/` by data-root-relative path and size. Each `SHA256SUMS` names paths relative to its own directory. An unlisted file has an unknown digest. The job that uses a file verifies the declared digest. Inventory skips dotfiles and rejects duplicate or unresolved manifest entries.

The session reader takes an Anam session ID and returns its admitted facts, including indirectly linked facts, at one watermark. The adapter preserves payload JSON, including timing bounds. An offline session has no watermark. An empty read at W = 0 has one. Building a session joins these inputs without writing to them.

**Cache keys.** Content keys only, the source's sha256 plus the job version plus the version of any external tool. A cache entry is never stale, only present or absent; old entries are garbage for `workbench cache` to prune. A command that reads cached traces asks `extract.Traces` for an evidence file. That builds the key, from the digest the manifest declares and the decoder version, so no reader holds key logic of its own, and it says whether the file was never extracted or its job failed.

**The cache directory** holds a marker file, `.fpv-workbench-cache`, whose text names the layout (`fpv-workbench cache layout 1`). The store writes it into an empty directory, or into one that holds only what the workbench makes, and refuses any other directory. `workbench cache prune` refuses a directory without the marker, since it deletes what lies below `v1`.

## Agent-facing command line

- `workbench status <session>`: what is there, what is extracted, aligned, proposed, on Anam.
- `workbench extract <session>`, `align <session>`, `events <session>`: each idempotent, JSON summary on stdout, details in the cache, exit code as in "Contracts".
- `workbench propose <session>`: writes the facts files for the next submission and says what changed against Anam (new, superseding, unchanged).
- `workbench explain <placement or event>`: the evidence behind one result, for the agent or Matt to judge.
- `workbench serve`, `workbench doctor`.

## Machines

- **ThinkPad**: data drop, Anam, the fpv sessions with Claude, `workbench` built from a release, `serve` on the tailnet.
- **Mac M1**: development and dev orchestration; push to GitHub. Can test against the NAS and Anam over Tailscale with its own cache.
- **GitHub** `mattjoyce/fpv-workbench`, public, branch `main`, primary. NAS and ThinkPad clones pull.

## Decided since the draft (Matt, 2026-12-12, on the Mac)

- Licence: Apache-2.0.
- Events: "use the events we have in anam, and suggest new if needed". The events already on Anam are the reference set the workbench matches and builds on; it proposes new ones when it finds them. A new kind is a written suggestion to Matt, never a facts line, since a type change needs his say.
- Anam client: "reuse anam if possible". Prefer a public reader package exported from anam over a second client here; a small /v1 reader only if anam cannot export one. Rung 1.4 adds one condition. Import the export only if it is a leaf package (standard library only, no ledger or daemon code behind it) with tagged versions. Either way the workbench defines the reader interface where it is used, so the choice is one adapter. The live reader is rung 2.15.

- Test data (review Q1): small derived oracles from real sessions (placements, events, counts, a few trimmed CSV rows) may live in `testdata/`. Raw evidence, photos and GPS never do. Tests that need the full data skip without the data root. The gate fails on coordinate-shaped numbers under `testdata/`.
- Branch protection: the `quality / gate` check binds admins too. Work reaches `main` through a pull request per rung, merged when CI is green.
- A combined blackbox file (such as `btfl_all.bbl`) is found by content. Logs whose sha256 matches logs already in the session are noted as duplicates and not decoded twice. The file name is never the test.
- `radio_bbl_match.py` in fpv is marked deprecated, pointing at `workbench align`, once 3.1 matches. It is deleted after a few real sessions go through `workbench align` without surprises.
- Measured facts (review Q2): `workbench propose` takes over the blackbox, radio log and recording types from `anam_measure.py` at rung 3.3. `anam_measure.py` keeps weather and configs. `anam_submit.py` stays the only writer to Anam.
- Mentoring luminaries (review Q5): Hickey x Armstrong on every rung, plus one extra pair where the rung's seam calls for it. Rung 3.3 adds Brooker x Helland.
- Event ids (review Q3): existing ids stay. A new event's id is `event:<date>-<log 12 hex>-<offset ms>`, from evidence only, and the pack is a field, so a corrected pack is an ordinary supersession. Anam's definition allows it (`^event:[a-z0-9][a-z0-9-]*$`, read live at W 453).
- Review gate (review Q4): measured facts and events marked `inferred: true` go to Anam as they surface, and Matt corrects by supersession. His OK is needed first only for a new event kind, a retraction, or a judged title or summary in his name.
- Anam on the Mac: the reader token lives at `~/.config/secrets/anam_fpv/reader.token`, and agents here may read the live daemon.

## Open

- A placement's residual. Anam's flight and recording types have no number field for it, only `timing.basis` and a free-text `timing.note`. Rung 3.3 decides how a residual travels, and a new field is a definition change that needs Matt's say.
