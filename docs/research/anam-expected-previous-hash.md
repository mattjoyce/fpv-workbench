# Request for an Anam submission precondition

- 2026-12-16 [sol] Rung 4.3 needs an atomic guard on a proposal built from a prior read. The submitter can check before a POST, but another writer can change the record between those requests.

A proposal names its read watermark W, session and guarded types. Each envelope names the hash it expects for the previous live identity, or absence. Ask Anam to check these expectations inside the same transaction that admits the entire batch. A mismatch must refuse every envelope in that batch and return the conflicting identities with the current watermark. The identity includes source and type as well as the payload identity.

An identity guard alone misses a new event beside the proposed event. Ask for a session guard too. Refuse if any fact in the guarded types for that session was written after W, even when the proposal does not name that identity. Session membership must include events through their flights, recordings and logs through their links, and placements through their session evidence. Define whether a retraction, a correction that moves a fact to another session, and a change followed by a reversion count. Counting all of them protects the meaning of the read.

An exact retry of a successful batch should be a no-op, with an explicit rule that does not let a partial match bypass the session guard. Multiple batches remain separate transactions. Either accept a whole proposal in one transaction or return a receipt that lets later batches distinguish writes from that proposal from concurrent writes. A client must report successful batches when a later one fails.

## Read contract inspected

The local Anam source exposes snapshot W in `internal/api/timeline.go`. Timeline entries in `internal/fold/value.go` have no write sequence or anam time. Fact time is the time a flight or event happened and cannot establish when Anam learned it.

`GET /v1/changes` takes an anam-time range, not a type, session, fact-time window or starting W. Its rows have `seq`, `anam_time`, `facet_id` and `artifact_version`. The answer also has `index_seq` and head `w`. The reader must reject an index behind the head. Joining those rows with a complete current timeline can identify current facets written after W. It requires reading the changes history from a known lower bound and does not by itself recover session membership of a fact that was later retracted or moved. Comparing current hashes with a snapshot at W also misses a change followed by a reversion.

Please expose a bounded change read from W with type and session membership at both versions, or include the latest write sequence on timeline entries and define how deleted or moved members are guarded. Do not claim an exact written-after-W check from fact time or from the read watermark alone.

## Approval

The file digest used by `--matt-approved` binds the flag to bytes. It is a tripwire, not proof that Matt agreed. Anyone who can edit the file or supply its digest can bypass it. Human consent needs a separate trusted approval channel if Anam is to enforce it.
