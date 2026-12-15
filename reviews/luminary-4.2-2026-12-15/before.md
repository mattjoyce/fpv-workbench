# Hickey x Armstrong and Helland x Kleppmann, Before pass on rung 4.2

Rung 4.2, `workbench propose` for events and flights, and `workbench explain`. Written 2026-12-15 by sonnet, before any code. The lenses are `pairs/hickey-armstrong.md` (the standing pair) and Helland x Kleppmann for the seam of this rung: identity, supersession and immutable facts, since 4.2 is the first rung that sends facts about things that already exist on Anam in a form somebody edited by hand.

**Read.** `CLAUDE.md`, `docs/LADDER.md`, `docs/ARCHITECTURE.md` (the seam, A6, "Decided on rung 3.3" and "Decided since", review Q3 and Q4), card 4.2, the narratives of cards 3.3 and 4.1, `internal/events`, `internal/propose`, `internal/wire`, `internal/writer`, `internal/session`.

**Read live, no writes.** The definitions of `activity.flight-event` and `activity.flight` (both version 1, strict) and the live facts of 2026-12-12 at W 498: 5 flights and 39 events, every one of source `fpv-records`. Findings that shape the design:

- An event requires `flight_id`. So events cannot be proposed without flights to name: a new session has none on Anam, and an old one has them under ids `flight:<date>-pack-<n>` with an `arms` list of log ids.
- Both types are `fpv-records`, not `fpv-analysis`, which is why review H5 asks for a second file.
- Every 12-12 event carries fields a person wrote or confirmed: the detector's knocks, takeoff bump, pull and landings are `inferred: true` with the note "Classed from the accelerometer ... not yet checked on video"; the 8 crashes are not inferred and have `video` among their evidence; some `detail` strings say what Matt saw ("Seen on video: the craft down afterwards", "Candidate for one of the journal's Split-S catches"). Flights carry a hand-written `summary`, `outcome`, `craft`, `note`.
- The hand-edited event, `event:2026-12-12-pack-2-crash-054651`, holds kind `crash`, severity `minor`, title "knock, flew on", `inferred: true` and a note that says it was published as a crash and reclassed as a knock, "the id keeps its first name". The detector calls the same jolt a knock, so its kind, severity and title already agree. What it must not do is mint `event:2026-12-12-<log>-33500`, a second fact for one jolt, or overwrite the note that is the only record of the reclassing.
- The live numbers are spelled as Python spells them with one decimal for offsets and clip times (`33.5`, `278.4`, `0.0`), integers for `jolts` and `width_ms`, and the pull's value is `g` where the others have `peak_g`.

## Hickey: data, process, state, complecting

**Data.** A proposal for the `fpv-records` file is a pure function of: the align report and the cache (the arms, the placements, the clips), the detector's thresholds and the class table, the session file's judgement, and the facts Anam holds at one W. Nothing else. No time, no host.

**What is complected today, and how it is split.**
- *Identity and meaning.* The 12-12 ids put a class in the name (`-crash-`, `-knock-`) and the clock in it (`054651`). A class changes when the detector improves, and the time moves when alignment improves (review H2). The 12-12 case shows both failures at once. Split: an id is only a name. A new event is named from its log's id and its offset in the log's own clock, which neither a better aligner nor a better classifier can change (Matt, Q3). An event that is already on Anam keeps whatever id it has, found by position and not by name.
- *Measurement and judgement in one payload.* A fact on Anam is one JSON object, but its fields have two authors. Split by field, in one table in code per type: the **measured** fields (time, log, offset, recording, video time, values, flight, arms, armed seconds, pack) come from the evidence every run; the **judged** fields (kind, severity, title, detail, note, evidence, inferred for an event; craft, battery, purpose, outcome, manoeuvres, summary, note, sync, flight modes for a flight) are whatever the fact on Anam already says, or, for a fact that is not on Anam, the detector's default, and in either case the session file's judgement section wins when it names the id. This is how the hand-edited event is kept (below).
- *Matching and diffing.* Finding "the same event" is its own pure step (position, tolerance, one to one), run before any payload is built, and its result is data in the report (which live id each detected event took, and how far apart they were), so a reader can see why an id was kept and `explain` can show it.
- *The class table and the kind.* Unchanged from 4.1: the one table maps a class to a kind. 4.2 adds no kind. `mode-change` and `turtle-flip` stay suggestions in the report.

**State.** The workbench holds none. The id of a new event is derived, so it is the same on any machine and on any run; an id minted today is found tomorrow by the same position match, and that is what makes a rerun a no-op. The file is generated, never edited (H1): a correction is a line in the session file's judgement section, and `propose` runs again.

**Simple or only easy.** The easy design is to mint every event id fresh and let Anam keep both, or to treat the detector as the authority and overwrite what a person changed. Both are easy. Simple is one rule: *the fact on Anam keeps its id and its judged fields; the evidence supplies the measured ones*.

## Helland x Kleppmann: identity, supersession, immutable facts

**Identity is the only thing a fact cannot change.** Facts are immutable and a correction supersedes by id, so an id that moves is a retraction plus an assertion, and a retraction is one of the three things Matt keeps for himself. Therefore the match rule is a decision about identity, and it is conservative in two directions: a detected event takes a live id only when it is the same log and within a tolerance (0.5 s, a parameter that the report names), and one live fact is taken by at most one detected event. Two detected events cannot both claim `...-crash-054651`. A live event that nothing matches is *not* retracted: it is listed as "on Anam, not found by the detector now" and left alone.
- Events with no log id (the blocked-arm events of 12-12 name only a flight and a recording) are matched by instant and kind, within the same tolerance.
- A matched pair may disagree on class (a knock that is now a crash because the arm's end moved). The id stays, the judged `kind` and `severity` stay (somebody may have edited them), and the disagreement is a line in the report. A change to the kind of an event in Matt's name is his to make: he writes it in the session file or supersedes it on Anam, and `propose` keeps it.
- Flights are matched the same way with the evidence they have: the arms of a measured pack against the `arms` of a flight on Anam, the largest overlap, one to one. A flight keeps its id, `flight:2026-12-12-pack-2`. A new pack is named `flight:<date>-pack-<n>`, the existing convention, because the pilot counts packs and nothing in the evidence is a better name. If that name is taken on Anam by a flight whose arms do not overlap, the pack is held, not overwritten.

**Supersession is the only correction and it is honest.** A matched event whose measured fields moved (the radio-clock time moves by milliseconds when alignment improves) is a supersession, and the report lists each field that changed and by how much, as for placements. It is not hidden by a tolerance: the 3.3 `kept` rule for recordings needs a stated window to compare with, and an event on Anam has none.

**What goes to Anam without asking.** Per review Q4: measured facts and events marked `inferred: true` go as they surface, so every new event the detector finds carries `inferred: true`, `evidence` that names only what was measured (`blackbox`, or `radio-log`), and the note that it was classed by the workbench and not yet checked on video. A judged title or summary in Matt's name is Matt's word and comes only from the session file. A new kind, or a retraction, is never a line in the file.

**Immutability and the ledger.** The old version of a superseded event stays in the ledger, so the hand-edited event's history (published as a crash, reclassed) is not lost; the only thing lost on a careless overwrite would be the current note. The carry rule keeps it in the live fact.

## Armstrong: what crashes, who supervises, the contract

- **Anam down.** `propose` already stops before it writes anything, with exit 3. Events and flights need the live definitions (to check kinds and payloads) and the live facts (to match ids), so they share that stop. There is no second mode.
- **Both files or neither.** The analysis file and the records file are two outputs of one command; each is written whole or not at all by the one writer. When the records proposal cannot be made (a table that does not match the definition, a payload that fails its definition), the command exits with that error and writes neither file: the second is derived from the first's facts, and a half-landed pair would leave an event naming a recording that is not on Anam yet.
- **A log that is not placed.** Its events have no instant and `at` is required, so they are held with the reason, as a held placement is. A log the analysis holds (first-row, low confidence, below a bar) holds its events too, by the same judgement, so an event never rests on a time that the blackbox fact beside it does not claim.
- **A pack with no flight.** An event needs `flight_id`. A pack that the session file disagrees with (align's `disagree`) is not proposed, so its events are held. An event whose log is in no pack is held.
- **Failure is isolated per event.** One event that cannot be built is held with its reason and the rest are proposed; the report says so and the exit is the contract's (a held event is not an error).
- **Collisions.** Two new events cannot share an id (the same log and the same millisecond): the second is held and reported. A new event whose minted id is already on Anam but did not match by position cannot occur (same log and offset means distance zero), so it is an error if it does.
- **Multi-log files.** A log in a combined file shares its 12 hex digits with the others in it. The id is `event:<date>-<12 hex>-<offset ms>` for log 1, as Matt picked, and `event:<date>-<12 hex>-<n>-<offset ms>` for log n above one, so two turtles at offset 0 of one file are two facts. This is the only departure from the form, and the report to the DA names it.
- **explain.** Read-only and pure: it runs the same proposal and prints the reasoning for one id. It needs Anam (to say what is held and how a legacy id was matched), so it exits 3 without it, as `propose` does. It writes nothing.
- **Concurrent change.** Another agent is changing `internal/propose` for `analysis.placement` v2. The records code is new files in the package (it needs the package's unexported definition checker, differ and judgement), and the existing files change by a few lines each: one field on `Report`, one on `Proposal`, one call in `proposeSession`.

## What I will build, and what I weighed and left

Built: the detector's report assembled from an align report that is already in hand (`events.Assemble`); the records proposal (`internal/propose/records*.go`) with the matcher, the measured/judged split, flights, events, the second file and its report section; `workbench explain`; a copy of the live definitions of the two types in testdata; tests; the docs.

Weighed and left.
- A new package for the records. Needs three of propose's unexported helpers; exporting them would touch four files the other agent is changing. Not done.
- Matching by the old id's text (`...-pack-2-crash-054651` to a time). Rejected: the id names a class and a clock, which is the lesson.
- Keeping Anam's time when the new one is within the placement's uncertainty, as for recordings. Rejected for events: no stated window on the held fact to compare with, and it would hide a real change.
- Putting `kind` and `severity` in the session file's judgement section. Needs a schema change to the session file, which Matt owns. Left: a correction to a kind is a supersession on Anam, which `propose` then keeps.
- Writing `outcome` for a flight from the last arm's attitude. Left: the flight type has no `inferred` flag, so a guess would read as a fact. Outcome comes from the session file or from what Anam holds.
- Proposing `mode-change` and `turtle-flip`. Not done: no kind (Matt, 2026-12-12 and today's instruction).
