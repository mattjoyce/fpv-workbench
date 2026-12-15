# After review for rung 5.1

Reviewed on 2026-12-16 using Hickey x Armstrong and Fielding x Nygard.
This closes the local implementation pass. The card remains doing until the
live, browser and deployment evidence exists.

## Hickey x Armstrong

The snapshot owns copies of raw payloads at one W. Bundle construction decodes
fresh objects, and the immutable-bundle test checks repeated construction.
One atomic view carries the snapshot, confirmation time, Anam state and tool
versions. A failed refresh keeps the previous snapshot and first failure time.
The named policy is `anam_refresh`, default `20s`.

Telemetry uses extract's content keys and adds the held fact's time on each
request. The placement test changes `at` without changing the cache entry.
Serve reads no `analysis.placement`, so its strict reader remains outside this
rung. Version 1 still ignores clip clock rate, as the design explicitly allows.

Cached MP4 requests read a manifest and an open descriptor. Only a miss reaches
the queue. The real-remux test uses a tiny synthetic clip, removes its source,
holds an external heavy-slot lock and checks cached ranges. The queue supervises
ffmpeg, and shutdown closes HTTP, the queue and the store. The unit file supplies
process restart policy. Installation, linger and reboot recovery on the ThinkPad
remain unverified.

The carried edits reject unusable trace columns, distinguish absent radio
context from explicit null, preserve Python's repeated-session selection, and
avoid writing a second response after a stream has started. Retryable cached
failures can reach the queue again. Permanent remux failures remain results.

## Fielding x Nygard

The bare routes and `/api/v1/` aliases share handlers. The API contract names
the page's inputs and the accepted differences from Python. The three embedded
page files retain their pinned hashes. No page status change was authorized.
`/api/status` exposes age and outages, while the unchanged page shows only W.

The reported validator failure was an incorrect test expectation. A request
past the output's end returns 416, and `http.ServeContent` removes ETag from
that error response. The test now expects this standard behavior, keeps the
quoted manifest digest for successful responses and checks it on 304 for GET
and HEAD. No Last-Modified header is introduced. The focused test was observed
failing on 416 before the change and passing after it.

The live parity harness skips unless explicitly configured. It compares at
matching W, reports the known seven 12-06 radio misses and never requests a
Python video remux. Its MP4 checks require prepared Python cache files. No live
data, Anam or browser run was performed in this continuation.

## Provenance and departures

The four committed goldens came from executing the copied Python oracle's
functions with invented records, synthetic CSVs and a scratch HOME containing
only a dummy token. They were not hand-derived. Commit `8b6784f` contains the
fixtures and `scripts/serve-oracle.ts`. Its `--offline` path replaces Anam reads
with the invented record. I reran that path and the committed goldens remained
unchanged. This differs from the design's HTTP oracle against fake Anam because
the earlier sandbox could not listen on loopback.

Biome did not run. The earlier attempt recorded on the card found no installed
binary and failed to fetch pinned version 2.3.11. This continuation also found
no Biome binary. CI and the hook are wired, but recommended rules have not been
measured and none was disabled. Page lint and its required-check setting remain
open.

Live parity, the browser checklist, ThinkPad deployment and the optional page
status change remain with the coordinator. The full gate was not run because
this worker was explicitly told not to run `check.sh`. No push or pull request
was attempted. The architecture now names the refresh policy and links the
version 1 contract. These are limits of the evidence, not completed Done when
items.

## Local verification

`go vet ./internal/serve/ ./internal/config/ ./cmd/...` exited 0 with no output.
The focused validator regression passed after the test correction.

`go test -race ./internal/serve/ ./internal/config/ ./cmd/...` reported
`ok github.com/mattjoyce/fpv-workbench/internal/serve 5.897s`. The config and
CLI packages failed when their existing httptest servers tried to listen.
The sandbox denied the bind operation. This is not a passing full race run,
and those tests were not weakened or skipped to conceal it.

The initial golangci-lint run with the shared go-quality configuration timed
out while loading packages. A retry used a ten minute timeout. A passing lint
result must be recorded before calling the local Go checks complete.
