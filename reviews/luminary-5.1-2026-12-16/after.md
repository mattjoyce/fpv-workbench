# After review for rung 5.1

Reviewed on 2026-12-16 with Hickey x Armstrong and Fielding x Nygard.
The card remains doing. Live parity, browser and deployment evidence are absent.

## Hickey x Armstrong

One immutable view holds the snapshot at one W, Anam state and tool versions.
Bundles decode fresh payloads. Failed refreshes keep the old snapshot and the
first outage time. Config names the refresh policy `anam_refresh`, default `20s`.
Telemetry adds the held fact's time to verified cached traces on each request.
The lint refactor only separates cache reads from telemetry selection and output.

Only video misses enter the queue. Cached ranges use an open output descriptor
without hashing or taking the heavy slot. The synthetic remux test exercises
that boundary. ffmpeg receives fixed options and a digest-verified scratch copy.
Evidence paths are checked below the data root. Scratch paths stay in the cache.
Shutdown closes HTTP, the queue and the store. The unit supplies restart policy,
but its installation, linger and reboot recovery have not been checked.

## Fielding x Nygard

Bare API routes and version 1 aliases share handlers. Embedded page hashes pin
the unchanged client. Dynamic responses are marshaled JSON with an explicit
JSON content type. The shared writer's HTML body is the fixed embedded page.
Standard ranges and digest validators are tested, including 416 and conditional
GET and HEAD. The unchanged page shows W only. Age and outages are available
through `/api/status`, awaiting the agreed page change after parity.

## Provenance, departures and remaining work

Commit `8b6784f`, its testdata and `scripts/serve-oracle.ts` support the recorded
Python oracle execution. Goldens were generated with invented records and a
scratch HOME holding a dummy token, rather than hand-derived. The offline path
calls Python functions and assembles the session list in its wrapper. This
departs from the design's HTTP oracle against fake Anam. It was not rerun here.

Commit `77471f7` wires Biome 2.3.11 into CI and the hook. `command -v biome`
found no local binary. Biome has not run locally, no rules have been measured
or disabled, and no passing CI evidence was checked in this pass.

The live harness accepts seven documented 12-06 radio misses instead of proving
exact parity for those logs. Their sources remain outside the evidence folder.
Live parity, browser checks, ThinkPad deployment, required-check setup, the
page age and outage display, the full gate and a pull request remain open.
The architecture already names the policy and links the version 1 contract.
No architecture edit was needed. No push was made.

## Local verification

`go test ./internal/serve/` exited 0 and reported
`ok github.com/mattjoyce/fpv-workbench/internal/serve 3.900s`.
Only the requested package checks were run, with build caches under the
already ignored `cache/` directory. No full suite or gate was run.

`golangci-lint run ./internal/serve/ ./internal/config/ ./internal/jobs/`
with the canonical go-quality config exited 0 and reported `0 issues.`
The first run found a guarded marker read and proper-name warnings in addition
to the requested fixes. Their suppressions preserve existing response text.
