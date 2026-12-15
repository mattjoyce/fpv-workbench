# Request for an Anam submission precondition

- 2026-12-16 [sol] Rung 4.3 needs an atomic guard on a proposal built from a prior read. The submitter can check before a POST, but another writer can change the record between those requests.

A proposal names its read watermark W, session and guarded types. Each envelope names the hash it expects for the previous live identity, or absence. Ask Anam to check these expectations inside the same transaction that admits the entire batch. A mismatch must refuse every envelope in that batch and return the conflicting identities with the current watermark. The identity includes source and type as well as the payload identity.

An identity guard alone misses a new event beside the proposed event. Ask for a session guard too. Refuse if any fact in the guarded types for that session was written after W, even when the proposal does not name that identity. Session membership must include events through their flights, recordings and logs through their links, and placements through their session evidence. Define whether a retraction, a correction that moves a fact to another session, and a change followed by a reversion count. Counting all of them protects the meaning of the read.

An exact retry of a successful batch should be a no-op, with an explicit rule that does not let a partial match bypass the session guard. Multiple batches remain separate transactions. Either accept a whole proposal in one transaction or return a receipt that lets later batches distinguish writes from that proposal from concurrent writes. A client must report successful batches when a later one fails.

## Read contract inspected

The local daemon OpenAPI defines W as the newest anam-event's seq. Every write has its own seq and anam_time. `GET /v1/timeline?w=W` reads the record as it stood at W. Its `from` and `to` parameters narrow fact time, which is when a flight or event happened. They do not narrow when Anam learned it.

Before a POST, the submitter reads the same complete guarded types and fact-time windows at head and at the proposal's header W. It pins each read, follows receipt pages and splits either read on a 413. Comparing facet_id and content_hash exposes admissions, supersessions and retractions. Membership uses flights, links and paths from both versions, so moving a fact out of the session or retracting its flight does not hide its earlier membership. Existing held and proposed hash checks use that same head read instead of another identity read.

`GET /v1/changes?since=<anam-time>` lists anam-events with seq, anam_time, kind, facet_id and artifact_version. Its answer has index_seq and head w. The submitter refuses an incomplete or lagging answer. It reads from an absolute anam-time lower bound and filters event seq to the interval after the header W through the pinned head. Historical timeline reads around an intervening event recover membership of transient facts. This also detects a supersession followed by a reversion, even when the endpoint hashes match. Only versions acknowledged by earlier successful batches of the same invocation are exempt. A bounded change read starting at W would reduce this work, but the existing API can support the check.

The fake-server regressions in `.submitter-wip/scripts/test_anam_submit.py` exercise this client check without contacting Anam. They do not make the later POST atomic. Keep the server-side expected-previous-hash and session preconditions requested above to close the check-then-post window.

- 2026-12-16 [sol] Corrected the earlier claim that Anam could not answer written-after-W. Historical timeline reads and the changes log provide the evidence. The remaining correctness boundary is the transaction between checking and admitting the proposal.

## Approval

The file digest used by `--matt-approved` binds the flag to bytes. It is a tripwire, not proof that Matt agreed. Anyone who can edit the file or supply its digest can bypass it. Human consent needs a separate trusted approval channel if Anam is to enforce it.
