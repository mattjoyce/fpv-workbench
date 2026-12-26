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

## Shape

- **Container.** Debian slim with `ffmpeg`, `ffprobe`, `blackbox_decode` pinned to a commit, and the workbench. It runs as a non-root user that can read and write what the share's users write.
- **Data.** fpv is mounted at `/mnt/Projects/fpv`, so paths match the ThinkPad. It is read-only apart from what `BOUNDARIES.md` lets the workbench write.
- **Cache.** On a pool path, not under `/mnt/user`. That is a FUSE mount, which the local-disk check should refuse (not yet tried on Unraid).
- **Network.** A Tailscale sidecar gives the container its own name and one tailnet address, which `serve` already expects.
- **Secrets.** Matt places the Anam reader token and the Tailscale key on Unraid. Neither goes into the image or the repository.
- **Anam** stays where it is, read over the tailnet.

## Command channel

Plain HTTP and JSON on the server that serves the viewer.

- `POST /api/v2/jobs` with a command and a session gives a job ID. `GET /api/v2/jobs/{id}` gives state, progress log, JSON report and exit code. `DELETE` stops it.
- A job runs the same `workbench <command>` as a child process, so reports, exit codes and the one heavy slot stay as they are.
- Only listed commands and flags. No arbitrary paths, so `clean` waits for its cached jobs (6.5b).
- Job calls need a bearer token. The viewer stays open to the tailnet, as now.
- `workbench --remote <url> <command>` prints what the local command prints and exits with its code.

## Order

1. The viewer in the container, running beside the ThinkPad one. No Go changes expected.
2. The job API and its token.
3. The `--remote` client.
4. Cutover: compare `propose` output from both machines, then stop the ThinkPad service. ARCHITECTURE's "Machines" section changes with it.

## To find out first

- Unraid's cores, Docker version, Tailscale and pool path. Nothing was checked on the box when this was written, and it is assumed to hold the `Projects` share.
- Whether the image is published from CI to GitHub's registry (public, no data or secrets in it) or built on Unraid.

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
