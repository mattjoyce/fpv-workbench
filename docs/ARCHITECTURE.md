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
- **One heavy slot per machine** (A1). `serve` and the command line are separate processes, so sharing queue code is not enough. A heavy job (decode, remux, frame work) first takes an exclusive lock file in the cache directory. Temp file names are unique per process. The cache is on local disk, never the NAS, because locks over the share are unreliable.
- **Only a cache miss takes the slot.** Cached reads and byte ranges in `serve` never wait on it.
- **A failure is a result** (A2). A job that fails on an input stores the reason under the same key a success would use and is not retried until the key changes (new job or tool version) or the caller asks. In `serve`, the supervisor restarts a dead worker up to a limit in a window, then reports it down.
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
| HTTP API | `serve` and the page | workbench | `/api/v<n>`; version 1 is today's Python routes and shapes (rung 5.1) |
| Links in the URL hash | the page and every note a link was pasted into | workbench | none; old forms keep resolving |

**The CLI report.** Stdout is one JSON document; logs go to stderr. It names the schema, the session and the workbench version, and lists one result per job (`ok`, `failed` or `skipped`, with a reason and whether a retry could help). The exit code is 0 when every job is ok, 1 when some jobs failed and the report is still valid, 2 for usage or config, and 3 when a dependency is not answering (data root, Anam, a tool).

**Session file.** Ingest writes `flights/<date-site>/session.yaml`. Version 1 uses YAML, validated by Ashlar. The day’s `radio_utc_offset` is a signed local-minus-UTC offset such as `"+05:30"`. Each entry in `pack_order` is a one-based index into `battery_names`. Repeated entries record reuse. The author supplies `pilot_position` and `notes` as text and keys `judgement` by Anam payload fact ID. Each judgement supplies one or more of `title`, `summary`, `outcome` and `note`. Empty lists, empty text and an empty judgement mapping allow an incomplete ingest. An older folder without the file has unknown metadata. A malformed file fails the read. [Schema](../internal/session/session.schema.json) · [Example](session.example.yaml)

The local inventory lists regular files under `evidence/` by data-root-relative path and size. Each `SHA256SUMS` names paths relative to its own directory. An unlisted file has an unknown digest. The job that uses a file verifies the declared digest. Inventory skips dotfiles and rejects duplicate or unresolved manifest entries.

The session reader takes an Anam session ID and returns its admitted facts, including indirectly linked facts, at one watermark. The adapter preserves payload JSON, including timing bounds. An offline session has no watermark. An empty read at W = 0 has one. Building a session joins these inputs without writing to them.

**Cache keys.** Content keys only, the source's sha256 plus the job version plus the version of any external tool. A cache entry is never stale, only present or absent; old entries are garbage for `workbench cache` to prune.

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

## Open

- Review gate, as a rule: do proposed events and titles wait for Matt's OK each session, or go straight to Anam and get corrected later? The answer above covers what to propose, not when it is submitted. Recommended in the review (Q4).
- Questions from the 1.4 review for Matt. Test data in the public repo (Q1, before 2.1), who produces the measured facts (Q2, before 3.3), the form of new event ids (Q3, before 4.2), mentoring luminaries (Q5).
