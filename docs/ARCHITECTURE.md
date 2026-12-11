# fpv-workbench architecture (draft, 2026-12-12)

Worked out with Matt on 2026-12-12 after the 12-12 Peace Park session, where every stage below was done by hand. Primary lens: Hickey x Armstrong.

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

## Where state lives

| What | Kind | Owner | Workbench may |
|---|---|---|---|
| Anam ledger | facts, immutable, superseded by id | Anam daemon on the ThinkPad | read |
| Evidence | raw files, immutable, sha256 in Anam | fpv folder (NAS) | read |
| Session file, facts files, placements | judgement and the record's input | fpv folder | write proposals only |
| Derived: decoded CSV, features, indices, MP4 remux, audio mixes | values computed from evidence | workbench cache | create, delete, rebuild; keyed by source sha256 and job version |
| The workbench | code, config | fpv-workbench repo | everything |

Nothing in the workbench is the only copy of anything.

## A placement is a value with its evidence

Every alignment produces a placement: the file, its start on the radio clock, the method, the residual, the cross-checks, and a confidence. Placements are data, not numbers inside scripts. When an aligner improves, rerun it and resend: Anam supersedes, every view follows.

12-12 gives the test set: radio and blackbox by throttle (`scripts/radio_bbl_match.py`), five clips by OSD tick read by eye (good to about 0.2 s), and a known check (clip 6 at 200 s reads 02:52 with CRASH FLIP).

## Armstrong: each part fails alone

- Every extract, align and index step is a job on one file or one pair, run one at a time (Matt's rule), with a timeout, written to a temp file and renamed on success. A failed job costs one result and reports why.
- A supervisor reruns what is missing or stale. `serve` and the command line share the same queue code.
- Named failures, each with a supervisor or a clear report: Anam down (it was, after a reboot, on 12-12); NAS unreachable; ffmpeg or blackbox_decode hangs or dies; a log that will not decode; a placement whose residual is too large (reported, not submitted); a browser that drops mid-stream; the cache disk full.

## Agent-facing command line

- `workbench status <session>`: what is there, what is extracted, aligned, proposed, on Anam.
- `workbench extract <session>`, `align <session>`, `events <session>`: each idempotent, JSON summary on stdout, details in the cache, exit code meaningful.
- `workbench propose <session>`: writes the facts files for the next submission and says what changed against Anam (new, superseding, unchanged).
- `workbench explain <placement or event>`: the evidence behind one result, for the agent or Matt to judge.
- `workbench serve`, `workbench doctor`.

## Machines

- **ThinkPad**: data drop, Anam, the fpv sessions with Claude, `workbench` built from a release, `serve` on the tailnet.
- **Mac M1**: development and dev orchestration; push to GitHub. Can test against the NAS and Anam over Tailscale with its own cache.
- **GitHub** `mattjoyce/fpv-workbench`, public, branch `main`, primary. NAS and ThinkPad clones pull.

## Decided since the draft (Matt, 2026-12-12, on the Mac)

- Licence: Apache-2.0.
- Events: "use the events we have in anam, and suggest new if needed". The events already on Anam are the reference set the workbench matches and builds on; it proposes new ones when it finds them.
- Anam client: "reuse anam if possible". Prefer a public reader package exported from anam over a second client here; a small /v1 reader only if anam cannot export one. Settled in rung 1.4.

## Open

- Review gate, as a rule: do proposed events and titles wait for Matt's OK each session, or go straight to Anam and get corrected later? The answer above covers what to propose, not when it is submitted.
