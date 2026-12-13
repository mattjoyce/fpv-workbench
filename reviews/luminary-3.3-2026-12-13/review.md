# Hickey x Armstrong and Brooker x Helland, Before pass on rung 3.3

Rung 3.3, `workbench propose <session>`. Written 2026-12-13 by opus, before any code for the rung. The lenses are `pairs/hickey-armstrong.md` (the standing pair) and `pairs/brooker-helland.md` (the pair for this seam, review 1.4 Q5), Before pass, with the Brooker and Helland anchors from the Luminaries repo.

**Read.** `CLAUDE.md`, card 3.3, `docs/ARCHITECTURE.md` (Contracts, Decided, Open), `docs/research/placement-facet.md`, `docs/research/anam-client-2026-12-12.md` (section 2), `definitions/analysis.placement.json`, the review of rung 1.4, `internal/align` on `main` (`workbench.placement/2`) and on `origin/rung-3.2` (PR #6, `workbench.placement/3`, clip placements), `internal/anam`, `internal/session`. In fpv, read only: `scripts/anam_submit.py`, `scripts/anam_measure.py`, `anam/out/2026-12-12/analysis.jsonl`, `.claude/skills/anam-fpv/SKILL.md`. Not read: `.env`, any token, any other fpv file.

**Run, read only.** `go test -run TestLiveAnam -v ./internal/anam` against the live daemon (v0.840-1cfaf62, W 453). A throwaway test in `internal/anam`, deleted after the run and never committed, that read the live definition list, the manifests of the four types 3.3 writes, and every live `activity.flight.betaflight`, `activity.flight.edgetx`, `media.recording`, `media.video-quality` and `analysis.placement` facet from 2026-12-11 12:00 to 2026-12-13 00:00 UTC. `workbench align 2026-12-12-peace-park` from `main` (580fb81) and from a `git archive` of `origin/rung-3.2` (6023899), built into `/tmp`, reading the shared cache; align takes no slot and writes nothing.

`fpv:` means the fpv data folder. Line numbers are as of 580fb81 here and as read today in fpv.

## The card's questions, answered

### 1. Identity and idempotence

**What makes a re-run a no-op in Anam.** Anam hashes the payload's canonical form (keys sorted, no whitespace, strings re-encoded, each number kept as the lexeme it was written in) and compares with the stored hash; equal is a no-op, different is a supersession (research 2.15, section 2). Checked live today: each entry's `content_hash` is `sha256:` and the hex SHA-256 of the payload bytes the timeline serves, and those bytes are the canonical form (keys arrive sorted). So the workbench can predict no-op or supersede exactly, with no Anam code: canonicalise its own line and compare hashes.

**The trap is between the file and Anam.** `fpv:scripts/anam_submit.py:74` parses each line with `json.loads` and `:49` sends it again with `json.dumps`. Every number therefore reaches Anam in Python's spelling, whatever the file said: `0.950` arrives as `0.95`, `1.50` as `1.5`, `5.0` stays `5.0`, `5` stays `5` (checked with Python 3.15 today). Every one of the 47 live 12-12 facts holds an integral float spelled `N.0` (`"mah_fc":325.0`, `"fps":60.0`, `"rssi_1_min_dbm":-87.0`), which Go's encoder writes as `325`, `60`, `-87`. A straightforward Go port would supersede all 47 on equal values. The placement note's rule, "render each optional decimal with its fixed scale" (`placement-facet.md`, "Identity and updates"), cannot survive today's submitter at all. See H1 and B1.

**Rounding once, at the boundary.** One package owns the wire form. Payload structs hold no `float64`; a number field is either an integer or a value-with-scale type whose only constructor rounds, and whose marshaller spells it as Python's `repr` of the rounded float. Align keeps full precision (it already does). See H1.

**arm64 and amd64.** Rounding through `strconv.FormatFloat(x, 'f', n, 64)` is integer arithmetic and the same everywhere, and it matches Python's `round` where `math.Round(x*10^n)/10^n` does not (checked: 2.675 to 2 places, 4.35 to 1, 0.125 to 2 differ). The inputs to rounding must also be bit-identical: no fused multiply-add, Python's exactly rounded sum for means, no transcendental functions. See B1.

**Ids.** Placement ids follow the definition's identity template. Evidence ids already come from file hashes; the blackbox log index must be the real one (P2). Event ids were settled in review 1.4 Q3. Flight ids keep a pack number that a later-found log can shift; that is rung 4.2's, noted in P2.

### 2. Supersede, new, or unplaced

The identity template includes `method`, so a different method is a new facet that lives beside the old. That is right only if a method names a technique whose results should coexist, and wrong if it names the branch of a fallback chain. In 3.1 the per-log method is a branch: a log is `pack-power-on` because its throttle did not move. A better aligner that fits that log's throttle would leave the `pack-power-on` facet live beside the new `throttle-fit` one, and the consumer rule ("lowest known uncertainty wins") could then pick the stale one. The rule this review recommends (H3, P3):

- Same technique, same quantity, better number: same method, supersede.
- A change that alters what `offset_ms` means (the picture's clock against the OSD's, a different clock-rate model): a new method, because the two are different quantities and must not be compared by uncertainty as if they were one.
- The producer owns every identity it has ever sent. On each run it sends each one either `placed` with today's value or `unplaced` with a reason code. Nothing is retracted (retraction needs Matt, review 1.4 Q4).
- `first-row` is an assumption, not a measurement, and is never sent (Q6 below).

3.2's change of anchor is the second case. Its offsets put each clip on the picture's clock, 128 to 273 ms earlier than the by-eye OSD reading, and at a clock rate of 1.001. No placement facet exists on Anam yet (0 live `analysis.placement` today), so there is nothing to supersede; the 3.2 values are the first. What does change is `media.recording.at` for all five clips (P3).

### 3. The writer as the error kernel, and a half-finished submission

`anam_submit.py` posts 49 envelopes per request (`:145`) and a refused request writes nothing, so a failure leaves a committed prefix of whole batches. Running the same file again makes that prefix no-ops and admits the rest. That is resumable and idempotent per line provided, and only provided, the bytes do not change between runs (B1). No resume state is needed in the workbench. Two small bugs in the submitter matter to the workbench's output: an empty file crashes after posting nothing, and a transport failure is an uncaught traceback (A2). The writer itself is in A1.

### 4. Cut-over from `anam_measure.py`

Matching Python's spelling cannot make the first run a no-op for every fact, because two of the three types change for real: every betaflight fact's `timing.note` names `scripts/radio_bbl_match.py`, six pack-power-on starts move by 2 to 11 ms, and every recording's `at` moves by 0.13 to 0.27 s. So do both: match Python's number spelling for good (cheap, and it makes the steady state a no-op), and accept one wave on 12-12 of 25 supersessions (20 betaflight, 5 recordings), saying so in the report. The 22 radio logs are the proof of the spelling rule: they should be 22 no-ops. Sequence in B4, guard against two producers in B3.

### 5. Live definitions, and the clip's clock rate

`analysis.placement` v1 is live and equals `definitions/analysis.placement.json` byte for byte in value. It has no rate. Every 12-12 clip is fitted at 1.001 (NTSC); a reader that takes `offset_ms` at rate 1 is 1 ms out per second of clip, which is 245 ms at the point where VID00003 meets btfl_011 (offset −245 097 ms) against a stated uncertainty of 49. Recommended: definition v2 adding an integer `rate_ppm`, with a must-understand rule, Matt's say (P1, open question 4). Also found: `internal/anam` reads every definition's version as 0 (A4).

### 6. Residual thresholds

| Method | 12-12 (from `workbench align` today) | Proposed rule for sending |
|---|---|---|
| `throttle-fit` | 14 logs, correlation 0.9949 to 0.9994, `residual_us` 15.7 to 41.7 | align's bars (0.95, margin 0.05) and `residual_us` at most 60 |
| `pack-power-on` | 6 logs, `uncertainty_ms` 15 to 28, sticks residual 5.2 to 35.3 us | uncertainty known and at most 50 ms; sticks residual at most 60 us |
| `sticks-fit` | none on 12-12 | align's bars (0.98, margin) and sticks residual at most 60 us; not tested on any session |
| `first-row` | none on 12-12 | never sent; reported only |
| `gyro-motion-fit` (3.2) | 13 placements, correlation 0.868 to 0.978, margin over runner-up 0.40 to 0.58, `residual_px` 0.093 to 0.276, chain uncertainty 28 to 59 ms | align's bars (0.85, margin 0.20, 20 s log, 80 per cent overlap), `residual_px` at most 0.4, chain uncertainty known and at most 100 ms |

Every ceiling is about 1.5 times the worst value of one session, so it is a guard against a fit that has gone wrong, not a proved bound. The ceilings sit in one table in code, the parity test reads them again on each run as 3.1 and 3.2 do with their bars, and `low` confidence is never sent. On 12-12 nothing would be held back. Open question 10.

### 7. The radio arm row and the FC arm (unverified 0.18 s)

The 0.18 s figure is in no card, doc, review or branch I could find (`git grep` over every remote branch). What can be checked says it does not touch what 3.3 sends. On 12-12 the blackbox's first frame lies −20 to +60 ms from the paired radio log's first row for all 20 logs, in the legacy placements (`analysis.jsonl`) and in `workbench align` alike. So the 0.18 s, if real, is not between the FC's first frame and the first row that every placement is referenced to. If it is the flight-mode telemetry column (FC to radio) turning to armed after the FC armed, nothing in 3.3 reads that column for time: pairing reads it only to say whether a log was armed. It matters at rung 4.1, for blocked-arm events timed from that column, and should be measured there. A related bias that is real but unmeasured: a stick fit compares the FC's `rcCommand` with the radio's own stick values, so a blackbox start on the radio clock includes the uplink's latency and any delay the FC adds before logging (a hypothesis, tens of ms at most given the −20 to +60 ms above). Like 3.2's camera delay, it belongs in the method's description, not in 3.3's numbers.

## Findings

Severity is **must-fix** (wrong before the rung's code), **should-fix** (will bite later), **consider**, **info**. Lens letters: H Hickey, A Armstrong, B Brooker, P Helland (Pat).

| Id | Lens | Finding | Severity | Disposition |
|---|---|---|---|---|
| H1 | Hickey | A number's spelling is part of the fact on Anam, and the submitter respells it | must-fix | Recommendation; rule is open question 1 |
| H2 | Hickey | `session_at` is taken from a fact that can be superseded, so the placement anchor can move | should-fix | Open question 5 |
| H3 | Hickey | The facet's `method` would name the aligner's fallback branch, so identity moves when the aligner improves | should-fix | Recommendation; open question 6 |
| H4 | Hickey | A log's time is stated twice, as the evidence fact's `at` and as the placement | should-fix | Recommendation; ARCHITECTURE Open item restated |
| H5 | Hickey | Several payload fields are not measured, and 12-12 has no session file to take them from | must-fix before parity | Open question 9 |
| H6 | Hickey | "packs" in Done when has no `fpv-analysis` type to travel as | should-fix | Open question 8 |
| H7 | Hickey | File names keyed by date collide for two sessions on one day | should-fix | Recommendation |
| A1 | Armstrong | The writer's rules, made concrete | should-fix | Recommendation |
| A2 | Armstrong | A half-sent file converges on rerun; the submitter crashes on an empty file | should-fix | Recommendation |
| A3 | Armstrong | Done when needs live definitions; ARCHITECTURE has propose write with Anam down | must-fix | Open question 7 |
| A4 | Armstrong | `internal/anam` reads every definition version as 0 | must-fix | Recommendation |
| A5 | Armstrong | Local validation is a preflight; Anam's gate is the authority | consider | Recommendation |
| B1 | Brooker | A retry is safe only if the bytes are the same on every machine | must-fix | Recommendation |
| B2 | Brooker | The idempotence invariant is argued, not shown | should-fix | Proposed Done-when items, open question 12 |
| B3 | Brooker | Two producers flip-flop, a stable bad state with no exit of its own | must-fix before submitting | Open question 2 |
| B4 | Brooker | The cut-over, step by step | should-fix | Open question 2 |
| P1 | Helland | The clip's clock rate stays inside; the outside placement then misleads | must-fix before clip placements are sent | Open question 4 |
| P2 | Helland | Ids from evidence: the template, the real log index, and what still moves | should-fix | Recommendation |
| P3 | Helland | 3.3's supersessions leave other producers' facts stale | should-fix | Recommendation; open question 11 |
| P4 | Helland | Provenance stops at the `//` header | consider | Recommendation |

### H1. A number's spelling is part of the fact

**Claim.** Anam's identity of a version is a hash over lexemes (question 1). The submitter re-spells every number into Python's `repr` (`fpv:scripts/anam_submit.py:49,74`). All 47 live 12-12 facts have an integral float spelled `N.0`; Go writes `N`. `anam_measure.py` rounds with Python's `round` (`:42-43`), which rounds the exact binary value half to even, and `round(x, 0)` gives a float, hence `"mah_fc":325.0` and `"gyro_max_dps":2678.0`.
**Recommendation.** Make the spelling a value, not an accident of an encoder. A rounded number is spelled as Python's `repr` of the float that `round(x, n)` gives: the shortest digits that read back to the same float, always with a decimal point, exponent form only below 1e-4 or from 1e16 (no 3.3 field reaches either). That spelling is a fixed point of `json.loads` then `json.dumps`, so the file's bytes are what Anam hashes, whatever the submitter does, and today's 47 facts stay no-ops where their values are equal. Fields that Python wrote as integers (counts, bytes, `cells`, `log_index`, `channels`, `width`, `height`, `offset_ms`, `uncertainty_ms`) stay integers. In Go: one package at the facet boundary, a `Fixed{v, scale}` type built only by rounding with `strconv.FormatFloat(x, 'f', scale, 64)` and spelled as above, and a per-type table of each field's class copied from `anam_measure.py`. A test reflects over the payload structs and fails on any `float32` or `float64` field. Negative zero is spelled `0.0` (Python would write `-0.0`; no 12-12 value hits it). Time strings get one rule too: RFC 3339 with exactly three fraction digits and the session's offset, which is what the radio logs already have (`"05:37:33.450+11:00"`); betaflight and recording times were hand-spelled (`.43`, `.9`) and supersede once (B4). The placement note's "fixed scale" sentence then reads "rounded to its scale and spelled as Python's repr", which is open question 1.

### H2. The placement anchor can move

**Claim.** `session_at` is "the session's stable fact time" (`placement-facet.md`, "Reading and selecting"). That is the `activity.session` fact's `at`, which fpv's own rules supersede when a better time is learned (`fpv:.claude/skills/anam-fpv/SKILL.md`, "Time, the hard part", rule 5). If it moves, every placement of the session supersedes with no change to any offset, and a reader that finds a session's placements by a fact-time window at the old anchor misses them. It also makes every placement depend on reading another source's fact.
**Recommendation.** Anchor on what cannot move: the date in the session's id. `session:2026-12-12-peace-park` gives local midnight of 2026-12-12 in Australia/Sydney, emitted in UTC as `2026-12-11T13:00:00Z`. The id never changes, so neither does the anchor, and the placements of a session are all the facets at one instant. This changes the merged note, so it is Matt's (open question 5).

### H3. The method names a branch, not a technique

**Claim.** The identity template ends in `{/method}`. 3.1's methods are chosen per log by a fallback (`throttle-fit`, then `pack-power-on`, then `sticks-fit`, then `first-row`; ARCHITECTURE, "Placements"). A better aligner moves a log from one branch to another and so mints a new identity while the old one stays live. With "lowest known uncertainty wins", a stale placement with a small claimed uncertainty beats a correct new one. This is review 1.4's H2 again: identity built from a thing a better aligner changes.
**Recommendation.** Keep 3.1's and 3.2's names; each is a distinct technique (throttle, other sticks, the pack's shared clock, camera against gyro), so a result of each can stand beside the others. Add one rule that makes a branch change safe: the producer is the only writer of its identities, and on every run it sends each identity Anam holds for this session's evidence, `placed` with today's value if the technique still places it, otherwise `unplaced` with a reason code (`method-not-applicable`, `below-threshold`, `no-partner`, `no-pack-connected`, ...). This is Helland's apology (P3) and it needs no retraction. It makes the output depend on Anam, which H6 of review 1.4 already allows ("the ids on Anam"), and it stays byte-identical across reruns, because the set of identities only grows. Never send `first-row`: it is the default when nothing fitted, its uncertainty is unknown, and sending it creates an identity that a later fit has to retire. Open question 6, since the note says `unplaced` is for a match that "becomes unusable".

### H4. One time, said twice

**Claim.** A log's start goes to Anam twice: as `activity.flight.betaflight.at`, which the timeline sorts by, and as an `analysis.placement` offset. A clip's likewise, as `media.recording.at` and as placements. A partly sent file (A2) can leave them disagreeing for a while. ARCHITECTURE's Open item says the recording and flight types have "no number field" for a residual, "only `timing.basis` and a free-text `timing.note`"; the live definitions also have `timing.earliest` and `timing.latest`, and `analysis.placement` now carries `correlation`, `residual_us` and `uncertainty_ms`.
**Recommendation.** Derive the evidence fact's `at`, `timing.earliest` and `timing.latest` from the same placement value in the same run (`at` plus and minus the chain uncertainty, when known), with `timing.basis` `synced` and a note that names the method and the placement id, never the program. Write each evidence line followed by its placements, so a batch boundary splits them at most once. Correlation and residual travel on `analysis.placement`. The Open item in ARCHITECTURE is restated to say so; what v1 cannot carry is open question 4.

### H5. Fields that are not measured

**Claim.** The 12-12 facts carry text and values the files cannot give: `note` on 5 recordings and 2 radio logs (`anam_measure.py:126,199,230`, from the hand placements file), the radio log's `context` (`"flight"` on all 22, `:185`), the recording's `device` (`item:cobra-x-v4`), `kind` and `session_id` (`:221`), and `decoder.version`, a label (`"blackbox-tools 49e18ca"`, `:124`) that is not the cache key's tool version (build time and binary digest, ARCHITECTURE "Tool versions"). Every `at` needs the session's UTC offset. 12-12 has no `session.yaml`; `workbench align` reports `"the session has no pack order"` and no `radio_utc_offset`. Without these, the first run drops 7 notes and cannot write a valid `at`.
**Recommendation.** Before the parity run, ingest writes `flights/2026-12-12-peace-park/session.yaml` with `radio_utc_offset: "+11:00"`, the pack order, and a `judgement` entry for each of the 7 notes, keyed by fact id (the v1 schema already accepts `rec:...` and `txlog:...` keys). `note` comes from `judgement`, as H1 of review 1.4 set. `session_id` comes from the folder name. `decoder.version` is a label in the machine config, never the cache key. `device`, `kind` and `context` need a home: a small v2 of the session file (`devices.video: item:cobra-x-v4`), or a rule (`context` is `flight` when the radio log is armed). Open question 9. Propose refuses, exit 2, to write any fact whose `at` needs an offset the session file does not give.

### H6. "packs"

**Claim.** Done when has propose write "blackbox, radio, clips with placements, packs". No `fpv-analysis` type holds a pack. One pack is an `activity.flight` (`flight:<date>-pack-<n>`), an `fpv-records` type with judged fields (`outcome`, `summary`), and LADDER gives flights to rung 4.2.
**Recommendation.** Read "packs" in 3.3 as pack membership and power-on in propose's report, not on Anam, and leave flights to 4.2. Matt's call, since Done when is his (open question 8).

### H7. File names

**Claim.** Done when puts the files in `anam/out/<date>/` under names of the workbench's own. Two sessions on one day share the folder.
**Recommendation.** `anam/out/<date>/workbench-<session>-<source>.jsonl`, for example `workbench-2026-12-12-peace-park-fpv-analysis.jsonl`. No file for a source with no lines (A2).

### A1. The writer

**Claim.** The rule exists (ARCHITECTURE "The error kernel", review 1.4 A7) but not its parts.
**Recommendation.** One function, the only one that writes into fpv. The path is computed from the data root, the session and the source, never taken from a flag; the allow-list is that one pattern plus its temp names. It refuses a target under `evidence/`, a symlink anywhere below the data root on the way, and a directory it did not expect. It validates every line first, and a source's file is written whole or not at all. It writes `.workbench-<session>-<source>.jsonl.tmp-<pid>-<random>` in the target directory, syncs it, renames it, and syncs the directory (a sync over SMB may promise less than on local disk; the rename is what keeps a reader from seeing half a file). If the existing file has the same bytes it writes nothing and says `unchanged`, so a rerun does not touch the NAS. It removes its own stale temp files, and only those. Everything before it, measuring, reading Anam and diffing, may crash; the writer never runs on a partial result.

### A2. A half-sent file, and the submitter's edges

**Claim.** Batches of 49, each atomic (`anam_submit.py:145-157`, and its docstring, "A refused batch writes nothing"). A refusal or a lost connection leaves a prefix. `urlopen` raises `URLError` for a refused or timed-out connection and nothing catches it (`:56`), so the run ends in a traceback. A file with no envelope posts nothing, then reads `w`, which was never set (`:157-158`), and raises `NameError`.
**Recommendation.** Accept the prefix. A rerun converges, and between the two the record holds valid facts, some a version behind; the report and `status` show which (B2). The workbench never writes an empty file, which steers round the `NameError`. A friendlier error for `URLError` is a one-line fpv change, not needed by 3.3. Nothing in the workbench records what was sent: Anam's hashes are the memory.

### A3. Anam down

**Claim.** Done when: "Each payload is validated against the live Anam definition of its type; a mismatch stops the proposal." ARCHITECTURE "Which commands need Anam" (review 1.4 A6): "`propose` writes measured facts and marks its diff against Anam unknown". With Anam down there is no live definition, no diff, and no way to know which identities to retire (H3). A file written then cannot be submitted until Anam is back, and at that point propose can simply run.
**Recommendation.** `propose` needs Anam. It reads the definitions, the diff and the identities first, and if Anam does not answer it writes nothing and exits 3, like any dependency. Brooker's rule: do not build a degraded mode no one can use. This changes an ARCHITECTURE line that review 1.4 wrote, so it is open question 7.

### A4. Definition versions read as 0

**Claim.** `Definition` decodes `definition_version` from the top of the manifest (`internal/anam/definitions.go:62-64`). The live manifests hold it in `meta` (top-level keys `meta`, `handling`, `schema`; `meta.definition_version` is 1 for all four types 3.3 writes). The live test logs `activity.flight-event v0`. `Definitions()` (the list) has the right `current`.
**Recommendation.** Read `meta.definition_version`, and fail on a manifest without it, in the 3.3 branch, with a test cut from a real manifest. Propose records each type's version in the `//` header and in its report, so a definition that changes between propose and submit is visible.

### A5. Two validators

**Claim.** The workbench would validate with `santhosh-tekuri/jsonschema/v6` (already in `go.sum` through ashlar); Anam's gate is another implementation. They can differ, `format: date-time` being the usual case.
**Recommendation.** Treat the local check as a preflight that stops obvious mistakes. The authority is the gate, and the proof is the replay on the scratch record (B2).

### B1. A retry is safe only if the bytes repeat

**Claim.** `anam_submit.py` waits 60 s for a batch (`:56`). A timeout leaves the outcome unknown: the batch may have been committed. Rerunning is safe only because a resend with the same bytes is a no-op. If a rerun spelled one number differently, the retry would become a supersession, so determinism is what makes a retry correct. Production runs on the ThinkPad (amd64), development on the M1 (arm64), CI on GitHub (amd64). Go may fuse `a*b + c` on arm64 unless a product is converted explicitly (Go spec, "Floating-point operators"). `anam_measure.py` sums products for `mah_integrated` (`sum(c*d)`) and for the accelerometer's magnitude (`x²+y²+z²`), and means use `statistics.fmean`, which is `math.fsum` divided by n (checked in Python 3.15's source), an exactly rounded sum, not a running one.
**Recommendation.** Every product that is summed is wrapped in `float64(...)`, as 3.1 did for align (card 3.1, review S3). Means use an exactly rounded sum (Shewchuk's partials, as `fsum` does), in input order. No `math.Exp`, `Log` or `Pow` in a payload value; `Sqrt` is exact. Round once, at the boundary (H1). A golden test with the 12-12 proposal's expected bytes (a derived oracle, no coordinates, allowed by Q1) runs natively on the M1, with `GOARCH=amd64` under Rosetta on the M1, and in CI.

### B2. Show the invariant, do not argue it

**Claim.** The invariant is: after a full submission of a file, for every line, Anam's live hash for that source and id equals the SHA-256 of the line's canonical payload, and a second submission admits and supersedes nothing. Nothing checks it today. The placement note's rollout asks for a replay test through `anam_submit.py` but no card holds it.
**Recommendation.** Propose writes each payload in canonical form (keys sorted, compact, no HTML escaping), so a line's SHA-256 is its predicted hash, and its report gives counts per source and type: new, supersede, unchanged, with the changed fields named for each supersession and each marked as a value, a text or a spelling change. The anam-fpv skill then compares those counts with `anam_submit.py`'s own totals; a difference means another writer or a spelling bug. Before the first real submission, the file goes twice through the scratch record on the ThinkPad (port 8808): the second pass must be all no-op. `status`'s `proposed` column becomes `yes` when the file holds the fact and Anam's live hash equals it, and `pending` when the file holds it and Anam does not. These are proposed Done-when items (open question 12).

### B3. Two producers keep each other busy

**Claim.** With `anam_measure.py` and `propose` both writing the three types, each submission supersedes the other's facts, and it goes on for as long as both are run. The same happens between two workbench builds (a dev build on the M1 and a release on the ThinkPad) that spell or measure one field differently. Nothing in the system leaves that state by itself; the one-producer rule is a convention of the sender.
**Recommendation.** Put the exit at the receiver, which already decides what a file may contain: `anam_submit.py` refuses `activity.flight.betaflight`, `activity.flight.edgetx`, `media.recording` and `analysis.placement` from a file whose first line is not the workbench's `//` header. That makes the old `analysis.jsonl` files history that cannot be sent again by mistake. Submit only files from a tagged workbench build, whose version the header names. This is an fpv change (open question 2).

### B4. The cut-over

**Recommendation.** In order:
1. fpv: `session.yaml` for 12-12 (H5).
2. Workbench: `propose` writes `workbench-2026-12-12-peace-park-fpv-analysis.jsonl` and predicts, at today's W: 22 radio logs unchanged, 20 betaflight superseding (each `timing.note`; `at` spelled with three digits; six pack-power-on starts 2 to 11 ms later; `timing.earliest` and `latest` new), 5 recordings superseding (`at` 128 to 273 ms earlier; `timing`), 20 blackbox placements new, and 13 clip placements new if v2 is in (P1). VID00001 has no earlier placement, so it is reported, not sent.
3. Parity with `analysis.jsonl`, compared in canonical form with numbers as values, every differing field listed and classed (Done when, item 7). Any spelling-only difference on a radio log fails the test.
4. fpv, one commit: `anam_measure.py` stops writing the three types and keeps weather, configs and, until rung 6, video quality (open question 3); `anam_submit.py` gets the B3 guard.
5. Scratch record, twice (B2). Then the real record; compare counts.
6. Older sessions keep their Python-made facts until someone runs `propose` on them. From step 4 on there is one producer for each type, whichever session.

### P1. The clock rate has to cross the boundary

**Claim.** Inside, a clip placement is `workbench.placement/3` with `clip_rate` 1.001001 and an offset "at the clip's start at that rate" (ARCHITECTURE on `rung-3.2`, "The clip's clock"). Outside, `analysis.placement` v1 has `offset_ms` and nothing else, so the rate stays inside and the outside fact is wrong for every moment but the clip's first frame. On 12-12 that is up to 245 ms where the log and the clip overlap (VID00003 on btfl_011), against an uncertainty of 49 ms. A side note: NTSC is 60000/1001 frames a second, so a recorder stamping 60 runs at 1001/1000 = 1.001 exactly; `RateNTSC = 1.001001` (`internal/align/clipfit.go:53` on `rung-3.2`) is 1/0.999, 1 ppm off. That is 0.3 ms over a 5 minute clip and does not matter, but it shows why a ratio should be exact.
**Recommendation.** Definition v2 of `analysis.placement` adds an optional integer `rate_ppm`: the reference clock's seconds per target second, less one, in parts per million, so NTSC is `1000` and a true clock leaves it out. An integer has one spelling (H1), absence means v1's meaning, and the same field can carry the FC clock's drift against the radio when card 3.3's proposed S4 item measures it. fpv's rules allow it: "A new version may add or loosen fields" (`SKILL.md`, "Changing a type"). The note adds a must-understand rule: a reader that does not know `rate_ppm` must not use a placement that has one. No reader exists yet, so the rule costs nothing now. The same v2 could add `residual_px` for clips and `sticks_residual_us` for the other fitted methods, so that `residual_us` stays the throttle's. Rejected options: encoding the rate in the method name (`gyro-motion-fit.ntsc`) hides a number in an identity; widening `uncertainty_ms` by the drift (up to 300 ms) is honest and useless; an anchor at the overlap's middle still drifts and needs a field to say where it is. Until Matt answers, clip placements are reported and not sent, and `media.recording.at` (a single instant, correct at any rate) can go. Open question 4.

### P2. Ids from evidence

**Claim.** The facet's id follows `identity_template` (`placement:{/target/source}|...|{/method}`); whether Anam checks the id against the template is unverified. `anam_measure.py` writes every blackbox id as `bblog:<12 hex>/1` and `log_index` 1 (`:113-115`), right for a file with one log and wrong for any log after the first in a file of several. Twelve hex digits are 48 bits, so two files that collide in a record of thousands are about one in ten billion.
**Recommendation.** Build each placement id from the template in one function and test it against the definition's string. Use align's real log index, and for a log that align calls a duplicate, the original's id (ARCHITECTURE, "A log in a file of its own is the original"). Try one deliberately wrong id on the scratch record to learn whether the gate checks it. For 4.2: an event's offset in its log's own clock is integer arithmetic on `time_us`, floored to the millisecond, never a float. A flight id's pack number counts packs in time order, so a log found later shifts every pack after it; 4.2 should keep the ids on Anam and match new packs to them by their logs, as review 1.4 H2 did for events.

### P3. Apologies across producers

**Claim.** Events and flights are `fpv-records` facts, written by `fpv:work/2026-12-12/build_facts.py`. Their times inherit from the logs' and clips' (`SKILL.md`, "Time", rule 4: "If the flight's time is corrected, resend its events too"). 3.3's wave moves six log starts by 2 to 11 ms and five clips by 128 to 273 ms, so an event on Anam timed from a clip is then off by up to a quarter of a second, and 3.3 does not write `fpv-records`. Which clock a clip should use, the picture's or the OSD's, is still open from 3.2 (ARCHITECTURE on `rung-3.2`, Open); deciding it after 3.3 sends would move the recordings twice.
**Recommendation.** Propose's report lists the facts of other sources that refer to a fact it supersedes (events by `log_id`, flights by `arms` and `recordings`), as "to resend", for rung 4.2 or Claude in fpv. Matt settles the clip clock before the first real submission (open question 11).

### P4. Provenance

**Claim.** The `//` header names the workbench version and the session, and `anam_submit.py` drops comment lines (`:71-72`), so nothing on Anam says which program or version made a fact. Putting the version in a payload would supersede everything at each release, which is worse.
**Recommendation.** Keep versions out of payloads. The timing note names the method and the placement, the header and the report name the version, and the lab note for a submission names the file and its W. Whether the envelope's `source_ref` (the timeline answer has the field) can carry the version outside the hash is unverified and worth one test on the scratch record.

## Where the lenses meet and pull apart

**Converge.** H1, B1 and B2 are one idea from three sides. A fact's bytes are its identity on Anam, so determinism is correctness, a retry is safe only because of it, and the way to know it holds is to replay. H2, H3 and P2 are review 1.4's H2 again: build identity from what a better measurement cannot change (a file's hash, a session's date, a technique), and let the values be what supersedes.

**Pull apart.** Hickey wants each fact said once (H4), and Anam's timeline wants `at` on the evidence fact, so the time is said twice and Armstrong has to tolerate a half-sent file in which the two disagree for a while (A2). Kept: derive both in one run, put them side by side, let a rerun converge. Helland wants the producer to apologise with `unplaced` for every identity it no longer places (H3), which makes propose depend on reading Anam; Armstrong would rather every command run alone. Kept by A3: propose is the one stage that talks to the record, so it is the one stage that needs it. Brooker's guard (B3) lives in fpv's submitter, which the workbench does not own; the alternative, trusting a convention, is the stable bad state itself.

## Unverified

- Whether Anam checks a placement's `id` against `identity_template` (P2).
- Whether an envelope's `source_ref` can carry the workbench version outside the content hash (P4).
- The 0.18 s claim, and the size of the link and FC delay in a stick fit (question 7).
- Whether a SMB directory sync makes a rename durable on the NAS (A1); the rename's atomicity in one directory is what the writer relies on.
- `content_hash` equal to the SHA-256 of the served payload was checked on one entry of each of three types, and value equality between Anam and `analysis.jsonl` on all 47.

## Open questions for Matt

1. **How numbers are spelled.** Recommended: a rounded number is spelled as Python's `repr` of `round(x, n)`, as the 47 facts on Anam already are, and the placement note's "render each optional decimal with its fixed scale" becomes "round to its scale and spell it as Python's repr". It survives `anam_submit.py`'s re-encoding, keeps unchanged facts as no-ops, and needs no change in fpv.
2. **The cut-over.** Recommended: accept one wave on 12-12 of 25 supersessions (20 blackbox logs, whose notes and six times change, and 5 recordings, whose times change), with the 22 radio logs as no-ops to prove the spelling; and in fpv, in one commit, stop `anam_measure.py` writing the three types and make `anam_submit.py` refuse those types (and `analysis.placement`) from any file without the workbench's header (B3, B4).
3. **`media.video-quality`.** Your Q2 answer did not name it, and it sits in `analysis.jsonl` with the three types. Recommended: it stays with `anam_measure.py` until rung 6 (quality indices) takes it.
4. **`analysis.placement` v2.** Recommended: add an optional integer `rate_ppm` (1000 for an NTSC recorder) with a must-understand rule, and with it `residual_px` and `sticks_residual_us`, so a clip's offset holds across the whole clip and no residual is read as the throttle's. Until then, clip placements are reported and not sent.
5. **The placement anchor.** Recommended: `session_at` is local midnight of the date in the session's id (`2026-12-11T13:00:00Z` for 12-12), not the session fact's `at`, which can be superseded.
6. **Retiring a placement.** Recommended: the workbench sends every placement identity it has sent before, `placed` or `unplaced` with a reason code, on every run, and never sends a `first-row` placement. `unplaced` then also covers "this technique no longer applies to this log", which widens the note's "becomes unusable".
7. **Propose with Anam down.** Done when asks for live validation; ARCHITECTURE has propose write anyway. Recommended: propose writes nothing and exits 3 when Anam does not answer, and the ARCHITECTURE line changes to match.
8. **"packs" in Done when.** Recommended: in 3.3, packs are pack membership and power-on in propose's report, not facts on Anam; flights (`activity.flight`, `fpv-records`) stay with rung 4.2.
9. **The session file.** Recommended: a `session.yaml` for 12-12 before the parity run, with `radio_utc_offset: "+11:00"`, the pack order and the 7 notes now on Anam under `judgement`; and a v2 of the file adding `devices` (the goggles' item for `media.recording.device`), with a radio log's `context` taken as `flight` when it is armed.
10. **Residual thresholds.** Recommended: the table in answer 6, ceilings at about 1.5 times the worst 12-12 value, provisional, read again by the parity test on every run, `low` confidence and `first-row` never sent.
11. **The clip's clock before the first submission.** Recommended: settle 3.2's open question (picture or OSD) before 3.3 first submits, so the five recordings move once. This review's lean is the picture's clock, which puts a crash on the frame that shows it.
12. **Done-when items, proposed and not added.** Recommended to add: "A second submission of the same file through the scratch record admits and supersedes nothing"; "The report's predicted counts per type are compared with `anam_submit.py`'s totals after each submission"; "The 12-12 golden proposal gives the same bytes on arm64, on amd64 under Rosetta, and in CI".
