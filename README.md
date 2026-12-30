# fpv-workbench

A workbench for exploring FPV flying sessions, in Go. One binary with two uses:

- `workbench <command>` (extract, align, events, propose, status, explain, doctor): commands that Claude working in the fpv data folder, or any agent, runs against a session folder and Anam. Plain JSON out, safe to rerun.
- `workbench serve`: the session explorer, in the browser (video, events, telemetry, quality lanes, audio).

The workbench reads facts from [Anam](https://github.com/mattjoyce/anam) and evidence from the fpv data folder. It proposes facts files; it never writes to Anam itself. It holds code only, and nothing in it is the only copy of anything.

## Status

Rung 1.3 adds machine config and startup checks. Copy `config.example.yaml` to `config.yaml` and edit it for this machine. The cache directory is created when first used.

```bash
go run ./cmd/workbench version
go run ./cmd/workbench config check
go run ./cmd/workbench config check --config ./config.yaml --json
```

The command selects the config file from `--config`, then `FPV_WORKBENCH_CONFIG`, then `./config.yaml`. The [schema](internal/config/config.schema.json) lists the settings. Each accepts an environment override and a flag. For example, `FPV_WORKBENCH_DATA_ROOT` overrides `data_root` and `--data-root` takes precedence over both. A relative path written in the config file is relative to that file, and a leading `~/` is your home directory. A relative path from an environment variable or a flag is relative to the working directory. The cache directory must be on local disk and outside the data root. The report gives each effective value and its source. Exit codes are 0 when every check passes, 2 for usage or a config that will not load, and 3 when a dependency is missing or not answering.

Rung 2.3 adds `extract`. It decodes a session's blackbox logs with `blackbox_decode` and parses its radio logs into typed traces in the cache, and it reads only the session folder, so it runs with Anam down. The report is one JSON document on stdout and the progress is on stderr. Set `blackbox_decode` in `config.yaml` to the decoder's path, or leave it to be found on `PATH`. The decoder is Betaflight's [blackbox-tools](https://github.com/betaflight/blackbox-tools), built with `make` (the 12-12 traces were made with commit `49e18ca`).

```bash
go run ./cmd/workbench extract 2026-12-12-peace-park > report.json
go run ./cmd/workbench extract 2026-12-12-peace-park --retry
```

A failure is a result, stored with the reason. It is not tried again until the inputs change or you pass `--retry`, except for a failure the environment caused (a timeout, a full disk, an unreadable file), which `retry_may_help` marks and the next run tries again. Ctrl-C stops the decoder with the workbench.

Rung 2.4 adds `doctor` and `status`, the two commands an agent runs first. `doctor` checks the data root, Anam and its reader token, `ffmpeg`, `ffprobe` and `blackbox_decode` with their versions, and the cache (local disk, free space, a wedged heavy slot). Every probe runs at once under a deadline, so a hung NAS mount is reported as not answering and never waited on. `status` lists each evidence file of a session as extracted or not (or failed, with the reason), aligned or not, and on Anam or not. Its proposal section lists each existing analysis and records file, counts new, superseding and unchanged lines at one Anam watermark, and gives fpv the ordered files to send. A stale watermark says to rerun propose. Status never posts or writes files. With Anam down it still answers, marks that column unknown and exits 3. Both print text, or one JSON document with `--json`.

```bash
go run ./cmd/workbench doctor
go run ./cmd/workbench status 2026-12-12-peace-park --json
```

Rung 6.5a/6.5b add `clean`, which cleans and grades clips either to a single MP4 path (`-in`/`-out`, refused if under `data_root`) or across a whole session into `cache_dir` using named profiles. Built-in profiles match the colour-grade presets (`natural`, `crisp`, `warm-dusk`, `soft-recover`, `none`), and optional JSON profiles in `profiles_dir` (outside `data_root`) add or override them. Session mode runs clips one at a time through the shared heavy slot (staging off the share outside the slot), loads overlapping cached blackbox gyro traces automatically, preserves optional recording audio as AAC 96k, and publishes cached versions that `workbench serve` exposes in a `video` switcher beside speed without ever triggering a clean from the browser. Rung 6.5c adds the interactive **Studio** tab (exact Before/After frame wipe, 5-second clip preview, tone-curve & cleaner sliders, Save/Save As/Delete custom profiles), `workbench hash <session> [--verify]` for stat-validated SHA-256 sidecars in `sha256_dir` (outside `data_root`, reused automatically by `extract`), and an embedded internal-only Ductile v1.1.0 runner in Docker for queuing full `clean` and `hash` runs.

```bash
go run ./cmd/workbench clean --list-profiles
go run ./cmd/workbench clean 2026-12-12-peace-park --profile natural
go run ./cmd/workbench clean -in clip.mov -out ~/cleaned/clip.mp4 --profile natural
```

Rung 3.3 adds `propose`. It writes the session's measured facts, the blackbox, radio log and recording facts and the placements of the blackbox logs, as a facts file in the envelope `anam_submit.py` takes, and reports what each line would do to Anam: new, supersede (with the fields that change) or unchanged, predicted from Anam's own hash rule. It needs Anam, validates every payload against the live definition, and posts nothing. While the questions of the review of rung 3.3 are open, write to a scratch folder with `--out`.

```bash
go run ./cmd/workbench propose 2026-12-12-peace-park --out /tmp/proposals > report.json
go run ./cmd/workbench propose 2026-12-12-peace-park --dry-run
```

Rung 4.1 adds `events`. It finds the session's crashes, landings, knocks, pulls, turtles, blocked arms and mode changes in the cached traces, each with its place on the radio clock, its clip and the second of the clip, and the thresholds it was found with. Anam's kinds are checked against the live definition on every run, so it needs Anam, and it posts nothing.

```bash
go run ./cmd/workbench events 2026-12-12-peace-park > events.json
```

Rung 4.2 makes `propose` write a second file, of the session's flights (one per pack) and events, for the Anam source `fpv-records`, and adds `explain`. An event or flight Anam already holds keeps its id, found by where it is and not by what it is called, and keeps what a person wrote in its judged fields (kind, title, note and the rest); the evidence supplies only the measured ones. A new event is named for its log and its offset, and goes to Anam marked inferred. Titles and summaries that are somebody's words come from the session file's judgement section, keyed by fact id. `explain` prints the evidence behind one event, flight or placement: what `propose` would write for it, why, and what Anam holds. Both need Anam and post nothing.

```bash
go run ./cmd/workbench propose 2026-12-12-peace-park --dry-run > report.json
go run ./cmd/workbench explain event:2026-12-12-pack-2-crash-054651
```

## Local quality gate

Use the patched Go toolchain named in `go.mod`, or a newer patched release. Clone [go-quality](https://github.com/mattjoyce/go-quality) at `~/Projects/go-quality`. In each new workbench clone run `git config core.hooksPath .githooks`. The hook runs the same gate as CI before each push.

## Reading

- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): the stages of a session, the seam with fpv, where state lives, how parts fail.
- [docs/LADDER.md](docs/LADDER.md): the rungs, one card each in [docs/cards/](docs/cards/) until the board moves (rung 1.6).
- [docs/history/](docs/history/): how the project started.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).

## Serve the explorer

`workbench serve --config path/to/config.yaml` embeds today's explorer page.
The [version 1 contract](docs/api-v1.md) documents its routes and known limits.
The bare `/api/` paths and `/api/v1/` aliases use the same handlers. `/api/status`
reports W, seconds since Anam last confirmed it, Anam's state, tool availability
and whether the heavy worker is down. The unchanged page shows W only. Its age
and outage display wait for the page change after parity.

The default address is `tailnet:8810`. Serve requires one IPv4 address in the
Tailscale CGNAT range and exits 3 if none or several are found. It never falls
back to all interfaces. The example config uses a loopback address for local
development. Keep the old origin when replacing Python so pasted links resolve.

`anam_refresh` defaults to `20s`. Each interval probes Anam's W and reads every
live facet only when W changes. Admitted and endorsed facts are shown. A failed
refresh keeps the last complete snapshot. Without a first snapshot, data routes
report an error while the page and status route stay available. Anam's error
text never becomes the public status phrase.

Run `workbench extract <session>` first for telemetry. A telemetry request never
starts a decode. The 12-06 radio files outside the session's evidence folder are
not extracted, so that session's seven radio charts differ from Python until
ingest supplies those files. Serve reads evidence and Anam and writes only its
local cache.

A clip's first GET or HEAD copies and verifies the source, then remuxes it through
the one heavy worker. ffmpeg copies video and makes AAC audio. A busy slot is
retried every two seconds, bounded by `job_timeout`. The first open can take
minutes. Cached MP4 reads and byte ranges take no slot, hash no output and read
no share. Cached reads keep working when the worker is down. Restart serve by
hand after its worker restart budget is exhausted.

To make the first open instant, run `workbench remux <session>` beforehand (rung 5.4). It makes each clip of the session into the same cache entry serve would make, so serve finds it made. It runs one clip at a time through the heavy slot, beside a running serve, skips a clip already made without reading the share, and prints one line per clip: `made`, `cached` or `failed` with the reason. It exits 1 if any clip failed. `--clip rec:<id>` makes one. It needs Anam, to name the session's clips. A clip it was making when interrupted, or when the share or worker stopped answering, is `stopped`, not `failed`, and the run ends with exit 3. A session with no recordings prints `no clips in session <name>` and exits 0. It prints the ffmpeg it resolved and that ffmpeg's version on stderr first, so the operator can see that it matches serve's: set `ffmpeg` in the config to an absolute path, so the command and the serve unit resolve the same binary and so the same cache key. After each clip it makes it rests a moment, so a request of a serving explorer waiting for the heavy slot gets it. Its output stays in `cache_dir` and is never written beside the evidence.

```bash
go run ./cmd/workbench remux 2026-12-12-peace-park
go run ./cmd/workbench remux 2026-12-12-peace-park --clip rec:0123456789ab
```

An ffmpeg failure on the input stays cached until its content or tool key
changes. Serve has no retry flag. Environment failures remain retryable through
the job queue. Each clip can add about 400 MB to local disk. Check `workbench
doctor` before warming clips and use `workbench cache prune` as needed. Pruning
uses entry age, not the last time a clip was played.

The page treats clip time as rate 1 and can drift by about 0.3 s on a five minute
NTSC clip. This version keeps Python's behaviour. It does not read
`analysis.placement`. A later reader must enforce known versions and fields.

### Run on the ThinkPad

Build and install the binary at `~/.local/bin/workbench`, place the machine
config at `~/.config/fpv-workbench/config.yaml`, and install
[the user unit](deploy/systemd/fpv-workbench-serve.service) at
`~/.config/systemd/user/fpv-workbench-serve.service`. Give tool paths in the config
if the unit's PATH does not contain ffmpeg or blackbox_decode.

```sh
loginctl enable-linger "$USER"
systemctl --user daemon-reload
systemctl --user enable --now fpv-workbench-serve
journalctl --user -u fpv-workbench-serve
```

Linger brings serve back after reboot without a login. A user unit cannot be
ordered after tailscaled. The unit retries every five seconds if tailnet binding
or the data root is unavailable. Confirm the paths and systemd support on the
machine before installation. Shutdown gives HTTP five seconds, then stops the
queue and its tool process group, then closes the cache.

### Run on Unraid

`deploy/docker/` holds a Dockerfile (Debian, `ffmpeg`, `blackbox_decode` at a
pinned commit and the workbench), a compose file and an example config for the
explorer in a container. The data folder is mounted read only and the cache is a
volume. The steps are in [docs/unraid.md](docs/unraid.md). The CI job that
builds and tests the image and publishes it to `ghcr.io/mattjoyce/fpv-workbench`
is in `deploy/docker/image.workflow.yml`, and is not active until it is moved to
`.github/workflows/`.

### Parity

The Python explorer is gone (rung 5.2). Its API is the version 1 contract in
`docs/api-v1.md`, and CI checks `workbench serve` against the goldens in
`internal/serve/testdata/v1`, made from the Python explorer before it was
retired. Live parity with it was shown on 12-12, 12-11 and 12-06 (card 5.1).
