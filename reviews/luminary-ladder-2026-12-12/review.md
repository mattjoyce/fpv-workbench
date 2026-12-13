# Hickey x Armstrong, Before pass on the architecture and the ladder

Rung 1.4. Written 2026-12-12 by opus, before any server code. The lens is `pairs/hickey-armstrong.md` (Before pass) with the Hickey and Armstrong anchors from the Luminaries repo.

**Read.** `docs/ARCHITECTURE.md`, `docs/LADDER.md`, cards 1.4 to 8, `docs/history/HANDOFF-2026-12-12.md`. For grounding, read only, in the fpv folder, `explorer/server.py` and `README.md`, `scripts/radio_bbl_match.py`, `flight_events.py`, the heads of `anam_measure.py` and `anam_submit.py`, `work/2026-12-12/build_facts.py`, `anam/placements-2026-12-12.json`, one line of `anam/out/2026-12-12/analysis.jsonl`, `.gitignore`, and `.claude/skills/anam-fpv/SKILL.md`. Not read: the anam source, the other worktree (rungs 1.2 and 1.3), any secret.

Line numbers below are in those files as of this commit. `fpv:` means the fpv data folder.

## The card's questions, answered

### Data and process

| Values (data) | Processes |
|---|---|
| Evidence files, identified by sha256 | decode (blackbox_decode), parse (radio CSV) |
| SHA256SUMS, the session file | remux (ffmpeg), thin, index |
| Anam facts, as a snapshot at a watermark W | align (search for the best shift) |
| Derived files in the cache, and failed-job results | detect and classify events |
| Placements, events, proposals (facts files) | propose (diff against Anam), serve |
| Config, the URL hash of a link | the job queue and its supervisor |

Values hidden inside processes today, each a rule for the port:

- The Python server's Anam cache is a value with a 20 s clock on it, held in a module global (`fpv:explorer/server.py:33-47`). Worse, `session_bundle` writes `url`, `start` and `has_csv` into the cached payload dicts (`server.py:85-97`), so one request edits what the next one reads. In Go the Anam read is a snapshot value that carries its W, and a bundle is a new value built from it (H7).
- The global `HEAVY` lock (`server.py:28`) holds the policy "one at a time" inside request handling, so a 30 s remux holds a request thread. The queue in rung 2.2 replaces it, but a queue per process is not one queue (A1).
- The session folder is guessed from a recording path by regex (`server.py:75-81`), and a decoded CSV path from the evidence path (`server.py:105-115`). Rung 1.3 already makes location data.
- The per-day builder holds judgement as code (`fpv:work/2026-12-12/build_facts.py:11-13` pack map and blocked logs, `:32-40` outcomes, summaries and clips) and a value pinned only so resends stay no-ops (`:14`, `NOW`). See H1 and H6.
- The event classes and their mapping to Anam's kinds live in two scripts, not in data (H3).

### State

The where-state-lives table existed twice and both copies were short (H9). It now lives once, in `ARCHITECTURE.md`, with the rows that were missing. One thing today is the only copy and should not be. The 12-12 event oracle, `fpv:work/2026-12-12/events.json`, sits under `work/`, which fpv ignores (`fpv:.gitignore:3`), so it exists only on the NAS. The workbench itself holds no only copy, provided the cache is local and rebuildable and the session file stays in fpv.

### Failure

The full table (failure, who notices, what happens, who restarts) is now in `ARCHITECTURE.md` under "Armstrong: each part fails alone". Every failure the card lists has a named supervisor or a named report there. Failures the card missed, each a finding, are two processes running heavy jobs at once (A1), an input that fails the same way every time (A2), a hung NAS mount that no timeout reaches (A3), serve itself and the Anam daemon having no supervisor (A4), a refused or expired token, a definition version change on Anam, a partial read from Anam, an evidence file whose sha256 does not match SHA256SUMS (A4), and proposing events while Anam is down (H2, A6).

### Contracts

Six contracts, each now named in `ARCHITECTURE.md` with its owner and version field (A5, A8). The CLI JSON output and exit codes (the agent's supervision protocol). The session file (ingest skill to workbench). The proposal files (workbench to `anam_submit.py`, one file per Anam source, H5). The cache layout and entry manifest. The HTTP API. The link format in the URL hash, which is already pasted into lab notes and must keep working.

### Anam client (design level only)

Keep the decision Matt made, "reuse anam if possible", with one condition. Import an exported anam reader only if it is a leaf package, standard library only, with no ledger, SQLite or daemon code behind it, and tagged so the workbench pins a version. Otherwise write a small /v1 reader here. Either way the workbench defines the interface it needs where it uses it (CLAUDE.md, "Define interfaces where they are used"), so the choice changes one adapter and nothing else. In both cases the reader must return a snapshot with its W, follow pagination if /v1 pages (unverified), keep only admitted entries (`server.py:45`), fetch definitions for validating proposals, and return typed errors for down, refused token and bad response. This is new rung 2.15, so rung 2.1 does not wait on the other agent (L3).

## Findings

Severity is **must-fix** (wrong before the rung it touches starts), **should-fix** (will bite later), **consider**.

| Id | Lens | Finding | Severity | Disposition |
|---|---|---|---|---|
| H1 | Hickey | Measured and judged fields share one payload, and rerunning propose would overwrite the judgement | must-fix before 4.2 | Changed ARCHITECTURE seam, cards 2.1, 4.2 |
| H2 | Hickey | Event ids are built from radio-clock time and pack number, both of which change when alignment or pack order improves | must-fix before 4.2 | Changed card 4.2, ARCHITECTURE; id form is open question Q3 |
| H3 | Hickey | The workbench's event classes are not Anam's kinds; the mapping is hidden in a per-day script | should-fix | Changed card 4.1 |
| H4 | Hickey | Two producers of the same measured facts (`propose` and `anam_measure.py`) in one directory | must-fix before 3.3 | Changed ARCHITECTURE (one producer rule), cards 3.3, 1.5; which producer is Q2 |
| H5 | Hickey | Facts files must be split by Anam source; the proposal contract does not say so | should-fix | Changed ARCHITECTURE contracts, cards 3.3, 4.2 |
| H6 | Hickey | Run times, map order or float formatting in payloads turn every rerun into a supersession | should-fix | Changed ARCHITECTURE contracts, card 3.3 |
| H7 | Hickey | The Python server keeps an Anam value in a process and edits shared payloads in place | should-fix | Changed ARCHITECTURE, cards 2.1, 5.1 |
| H8 | Hickey | The cache key leaves out the external tool version; the mode-flag remap is a global constant, not data keyed by firmware | should-fix | Changed ARCHITECTURE, cards 2.2, 2.3 |
| H9 | Hickey | The where-state-lives table exists twice and both copies miss rows; one oracle is an only copy | should-fix | Changed ARCHITECTURE (one table), LADDER (pointer), card 1.5 |
| A1 | Armstrong | "Share the same queue code" is two queues in two processes, which breaks the one-at-a-time rule | must-fix in 2.2 | Changed ARCHITECTURE, card 2.2 |
| A2 | Armstrong | A supervisor that reruns whatever is missing loops forever on an input that always fails | should-fix | Changed card 2.2 |
| A3 | Armstrong | A hung NAS mount blocks a syscall that no Go timeout reaches | should-fix | Changed ARCHITECTURE failure table, cards 2.2, 2.4 |
| A4 | Armstrong | The failure list misses serve's own supervisor, token, definition and pagination failures, and sha mismatch | should-fix | Changed ARCHITECTURE failure table |
| A5 | Armstrong | For CLI commands the caller is the supervisor, so exit codes and the JSON envelope are the protocol, and they are undefined | must-fix before 2.3 | Changed ARCHITECTURE contracts, cards 2.3, 2.4 |
| A6 | Armstrong | Which commands need Anam is not stated, so Anam down could stop commands that never read it | should-fix | Changed ARCHITECTURE |
| A7 | Armstrong | The one write into fpv is the error kernel and has no rule of its own | should-fix | Changed ARCHITECTURE, card 3.3 |
| A8 | Armstrong | The message contracts have no version fields or owners; only the HTTP API is versioned, and only at 5.1 | should-fix | Changed ARCHITECTURE contracts |
| L1 | Hickey | Rung 1.5 braids moving with retiring; moving `explorer/` breaks it | must-fix before 1.5 | Changed cards 1.5, 3.1, 4.1, 5.2 |
| L2 | Hickey | Parity tests need Matt's flight data, the repo is public and CI cannot reach the NAS | must-fix before 2.1 | Changed card 2.1, LADDER; public data is Q1 |
| L3 | Armstrong | Rung 2.1 waits on the Anam client another agent is settling | should-fix | New card 2.15, LADDER, card 2.1, 2.4 blocked_by |
| L4 | Armstrong | Measured packs and the session file's pack order can disagree, and nothing says which wins | should-fix | Changed card 3.1 |
| L5 | Hickey | Rung 5.1 is page, API, cache telemetry and parity in one step | consider | Changed card 5.1 (page and API shapes unchanged first) |
| L6 | Hickey | Rungs 6 and 7 wait on serve though their computation does not | consider | Recorded no |

### H1. Measured and judged fields share one payload

**Claim.** A flight fact mixes measured fields (arms, times, `armed_s`) with typed judgement (`outcome`, `summary`) (`fpv:work/2026-12-12/build_facts.py:32-52`). Events mix measured `values` with titles and details (`:76-98`). Card 4.2:14 has the workbench fill the measured fields and leave titles and summaries to Claude or Matt, so two hands write one payload. Anam supersedes the whole payload (`fpv:.claude/skills/anam-fpv/SKILL.md:20`), so a rerun of propose would drop the judgement, or the judgement would have to be typed into a generated file.
**Disposition.** Judgement is input data, like the pack order. The session file gains a section keyed by fact id (title, summary, outcome, note) that Claude or Matt write and the workbench only reads. Propose output is measured fields plus that section, never edited by hand. Default titles come from the kind mapping (H3), as `build_facts.py:80-91` already does. Applied to ARCHITECTURE (the seam), cards 2.1 and 4.2.

### H2. Event ids change when the evidence behind them improves

**Claim.** Ids are `event:<date>-pack-<n>-<slug>-<hhmmss>` (`build_facts.py:63,95`), with `hhmmss` from the radio-clock time and `n` from the hand-typed pack map (`:11-12`). ARCHITECTURE:45 says an improved aligner is rerun and resent; a shift of 10 ms that crosses a second boundary makes a new id, a duplicate event, and a retraction. `LEGACY` (`:72`) is the scar from the same problem with the class. Card 4.2:13 says "ids from log and time only", which is still the radio clock.
**Disposition.** Existing events on Anam are matched first (same log, within a tolerance) and keep their ids, as Matt asked ("use the events we have in anam"). A new event's id is built from what does not move, the log's id and the offset in the log's own clock in milliseconds. Because matching needs Anam, propose refuses to mint event ids while Anam is down. The Anam id pattern carries the pack number, which is judgement, so whether new ids may drop it is Q3. Applied to card 4.2 and ARCHITECTURE.

### H3. Event classes are not Anam's kinds

**Claim.** `flight_events.py:111-117` emits `knock`, `takeoff`, `pull`, `turtle-flip`, `blocked`. On Anam those became kind `crash` with severity `minor` (`build_facts.py:88-91`), `manoeuvre` (`:110`) and `rearm-attempt` (`:116`). Card 4.1:15 speaks the script's words. The thresholds (4 g, 2 s, 150 ms, 4 s) are policy inside code (`flight_events.py:10-15`).
**Disposition.** Card 4.1 states the mapping as a table in code, checks kinds against the Anam definition, records method and thresholds in each event, and treats a new kind as a written suggestion to Matt, never a facts line (a type change needs his say, `SKILL.md:145`). Applied.

### H4. Two producers of the same measured facts

**Claim.** Card 3.3:13 has propose write blackbox, radio and clip facts into `anam/out/<date>/`. `fpv:scripts/anam_measure.py:1-15` writes the same types into the same directory from the placements file. The handoff (line 25) keeps `anam_measure.py` in fpv; card 1.5:14 leaves it open. Same ids from two programs means each submission can supersede the other's.
**Disposition.** ARCHITECTURE now has the rule "one producer per fact type per session". Recommended producer is the workbench for the `fpv-analysis` types (it is measurement, the workbench's job per ARCHITECTURE:29), with `anam_measure.py` keeping weather and configs; Q2. Card 3.3 writes its own file names and never one `anam_measure.py` writes. Applied to ARCHITECTURE, cards 3.3 and 1.5.

### H5. Facts files are split by source

**Claim.** A facet's source is part of its identity (`SKILL.md:22`), and each source token may write only its own types (`SKILL.md:58-64`). `anam_measure.py:9-14` already writes one file per source. Events and flights are `fpv-records`; logs and clips are `fpv-analysis`. A mixed file cannot be submitted with one `--source`.
**Disposition.** Contract in ARCHITECTURE, one proposal file per source, named for it, with a `//` header line naming source, workbench version and session. Applied to ARCHITECTURE, cards 3.3, 4.2.

### H6. Determinism is the idempotence

**Claim.** ARCHITECTURE:7 promises "deterministic, safe to rerun". `build_facts.py:14` shows the trap, a run time pinned by hand "so resends are no-ops". Go and Python also print floats differently (Python `5.0`, Go `5`), so card 3.3:15's comparison with `analysis.jsonl` will show differences that are not changes. Whether Anam's no-op test compares bytes or JSON values is unverified.
**Disposition.** The contract is that a proposal is a pure function of evidence, session file, workbench version and Anam ids. No run time, sorted lines, fixed rounding per field. Card 3.3 adds a rerun test (byte-identical output) and records how Anam compares payloads before declaring parity. Applied.

### H7. A value inside a process, edited in place

**Claim.** `server.py:33-47` and `:85-97`, described above.
**Disposition.** The Anam read is a snapshot value with its W. Bundles are new values. serve refreshes on a named policy and shows W and its age. Applied to ARCHITECTURE, cards 2.1 and 5.1.

### H8. The cache key and the firmware remap

**Claim.** ARCHITECTURE:38 keys derived files by source sha256 and job version. A new blackbox_decode or ffmpeg can change output with neither changing. The mode-flag fix is specific to Betaflight 2026.6 alpha (card 2.3:14) but is a global constant (`flight_events.py:52`); the firmware revision is already in each measured fact (`fpv:anam/out/2026-12-12/analysis.jsonl`, `firmware.version`).
**Disposition.** Key is source sha256, job version and external tool version. With content keys nothing is stale, only absent. The remap is a table keyed by firmware version, applied after decode, and an unknown firmware is reported, not guessed. Applied to ARCHITECTURE, cards 2.2 and 2.3.

### H9. Where state lives, once and complete

**Claim.** LADDER.md:9-18 and ARCHITECTURE:31-41 both carry the table and differ (LADDER has no row for the session file, facts files and placements). Missing from both are per-machine config (card 1.3), the token, failed-job results, temp files and the heavy-slot lock, the Anam snapshot in serve, links pasted into notes, the oracles, and the `csv` and `event` paths in `fpv:anam/placements-2026-12-12.json` that point into fpv's ignored `work/`.
**Disposition.** One table in ARCHITECTURE with those rows; LADDER points to it. Card 1.5 copies the oracles into the workbench's test data, pending Q1. Applied.

### A1. Two processes, two queues

**Claim.** ARCHITECTURE:52 says serve and the command line share "the same queue code"; card 2.2:15 says "one worker". An agent running `extract` while serve remuxes is two heavy jobs at once, the 12-12 failure the rule exists for (handoff:50). The Python remux writes a fixed temp name (`server.py:219`), so two writers would corrupt each other's file.
**Disposition.** One heavy slot per machine, an exclusive lock file in the cache directory taken by whichever process runs a heavy job. Temp names unique per process. The cache lives on local disk, never the NAS (locks over the share are unreliable, the same reason the ledger is local, `SKILL.md:108`). Applied to ARCHITECTURE and card 2.2.

### A2. Poison inputs

**Claim.** "A supervisor reruns what is missing or stale" (ARCHITECTURE:52). A .bbl that will not decode fails the same way every run; restarting is the right answer to a transient fault and the wrong one to a deterministic one.
**Disposition.** A failed result is cached under the same key as a success, with its reason, and is not retried until the key changes or the caller asks. serve's supervisor has a restart limit (a count in a window), then reports the worker down. Applied to card 2.2.

### A3. A hung mount

**Claim.** The data root is a NAS share (handoff:38). A `stat` on a dead mount blocks the calling goroutine and no context reaches it. Card 1.3's startup check and rung 2.4's doctor would hang, not report.
**Disposition.** Probes run in a goroutine that is abandoned after a timeout. Tools run in their own process group and are killed as a group. A job whose kill does not return marks the slot wedged, and doctor says so. Applied to ARCHITECTURE, cards 2.2 and 2.4.

### A4. Failures the list missed

**Claim.** No supervisor is named for serve itself, and the Anam daemon "does not survive a reboot" (`SKILL.md:39,48`), which is how it was down on 12-12. Also missing are a refused or expired token, a definition version change, a partial read, and an evidence file whose sha256 no longer matches SHA256SUMS.
**Disposition.** All in the failure table in ARCHITECTURE. On the ThinkPad the top of the tree is a systemd user unit for serve (card 5.1). The same for the Anam daemon is anam_fpv's business; it is noted, not changed here.

### A5. The caller is the supervisor

**Claim.** For one-shot commands there is no long-lived supervisor; Claude in fpv reads the result and decides. ARCHITECTURE:58 promises a "meaningful" exit code without saying what it means.
**Disposition.** Contract in ARCHITECTURE. Stdout is one JSON document with a `schema` field such as `workbench.extract/1`; each job result is `ok`, `failed` or `skipped` with a reason and whether a retry could help; logs go to stderr. Exit 0 all ok, 1 some jobs failed (the report is still valid), 2 usage or config, 3 a dependency not answering. Applied to cards 2.3 and 2.4.

### A6. Which commands need Anam

**Claim.** Anam was down on 12-12 (ARCHITECTURE:53). The Python explorer reads everything from it (`server.py:258-262`).
**Disposition.** `extract` and `align` read only the session folder and session file and run with Anam down. `status` and `serve` degrade and say so, with the last W. `propose` writes measured facts and diffs as "unknown", but refuses to mint event ids (H2). Applied to ARCHITECTURE.

### A7. The error kernel

**Claim.** The only write into fpv is propose's (ARCHITECTURE:25). fpv's own rules forbid editing another writer's file (`SKILL.md:107`), and a sync onto the NAS once lost a facts block (handoff:51).
**Disposition.** One writer component with an allow-list of output paths, temp file and rename in the target directory, never under `evidence/`. Everything else may crash. Applied to ARCHITECTURE and card 3.3.

### A8. Contracts without versions

**Claim.** Card 1.4:18 asks for the HTTP API and cache files as versioned contracts; only the API gets a version, at 5.1 (card 5.1:14). Links of the form `#s=...&t=...&to=...` are already pasted into notes (`fpv:explorer/README.md:11,17`).
**Disposition.** ARCHITECTURE lists each contract, its owner and its version field. Links are permanent. Applied.

### L1. Moving is not retiring

**Claim.** Card 1.5 moves the explorer and scripts and deletes them from fpv in one commit, while "the Python explorer keeps running from the workbench" (1.5:19-21). `server.py:23-25` puts its root, static files and cache relative to its own folder, so once moved it looks for flights and `work/` inside the workbench. The scripts are in daily use by Claude in fpv.
**Disposition.** Rung 1.5 copies the tools into `legacy/` with provenance, as reference for the ports, and deletes nothing in fpv. Each script retires from fpv at the rung whose Go port passes parity, `radio_bbl_match.py` at 3.1, `flight_events.py` at 4.1, the explorer at 5.2. Applied to cards 1.5, 3.1, 4.1, 5.2.

### L2. Test data and a public repository

**Claim.** Cards 2.1:15, 2.3:15, 3.1:18, 3.2:17 and 4.1:17 test against 12-12, 12-11 and 12-06. The repo is public (card 1.1:15), CI runs on GitHub and cannot reach the NAS, and photos carry GPS (`build_facts.py:26`).
**Disposition.** No raw evidence in git. Small derived oracles (expected placements, events and counts) in `testdata/` with provenance, if Matt agrees (Q1). Tests that need the data run when a reachable data root is named (config or environment) and skip otherwise; a rung that touches them closes only after they pass on a machine with the data. Applied to card 2.1 and the LADDER review rule.

### L3. Do not block 2.1 on the client

**Claim.** Card 2.1:14 needs the Anam client, which another agent is settling now.
**Disposition.** 2.1 defines the reader interface where it is used and tests against recorded /v1 responses. New rung 2.15 lands the live reader. 2.4 (status needs Anam) is blocked by 2.15. Applied.

### L4. Packs measured against packs stated

**Claim.** Card 3.1:16 derives packs from power-on times and names them from the session file. Today the pack map is typed by hand (`build_facts.py:11-12`). Nothing says what happens when the two disagree.
**Disposition.** Report the disagreement and do not propose packs for that session until the session file is fixed. Applied to card 3.1.

### L5. Rung 5.1 is several rungs

**Claim.** Card 5.1:13-15 ports the page, the API, telemetry from the new cache and remux, and proves parity.
**Disposition.** 5.1 embeds today's page unchanged and serves today's routes and shapes, documented as API version 1. Changes to the page or API come after parity, in their own rungs. Applied to card 5.1.

### L6. Analysis waiting on the UI

**Claim.** Cards 6 and 7 are blocked by 5.1, though computing indices or aligning audio needs only the job queue.
**Disposition.** Recorded no. LADDER:47 already splits these when reached; the computing half can then be blocked by 2.2 alone. Changing it now buys nothing.

## Where the two lenses meet and pull apart

**Converge.** Determinism (H6), content keys (H8) and atomic writes (A7) are one idea seen twice. Values that never change make a rerun safe, and a rerun that is safe makes a crash cheap. The judgement split (H1) and id stability (H2) both exist so that supersession is the only way the record changes.

**Pull apart.** Armstrong wants Anam read freely and failures restarted. Hickey wants event identity settled against what Anam already holds, which makes Anam a hard dependency of `propose` for events (A6, H2). The design keeps both by limiting the dependency to that one act. The second tension is the single heavy slot (A1) against serve's responsiveness. Only cache misses take the slot; cached reads and byte ranges never do.

## Unverified

- Whether Anam's `/v1/timeline` pages its answers. The Python reader reads one page (`server.py:42-45`). Checked by rung 2.15.
- Whether Anam decides a no-op by bytes or by JSON value. Checked by rung 3.3.
- Whether the activity.flight-event definition enforces an id pattern that would refuse a new id form (Q3).

## Open questions for Matt

1. **Test data in a public repo.** May small derived oracles from 12-12, 12-11 and 12-06 (placements, events, counts, a few trimmed CSV rows, no photos, no GPS) live in the public repo's `testdata/`? Recommended yes for those, raw evidence never, tests that need the full data skip without the data root. Needed before 2.1 starts.
2. **Who produces the measured facts.** Recommended that `workbench propose` takes over the `fpv-analysis` types from `anam_measure.py` at rung 3.3 (blackbox, radio logs, recordings), `anam_measure.py` keeps weather and configs, and `anam_submit.py` stays the only writer to Anam. Needed before 3.3.
3. **Event id form.** Recommended that existing ids stay; new events get `event:<date>-pack-<n>-<log 12 hex>-<offset ms>` only if the pack number is settled at proposal time, or `event:<date>-<log 12 hex>-<offset ms>` if the definition allows it. The pack is judgement and can be corrected; a corrected pack in an id makes a new fact. Needed before 4.2.
4. **Review gate** (ARCHITECTURE, Open). Recommended that measured facts and events marked `inferred: true` go to Anam as they surface (the handoff's rule, "updated as facts surface, not batched"), and Matt corrects by supersession. Wait for his OK only for a new event kind, a retraction, or a judged title or summary in his name.
5. **Mentoring luminaries** (card 1.4 names "question 2", which no longer exists). Recommended is Brooker x Helland as the Before pass at rung 3.3, since that seam is messages between systems with ids and idempotence.
