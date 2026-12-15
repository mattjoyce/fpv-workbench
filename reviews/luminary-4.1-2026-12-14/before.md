# Hickey x Armstrong and Ousterhout x Liskov, Before pass on rung 4.1

Rung 4.1, `workbench events <session>`. Written 2026-12-14 by sonnet, before any code for the rung. The lenses are `pairs/hickey-armstrong.md` (the standing pair) and `pairs/ousterhout-liskov.md` (the module boundary, chosen for the class table, since the Luminaries repo has no Parnas pair and Ousterhout x Liskov is the nearest: a deep boundary and the promise it keeps).

**Read.** `CLAUDE.md`, card 4.1, `docs/ARCHITECTURE.md`, `legacy/scripts/flight_events.py`, the narratives of cards 3.1 to 3.3, `internal/traces`, `internal/align` (placements, clip placements), `internal/anam` (definitions), `internal/propose` (how a payload meets its definition).

**Read live, no writes.** The definition of `activity.flight-event` (version 1, strict) and every live `activity.flight-event` facet of 2026-12-11 to 2026-12-12 at W 453: 39 facets. By source id class they are 8 crash (kind `crash`, severity `major`), 18 knock and 1 takeoff bump (kind `crash`, severity `minor`), 2 landing (kind `landing`, `info`), 2 pull (kind `manoeuvre`, `info`), 6 turtle (kind `turtle`, `info`), 2 blocked (kind `rearm-attempt`, `info`). That is the oracle for the 12-12 counts: 8, 19 (18 and 1), 2, 6, 2. One of the 19 knocks has a `crash` in its id (the detector's class) and a title of "knock, flew on", so it was reclassed by hand after video, which the port cannot know.

## Hickey: data, process, state, complecting

**Data.** The detector is a function from a decoded log (a `traces.Log`) and a parameter value to a list of event values. It reads no file, holds nothing and calls nothing. The parameters (4 g, 1 s between peaks, 2 s grouping, 4 s to the end of the arm, 2 s takeoff window, 150 ms pull width, upright at 0.5 g) are one struct, and every event carries a copy of it with the method name, so a changed threshold is visible in the output and `explain` (rung 4.2) can show it. An event is a value with a class, a time in the log, an instant on the radio clock, its numbers (jolts, peak g, width) and the clip it falls in.

**What is complected in the Python script, and how it is split.**
- Detection and naming. `knock`, `takeoff`, `pull`, `blocked` are the detector's words. Anam's kinds are another vocabulary. The script wrote one word into the event's `kind`, and `build_facts.py` translated it later, by hand, in code nobody checked. Split: the detector's output has a `class`, and a separate table maps a class to a kind and severity (below). The event never holds a kind the table did not give.
- Detection, grouping and classing in one loop. Split into four small steps that are each a pure function: find peaks, group them into incidents, class an incident, measure its width. An incident is one event (Anam holds one event per incident, with `jolts` and `peak_g`), where the script wrote one per jolt.
- Where an event is, and which clip it is in. The script found the clip by comparing an instant with a clip's start and duration, after the instant had been derived through the log's placement. Split: an event has a place in its log (offset) and an instant on the radio clock. A separate step maps it to a clip, using the clip placement on the event's own log where there is one (the better evidence, no chain through the radio) and the clip's start on the radio clock where there is not (a log under 20 s is not fitted to any clip, and several of 12-12's crashes are in such logs).
- Reading the CSV and detecting. The script decoded its own CSV. The workbench has the decoded traces in the cache. Detection reads only cached traces and never starts a tool.

**State.** The workbench holds no state of its own. The inputs are the cached traces (rebuildable from the evidence), the align report (a function of the traces), the live Anam definition (read, not kept). The output is a report on stdout, which is derived. Nothing is written into the data root. The card says "in the cache", but the cache's job queue exists for heavy work that needs the one slot and a supervised process, and events are a pure function of cached values that runs in seconds, as `align` is, so it is not cached; the choice is listed in the report to the DA. The report is the one derived output, and a redirect keeps it.

**Simple or only easy.** Easy would be a `switch` that returns an Anam kind from the detector. Simple is one table whose rows are `class, kind, severity, why`, with kind empty for a class Anam cannot hold.

## Armstrong: what crashes, who supervises, what is the contract

- **Anam not answering.** The kinds are checked against the live definition. A run that cannot read the definition cannot say its kinds are valid, so it stops with exit 3 and prints a report that says why, as `propose` does. Detection does not need Anam, but the report would claim a kind it has not checked, so it does not run without it. There is no mode that skips the check. One mode is enough, and a second would be a second contract.
- **A table that has drifted from the definition.** The check reads `schema.properties.kind.enum` and `severity.enum` from the live definition and fails the run (exit 1, data) if a kind or severity in the table is not in it, naming the class. A unit test runs the same check against a copy of the definition in `testdata`, so CI catches a table edit that Anam would refuse, and a live test (skipped without Anam) says the copy is still the live definition.
- **A class with no kind.** `turtle-flip` (the jolt of the flip back over in a turtle arm) and `mode-change` (from the radio FM) have no kind. They are in the output as `proposable: false`, and in the report's `suggestions` with the reason and what a new kind might be called. They never reach a facts line, because the facts line is rung 4.2's and it reads only events whose kind is set. The table check fails the run if a class has a kind and no severity or the reverse.
- **A missing input.** A log that is not extracted is exit 2 ("run extract"), as in align. A data root that does not answer is exit 3. A log that failed to decode is reported as a skipped arm, with its reason, and the rest are still read. A log with no acceleration columns, or a clock that does not advance, is skipped with its reason and not guessed at.
- **A log with no placement.** Its events have no radio-clock instant and so no clip. They are still reported, with the log offset, and the report says the arm was not placed. This is better than dropping them: the offset in the log is still what the explorer can use.
- **Failure is isolated per arm.** One arm that cannot be classed does not stop the rest.
- **Cancellation.** The context is checked between arms and between files.

## Ousterhout x Liskov: the class table as a module boundary

**Surface.** The `events` package exports little: `Run` (the command), `Detect` (a pure function), `Params`, `Event`, `Report`, and the table's three functions, `Lookup(class)`, `Classes()` and `Check(definition)`. Nothing outside can write a kind into an event, so the one place that decides a kind is the table.

**Depth.** The table hides three things: the detector's vocabulary, Anam's vocabulary and the reason for each pairing, so that a reader of the table sees why a knock is `crash` and `minor` (12-12 precedent, `build_facts.py` lines 85 to 116, which this repo cannot read) and what a better pairing would need. A caller asks for a class and gets a kind and a severity, or the fact that there is none.

**Promise.** `Lookup` returns a kind and severity that are in the live definition, or nothing. That promise holds only after `Check` has run against the definition, so `Run` calls `Check` before it hands out an event, and `Lookup` is not exported on its own; the report holds the checked mapping and the definition version it was checked against. A table that fails the check cannot produce a report, so no caller sees an unchecked kind.

**Substitution.** A later table (a new Anam definition version with a `knock` kind) must be a change in one file and its test. No other file names a kind. A test fails if any Go file but the table's contains a literal kind of the definition, found by reading the source, so the promise is held by the build and not by the reviewer.

## What I will build, and what I weighed and left

Built: `internal/events` (table, params, detector, radio events, clip mapping, report, run), `workbench events <session>`, a copy of the live definition in testdata, tests.

Weighed and left, with why.
- Writing the events into the cache through the job queue. Not done. A pure function of cached values, and the slot is for tools.
- One event per jolt, as the script wrote. Not done. Anam holds one per incident, and the counts on the card (19 knocks) are incidents.
- Emitting `arm` and `disarm` as events. Not done. They have kinds but were not sent on 12-12, and they are the arm's own summary, so they are a separate list in the report (`arms`), which keeps the start and end attitude, the mode and the length.
- The disarm reason from the `.event` file. Not read. The traces do not keep it, and keeping it means a new decode version and a decode of every log on the NAS again. Left as a note to the DA.
- Reading the CSV. Not done. Only cached traces.
