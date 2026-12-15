# Hickey x Armstrong and Ousterhout x Liskov, After pass on rung 4.1

Written 2026-12-14 by sonnet, after the code, against `before.md` in this folder and the branch `rung-4.1`. The lenses are the same two pairs, After mode. Find pure values bound to processes that should not own them, find every external call and say what bounds it, find where simple has slid into easy, and find callers that lean on what the interface never promised.

## What was checked, and how

- The 12-12 run reads the machine's cache read only and produces 45 events. The 39 that have an Anam kind match the 39 live `activity.flight-event` facets (testdata `events-2026-12-12.json`) one for one in time order. The time is within 11 ms, the kind, severity and title are equal, the log id and the clip (`rec:` and the first 12 of the clip's sha256) are equal, the offset is within 0.06 s, and the jolts, peak g and width (and for a pull the g and width) are equal. `TestThe1212EventsAreTheOnesOnAnam` asserts all of it.
- The pure parts (detector, grouping, classing, clip mapping, the table's check) are tested on synthetic logs built in the test, so CI needs no data.
- The seam between align's report and the events is tested by `assemble` with a hand made align report and an in-memory cache, so the instant arithmetic, the two clip bases, the unplaced log, the duplicates, the failed file and the cancelled run are covered without the NAS.

## Hickey

**Pure values bound to processes.** None found that matter. `Detect`, `classify`, `Check`, `Locate`, `FMChanges` and `NeverArmed` take values and return values and touch no file, clock or global. The one stateful thing is `worker`, which holds the report being filled and is used by one goroutine, one file at a time, so no lock is needed. There is no goroutine in the package, so no shared datum needs a mutex or a channel.

**Where state lives.** Nowhere new. The cache, align's placements and Anam's definition are read. The report is the only output and it goes to stdout. The thresholds are one value, copied into the report once and into each event, so nothing reads a threshold from anywhere but that value.

**Easy that looks simple.** Two places were weighed and left.
- `Event` is wide (a `Values` struct with fields that apply to some classes only, left out of the JSON when empty). A sum type per class would be tighter, but the report is read by `explain`, `serve` and an agent as plain JSON, and one shape with omitted fields is the shape they can read. The table of which fields a class fills is in `build.go`.
- `Reader` is an alias for align's `TraceReader`, which has `Digest` that events never calls. Align's `RunReader` needs both, so a narrower interface would not compile into the call. It is one line to split if align's interface narrows.

**One real complecting found and fixed.** The first version let a clip's failure vanish. A clip that align failed on was not in the report's `skipped`, so an event could have no clip and nothing said why. A failed clip result is now a skip with its reason and the exit is 1, as for a failed blackbox file.

## Armstrong

**Every external call.**
- Anam, the live definition. One call, bounded by the client's own timeout, and a failure is exit 3 with nothing reported. There is no fallback on purpose, since a report with unchecked kinds would be worse than none.
- The data root. `extract.ReadFolder` under the deadline (30 s), the one place the folder is read. The cache read goes through `extract.Traces`, which bounds a read that needs the share by the job timeout, and which is the only thing that knows a cache entry's name.
- `blackbox_decode --help` and `ffmpeg -version` are started by `extract.Traces` for the version in the cache key, as in align. No heavy slot is taken and no media is decoded.
- Cancellation is checked between files, and stops with exit 3 and the events found so far left out, since a partial report presented as whole is the thing to avoid.

**Who supervises.** The command is the supervisor. Each arm is read on its own, so a log that cannot be read (no accelerometer, a clock that goes backward) is a skip with its reason and the other arms are still reported. Exit 1 says that some inputs were left out and `skipped` says which.

**The contract.** Exit codes are the contract's. 1 for a failed or unreadable input and a table that does not match, 2 for usage, config, a missing session or an extract not yet run, 3 for Anam, the data root, the cache or a cancel. The report is one JSON document in every case, also for a config that will not load.

**What can still go wrong, and is not caught.**
- A `blocked` radio log is any log whose every flight mode ends in `!`. A failsafe mode text, which also ends in `!`, would read as blocked if it filled a whole log. Not seen on 12-11 or 12-12.
- The mode change rule reads the radio's text. It is verified against the real flight mode text of the 12-11 radio logs (a log of `ANGL* ANGL HOR AIR` gives two changes, read with the radio parser on the NAS and not kept in the tests) and by unit tests, and 12-12, which is all one mode, has none.
- The detector's `CountsPerG` of 2048 is the legacy script's constant, taken for this accelerometer. A craft with another range would give the wrong g. It is a field of `Params`, so it is visible, but it is not read from the log header.

## Ousterhout and Liskov: the class table

**Deep or shallow.** The package's surface is `Run`, `Detect`, `Params`, `Check`, `Checked`, `NewClips`, `Report` and the types the report holds. The table is a slice of rows in one file, reached only through `Check`, which returns a `Checked` whose `Kind` is the only way an event gets a kind. That is as small as it can be and still be checked.

**The promise.** `Checked.Kind` returns a kind and severity that are in the definition `Check` read, or none. `Run` builds every event through a `Checked`, so no event carries an unchecked kind. `TestNoFileButTheTableNamesAKindOrASeverity` holds the substitution claim for the names that are not also class names (`manoeuvre`, `rearm-attempt`, `major`, `minor`). The names that are also class names (`crash`, `landing`, `turtle`, `info`) are not covered by that test, and that is a gap in what the test can prove, not in the code.

**Where a caller could lean on what was not promised.** Rung 4.2 will read `Proposable`, `Kind` and `Severity`. It must not read `Class` for a kind, since `knock` is a `crash` on Anam and a class named `crash` is a different thing. The report's `mappings` says so for each class.

## What I would change next, and did not

- The event ids. Anam's ids (`event:2026-12-12-pack-1-knock-053917`) name a pack and a local time, and one of the 12-12 events (`pack-2-crash-054651`) has the class `crash` in its id and the title "knock, flew on", because it was reclassed by hand after the video. The port calls it a knock, so a port that names ids by class would make a new fact where Anam has one. That is rung 4.2's to settle with Matt, and it is in the report to the DA.
- The disarm reason of the `.event` file is not read. The traces do not keep it.

## After the Opus review of PR #15 (2026-12-15)

The review found what the first After pass did not, and the first of them was the pass's own blind spot. I tested the file-level skip with a fixture of my own making (an OK status with an unplaced log) that align never produces. Align marks a file failed when any log is unplaced, so on real output one unplaced log silenced every placed log in its file. The lesson for the seam is that a fixture of another package's output must be that package's output, and the fixture now is. The same review caught that a cancelled run left a partial list (the After pass said it did not), that a clip reached through the radio clock claimed less uncertainty than it had, that retryable failures exited 1 where the contract says 3, and that two packages read the radio's flight mode text two ways. That last one is Hickey's complecting, a rule in two places that must agree, and it is now one function in `radiolog`.
