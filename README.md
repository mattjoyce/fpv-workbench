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

Rung 2.4 adds `doctor` and `status`, the two commands an agent runs first. `doctor` checks the data root, Anam and its reader token, `ffmpeg`, `ffprobe` and `blackbox_decode` with their versions, and the cache (local disk, free space, a wedged heavy slot). Every probe runs at once under a deadline, so a hung NAS mount is reported as not answering and never waited on. `status` lists each evidence file of a session as extracted or not (or failed, with the reason), aligned or not, proposed or not, and on Anam or not. With Anam down it still answers, marks that column unknown and exits 3. Both print text, or one JSON document with `--json`.

```bash
go run ./cmd/workbench doctor
go run ./cmd/workbench status 2026-12-12-peace-park --json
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
