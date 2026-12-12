# Placement facets

`analysis.placement` records one directed alignment between two evidence units,
using one method. Workbench proposes these under `fpv-analysis`.
`anam_submit.py` submits the envelopes. The definition lives in
[`definitions/analysis.placement.json`](../../definitions/analysis.placement.json).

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
and throttle residual to one decimal place in microseconds. Normalize negative
zero and render each optional decimal with its fixed scale in the bytes sent to
Anam. The Python submitter currently parses and reserializes JSONL, so it must
preserve or restore those numeric spellings for this type before the producer goes
live. Anam canonicalizes key order and whitespace while preserving numeric
spellings. Omit run timestamps and other volatile diagnostics.

Report rejected attempts in the proposal. If a previously placed match becomes
unusable, propose an `unplaced` version of the same identity with a stable reason
code. A rejected attempt with no prior usable match needs only the report.

## Reading and selecting a placement

Use the session's stable fact time for `session_at`, emitted in UTC. Offset
corrections leave that anchor fixed. The placement sits at the session anchor in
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

Register the manifest on the FPV Anam server with authority over
`analysis.placement`. Before enabling proposal writes, verify the live manifest,
test same-match replay and supersession through `anam_submit.py`, and compare
the 12 December session against the existing evidence and alignments. Add
placement to a published projection when it needs a named read route.
