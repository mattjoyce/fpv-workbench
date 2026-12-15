# Hickey x Armstrong and Helland x Kleppmann, After pass on rung 4.2

Rung 4.2, written 2026-12-15 by sonnet after the code, against `before.md` in this folder. The lenses are the same. The code under review is `internal/propose/records*.go`, `internal/propose/explain.go`, the additions to `internal/events` and `cmd/workbench/explain.go`.

**Verified, with the commands.** 12-12 against the live record at W 498, nothing posted, nothing written under the data root: `workbench propose 2026-12-12-peace-park --dry-run` (events 39 detected and proposed, 39 matched, 0 minted, 0 held; flights 5 matched), the live tests `TestLiveRecordsOf1212AreTheEventsAndFlightsOnAnam` and `TestTwoLiveRunsOfTheRecordsGiveTheSameBytes`, and `workbench explain` on an event, a flight and a placement. The scratch record was in use by another agent, so no submission was tried (see the card).

## Hickey: did the code keep what the Before pass promised

**Data and process.** The proposal is still a pure function of the align report, the cache, the session file and the facts Anam holds. Matching (`records_match.go`) takes values and returns pairs, with no Anam, no file and no clock; its tests run on invented numbers. The per-field lists of measured and judged fields are data (`records_payload.go`), and a test fails if the live definition has a field that is in neither list or a listed field it lacks, so a new field in Anam's definition cannot silently be carried or dropped. `settle` is the one place the two authors meet.

**State.** One `recBuild` per run, one goroutine, nothing shared, so no mutex or channel is called for. The only state that outlives a run is the file and what Anam holds.

**Complecting found and fixed in the review of my own code.**
- `kept` first compared what the proposal would write (which has the session file's judgement applied) with the detector's default, so a field that the session file changed would have been reported as Anam's. It now compares what Anam holds. A test (`TestAJudgedKindOnAnamStandsAgainstTheDetectorAndIsReported`) holds the kind, severity and title.
- Held items named their kind as `activity.flight-event` trimmed in one place and `activity.flight` untrimmed in another. They are `event` and `flight`.
- The review gate was in the code (everything new is `inferred`) but not visible to the caller who submits. `records.needs_ok` lists the facts whose title or summary is the session file's, so whoever submits asks Matt about those first (Q4).
- A first draft put the flights, the events and the lines of the file in four functions of 60 to 85 statements each. They are split by what each does (`packsOf`, `heldFlights`, `nameFlights`, `measureFlight`, `candidates`, `eventHeld`, `nameEvents`, `measureEvent`, `validate`, `diff`, `summarise`), and the gate's `funlen` is clean.

**Simple, not only easy.** One rule decides every field of a fact Anam holds: measured from the evidence, judged from Anam, session file last. The 12-12 case needed no special case: the hand-edited event is matched by where it is, and its note stands because notes are judged.

**Left complected, on purpose.** `Proposal` now holds two files and a pointer to the builder, which `explain` reads so that it says exactly what `propose` would. The alternative, running the proposal twice from `explain`, would let the two disagree.

## Armstrong: what fails alone

Failure paths and the test for each (all in `records_test.go`, `explain_test.go`, `cmd/workbench/explain_test.go`):
- Anam down: nothing is written and the exit is 3 (`TestAnamNotAnsweringWritesNoRecordsAndNoAnalysisFileEither`, the CLI test for `explain`, and the existing propose one).
- The class table refused by the live definition: both files stop, exit 1 (`TestATableThatTheLiveDefinitionRefusesStopsBothFiles`).
- A file the detector cannot read: no retry would help, the rest is written and the run is not ok (exit 1); a retry may help, nothing is written (exit 3) (`TestAFileTheDetectorCannotReadMakesTheProposalPartialOrStopsIt`). Added in this pass, since the Before pass named it and the first draft of the tests did not.
- A cancelled run proposes nothing (`TestACancelledRunProposesNothing`, also added in this pass).
- A log that is not placed, or whose placement the bars hold, holds its events and leaves its arm out of the flight; a pack with no flight holds its events; packs that disagree propose nothing; a flight id Anam holds for other arms is not taken over; an event id that clashes is held.
- A write that fails is the writer's: both files go through `Commit`, one by one, and a second run leaves both alone (`TestACommittedRecordsFileIsWrittenOnceAndLeftAlone`).

**Not covered by a test.** Two files and one write failing between them: the first is written, the second is not, and the command exits 3 with the report naming each file's outcome. A rerun completes it (the writer leaves an unchanged file alone). I judged this the same as the analysis file's own partial-write case, which is already the writer's contract, and did not add a fault-injection test.

## Helland x Kleppmann: identity, supersession, immutability

**Identity.** The test is the 12-12 record itself: 39 of 39 events and 5 of 5 flights keep their ids, the hand-edited one among them, and nothing is minted (`records.events.minted` is 0). A rerun against the proposal's own submission is all unchanged and the same bytes (`TestARerunAgainstItsOwnSubmissionChangesNothing`, and two live runs give the same bytes), and a better alignment moves the time and not the id (`TestABetterAlignmentMovesTheTimeAndNotTheId`). The matcher is one to one and ordered by distance, kind and id, so the pairs do not depend on the order the events are listed in.

**Supersession.** Every change the dry run predicts is in a measured field (`TestLiveRecordsOf1212...` fails on a judged field that changes, or a time that moves more than 20 ms). The 35 events and 5 flights that would supersede do so by 1 to 11 ms of time, 0.1 to 0.2 s of clip time, and for the flights 0.1 to 0.2 s of `arm_at_s`: the placements of rung 3.3 and the clip fits of rung 3.2 that the events were not rebuilt on, which the 3.3 review (P3) said rung 4.2 would resend. They are real changes and are reported field by field; no tolerance hides them.

**Immutability.** A superseded event stays in the ledger with its earlier note, so the hand-edited event's history is kept either way; the carry rule keeps the live fact's note too, so nobody reading the live fact loses it.

**Not decided here, for Matt.** Whether the 40 sub-second supersessions are worth sending now, or should wait for the next change to the events. And whether a correction to `kind` should have a place in the session file; it needs a schema change to a file he owns, so it was not done.
