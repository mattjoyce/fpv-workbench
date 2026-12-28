---
rung: 9
status: doing
claimed_by: sonnet
blocked_by: [5.1-serve, 5.4-remux-prefill]
tags: [docker, unraid, serve, api]
---

# Run the workbench in Docker on Unraid, with an HTTP command channel

Matt, 2026-12-26: run from a container on Unraid, so the work is local to the
disks, the web viewer stays reachable, and other machines drive it over an RPC
or HTTP command channel. Split into rungs when reached, in the order below.

## Plan (Matt, 2026-12-27)

Move to the NAS with the same pattern as the health Anam. This replaces the
earlier Shape, Order and open questions, and `docs/unraid.md` and
`deploy/docker/compose.yaml`, which do not follow that pattern. The Dockerfile
stays.

Two containers, so the record stays up when the viewer is rebuilt and the viewer
never touches the ledger files.

| | `anam-fpv` | `fpv-workbench` |
|---|---|---|
| Build context | the `anam` share clone, pulled from GitHub | this repo's share clone, pulled from GitHub |
| Deploy folder | `unraid_admin/`, with `deploy.sh` and compose | `unraid_admin/`, with `deploy.sh` and compose |
| Config | copied from the `anam_fpv` folder by `deploy.sh` | copied from `unraid_admin` |
| Data | the record, on a direct disk path | fpv read-only, plus a cache on a cache-only share |
| Address | port 8807, Tailscale only | port 8810, Tailscale only |

- Nothing is built by hand on the server, which needs no git or Python.
- No database or lock file goes through `/mnt/user`.
- The reader token is made on the box, and only its hash goes into Anam's principals.
- `anam-fpv` must be built at commit `1cfaf62` or later. The health container's image is older than the FPV ledger's schema.
- The vault note, map link, port table and kanban card go in `unraid_admin`.

## Order

1. Deploy folder for `anam-fpv`, and build the image.
2. Rehearse on a copy of the record. Counts and a receipt must match.
3. Cut over. Pause fpv submits, stop the ThinkPad daemon, copy the data, start on the NAS. The ThinkPad copy stays for rollback.
4. Repoint fpv's submit script and the workbench. Tokens are unchanged.
5. Nightly backups, as the health record has.
6. Deploy the viewer. Video and log processing stay on the ThinkPad for now.
7. Later rungs: the job API and its token, then the `--remote` client, then processing on the NAS.

`BOUNDARIES.md` rule 11 was updated on 2026-12-28 when the ledger moved from
the ThinkPad to the `anam_fpv` container on Unraid.

## Command channel

Plain HTTP and JSON on the server that serves the viewer.

- `POST /api/v2/jobs` with a command and a session gives a job ID. `GET /api/v2/jobs/{id}` gives state, progress log, JSON report and exit code. `DELETE` stops it.
- A job runs the same `workbench <command>` as a child process, so reports, exit codes and the one heavy slot stay as they are.
- Only listed commands and flags. No arbitrary paths, so `clean` waits for its cached jobs (6.5b).
- Job calls need a bearer token. The viewer stays open to the tailnet, as now.
- `workbench --remote <url> <command>` prints what the local command prints and exits with its code.

## Costs

- The cache is made again once, because a new `ffmpeg` changes its keys.
- Old viewer links need the new host name.

## Done when (draft, for Matt to set)

- The explorer opens from the container, over the tailnet, with video, telemetry and lanes for 12-12.
- A command sent from the Mac runs on Unraid and returns the same report and exit code as a local run.
- `propose` for one session gives the same facts lines from the container as from the ThinkPad.
- The ThinkPad service is stopped and nothing is lost.

## Narrative
- 2026-12-26 [sonnet] Carded from Matt's ask. The architecture doc records about 90 s to copy a 12-12 clip off the share against 15 to 20 s to measure it, which is the gain expected from reading on the server.
- 2026-12-26 [sonnet] Claimed card 9 for step 1 only (the viewer in a container; no job API). `blocked_by` names 5.4, whose card still reads `doing` though `internal/clip` and `workbench remux` are on main; left as it is. Before (Hickey): the image is a value (binary, decoder, ffmpeg), and the machine's facts (paths, Anam's address, the token) stay outside it in the config and the mounts, so nothing per machine is complected into the build. The only state is the cache, derived and keyed by content and tool version, on a volume. Before (Armstrong): a missing mount or token must stop the start or be named by `doctor`, never become an empty folder; a dead Anam must leave the page up; a crashed serve is restarted by Docker, and a spent worker budget still needs a restart by hand. The LAN is the reach for this step (the ask of today), so the Shape's Tailscale sidecar is not built.
- 2026-12-26 [sonnet] Built step 1: `deploy/docker/` (Dockerfile, compose file, example config, smoke test), `deploy/docker/image.workflow.yml` and `docs/unraid.md`. No Go code of the workbench changed. `blackbox_decode` is pinned at `49e18ca` and built with the commit's date, since its digest is part of a cache key; and the workflow builds it twice and compares. The workflow builds the image, starts it with the shipped compose file and config on an invented session and Anam, runs `doctor` and `extract` inside it, and on a push to `main` publishes to ghcr.io with its own token. It is not active: the push of a file under `.github/workflows/` was refused because the `gh` token lacks the `workflow` scope, so the file waits beside the Dockerfile. Docker is not on the Mac either, so the image has never been built. The smoke test's requests passed on the Mac against a local build with real `ffmpeg` and the pinned decoder. Not done: anything on Unraid, the `docker run` line, host networking and Tailscale, the job API.
- 2026-12-26 [sonnet] After (Hickey): the image, the machine's config, the evidence and the derived cache are four separate values, each with one place, and the compose file is the only thing that joins them. After (Armstrong): a missing mount or token stops the start (`create_host_path: false`, and the smoke test tries the token), `doctor` names a wrong Anam or an unreadable share, and Docker restarts a crashed serve. A spent worker budget still needs a restart by hand, and there is no health check to do it.
- 2026-12-27 [sonnet] Matt asked for the move to the NAS in the health Anam's pattern, with the FPV record in its own container, and BOUNDARIES updated as we go. The plan replaces step 1's compose file and `docs/unraid.md`, which were written without reading `unraid_admin`. Read on 2026-12-27: the ThinkPad's `anam_fpv` daemon is v0.840 (`1cfaf62`, ledger schema 4), the health container is v0.826 (schema 3), and `anam_fpv` has no git remote. Nothing has been built or changed on the NAS. "Done when" is still the draft for Matt to set.
- 2026-12-28 [antigravity] Steps 1–5 completed on Unraid: the FPV Anam daemon now runs in container `anam_fpv` on Unraid, bound to Unraid's Tailscale IPv4 address on port 8807 only (not loopback or the LAN; Monday Appdata.Backup restarts cause brief expected outages). Same record, catalog, watermarks and tokens. Repointed the Mac and ThinkPad `config.yaml` files and verified `workbench doctor` passes from both at W 1848 (`v0.840-1cfaf62`). Updated `config.example.yaml`, `deploy/docker/config.yaml`, `docs/unraid.md`, and `docs/ARCHITECTURE.md` to reflect the new location and tailnet-only bind ahead of step 6 (deploying the viewer container on Unraid).
- 2026-12-28 [antigravity] Step 6 deployed on Unraid (`fpv-workbench` container on tailnet port 8810 with NVMe cache-only share and read-only evidence mount). Step 7 implemented: optional `jobs_token_file` config setting, authenticated `/api/v2/jobs` HTTP job API (`POST`/`GET`/`DELETE`) with strict command/flag allow-list and process-group cancellation, and `workbench --remote <url> [--remote-token-file <path>] <command>` CLI client that streams stderr progress, preserves stdout and exit codes, and cancels on `SIGINT`/`SIGTERM`.
