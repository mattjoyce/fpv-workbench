# Placement facets

`analysis.placement` records one directed alignment between two evidence units,
using one method. Workbench proposes these under `fpv-analysis`.
`anam_submit.py` submits the envelopes. The live definition is version 1, kept at
[`definitions/history/analysis.placement.v1.json`](../../definitions/history/analysis.placement.v1.json).
[`definitions/analysis.placement.json`](../../definitions/analysis.placement.json)
is version 2, which goes live after rung 3.4 merges (see "Version 2" below).

## Identity and updates

| Change | Anam outcome |
| --- | --- |
| Same target, reference and method, with identical canonical payload | No-op |
| Same target, reference and method, with a corrected offset, uncertainty, fit or outcome | Supersede that facet |
| Different target, reference or method | Admit a new facet alongside the existing one |

Each evidence reference contains its Anam source, type and payload ID. Use the
Betaflight log segment ID, including the segment suffix, for a segment. Keep the
method identifier stable across implementation revisions. Assign another method
identifier for a distinct technique whose results should coexist. Register the
manifest as version 1 and retain every emitted definition version in the catalog.
Definition versions track changes to the contract. Artifact versions track changes
to a match.

Use signed integer milliseconds for target start minus reference start. Use
integer milliseconds, rounded up, for local timing uncertainty. Omit uncertainty
when it is unknown. Where available, round correlation to three decimal places
and throttle residual to one decimal place in microseconds, and normalize
negative zero. Spell each rounded number as Python's `repr` of the rounded value
(`round(x, n)`): the shortest digits that read back to the same float, always with
a decimal point, so `0.95` and `5.0` and never `0.950` or `5`. The Python
submitter parses and reserializes every line and spells numbers that way
whatever the file said, so the bytes of the file are what Anam hashes only when
they already have that spelling, and a number spelled any other way is a different
fact. Anam canonicalizes key order and whitespace while preserving numeric
spellings. Omit run timestamps and other volatile diagnostics. (Rung 3.3; this
replaces "render each optional decimal with its fixed scale", which the submitter
cannot honour; Matt, 2026-12-13, rung 3.3 Q1.)

Report rejected attempts in the proposal. If a previously placed match becomes
unusable, or a better aligner places the log by another method, propose an
`unplaced` version of the same identity with a stable reason code
(`method-not-applicable`, `below-threshold`, `no-partner`, `evidence-missing`,
`duplicate-of-another-log`, `low-confidence`, `method-not-sent`, `not-measured`). The producer sends every identity it
has sent, placed or unplaced, on every run, and retracts nothing. A rejected
attempt with no prior usable match needs only the report, and a `first-row`
placement, which assumes and does not measure, is never sent. (Rung 3.3 Q6, Matt, 2026-12-13.)

## Version 2 (rung 3.4)

Version 1 is live until the change is made. `definitions/analysis.placement.json` is
version 2 (Matt approved it on 2026-12-15, with only `rate_ppm` must-understand), and
version 1 is kept beside it at `definitions/history/analysis.placement.v1.json`, as
`anam_fpv` keeps earlier versions. Version 2 changes nothing about identity, the
fact time or the required fields, so every version 1 payload is a valid version 2
payload, and a version 1 payload sent again under version 2 is a no-op (scratch
record, rung 3.4). It adds three optional fields.

| Field | Type | Meaning |
| --- | --- | --- |
| `rate_ppm` | integer, plus or minus 100000 | The target clock's rate against the reference clock's, in parts per million above one: how many seconds of the reference pass for each second of the target, less one, times a million. 1000 for a recorder that stamps NTSC frames as 60 a second (1.001). Omitted when the rate was not measured, and the clocks are then taken to run alike. |
| `residual_px` | number, 0 or more | A clip placement's picture fit residual, the root mean square, in pixels of a picture shrunk to 160 pixels wide, of the picture's slide for one frame that the gyro does not explain. Three decimals. |
| `sticks_residual_us` | number, 0 or more | The sticks fit's residual in microseconds of pulse width, for a `sticks-fit` or `pack-power-on` placement. `residual_us` stays the throttle fit's. |

`offset_ms` is the offset at the target's start. A point t seconds into the target
lies at `offset_ms` plus t times (1 + `rate_ppm` / 1000000) seconds from the
reference's start, so a reader that ignores the rate drifts 1 ms for each second of
the clip, which is 245 ms where a log 245 s into the clip meets it. An `unplaced`
placement carries no `rate_ppm`, `residual_px` or `sticks_residual_us`, and may
still carry `correlation` and `residual_us`, as version 1 allowed.

**Must understand.** Anam has no rule of this kind in its definition format. Only
the rate has one: it is listed in `handling.must_understand` as `/rate_ppm`, a JSON
Pointer as `identity_key` is, and its description begins "Must be understood". A
reader that does not know a listed field does not use a placement that carries it,
and says so. The other two fields are measures a reader may leave unread without
getting a placement wrong. The gate does not enforce this; the readers do. A reader
of Anam's placements decodes them strictly, with unknown fields an error and only
versions 1 and 2 known, so an unknown field is never skipped.

**One time per clip.** A clip has one placement for each log it overlaps, and
the recording's `at` is the one time per clip. A reader that wants one placement per
clip uses the one the recording's `timing.note` names, as `Placement <id>`. The others
are the same clip placed on other logs, to be chosen among by uncertainty.

**What is sent.** `propose` writes a clip placement only when the live definition is
version 2, and reports it and writes nothing while it is version 1, and does not
guess at a later version. Under version 2 it writes every placement of a clip that
clears the bars on a log that is placed in the same run (eleven for the five clips of
12-12), each as its own fact (method `gyro-motion-fit`, target the recording,
reference the blackbox log), with `rate_ppm`, `residual_px`, `uncertainty_ms` local to
the match and `correlation`. The rate is left out when it was assumed and not
measured. The recording's own time rests on the best of them, and follows it: when a
placement Anam holds agrees with the new fit (the offset within its uncertainty, the
correlation within 0.01, the picture residual within 0.02 px, the same rate) it
stands as it is, so a run on another machine is a no-op. A clip placement that stops
applying is sent as `unplaced` with a reason code, like a log's. A log placement keeps its version 1 payload and does not
carry `sticks_residual_us` until a wave decides that it should, since sending it would
supersede the pack-power-on placements already held.

**Versions in one type.** After the change the ledger holds placements admitted under
version 1 and under version 2. A consumer reads payload fields and never the row's
version. The submitter asks the daemon for the current version and stamps every
envelope with it, and the gate refuses an envelope shaped to another one.

## Reading and selecting a placement

Use the session's stable anchor for `session_at`, emitted in UTC: local midnight
of the date in the session's id in the record's zone (`2026-12-11T13:00:00Z` for
2026-12-12-peace-park). It is not the `activity.session` fact's `at`, which can be
superseded. Offset corrections leave that anchor fixed. (Rung 3.3 Q5, Matt, 2026-12-13.) The placement sits at the session anchor in
Anam. The workbench derives the aligned start for a consumer by adding the offsets
along the reference chain to the radio log start. Follow only chains in the same
session. Require a complete, acyclic chain ending at a known radio time, and
propagate unknown uncertainty. Sum known local uncertainty bounds along a chain
and include anchor uncertainty where known. Consumers requiring a timing bound
accept only chains with a known bound inside their tolerance.

An inline log-shaped Anam projection can serve `analysis.placement` with
`activity.flight.edgetx`, `activity.flight.betaflight` and `media.recording`.
Query the placement pointers together with each evidence type and its payload ID,
then check the evidence source on each join. Exclude superseded or unplaced
versions when selecting a candidate. Choose the usable chain with the lowest
known total uncertainty, using stable placement IDs to break ties. A consumer
that accepts unknown uncertainty can use such a chain when no eligible chain
has a known bound. Use artifact history for comparisons across reruns.

The server's bundled timeline uses the evidence facets' existing `at` values.
Workbench consumers that perform alignment use the derived time. Inline
projections select facets and Datalog can join their values, while the workbench
owns chain resolution and consumer-specific tolerances. The references live on
the placement payload and can be joined without separate `record.edge` writes.

## Rollout

Version 1 was registered on the FPV Anam server with authority over
`analysis.placement`. Version 2 goes in the way a new version does: edit the
catalog's `analysis.placement.json`, move version 1 to `history/`, restart the daemon,
which admits the change at its next start, then run `propose` for the clip wave. This
is one way: facts and versions are never withdrawn. Before enabling proposal writes, verify the live manifest,
test same-match replay and supersession through `anam_submit.py`, and compare
the 12 December session against the existing evidence and alignments. Add
placement to a published projection when it needs a named read route.
