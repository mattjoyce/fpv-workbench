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

The command selects the config file from `--config`, then `FPV_WORKBENCH_CONFIG`, then `./config.yaml`. The [schema](internal/config/config.schema.json) lists the five settings. Each accepts an environment override and a flag. For example, `FPV_WORKBENCH_DATA_ROOT` overrides `data_root` and `--data-root` takes precedence over both. A relative path written in the config file is relative to that file, and a leading `~/` is your home directory. A relative path from an environment variable or a flag is relative to the working directory. The cache directory must be on local disk and outside the data root. The report gives each effective value and its source. Exit codes are 0 when every check passes, 2 for usage or a config that will not load, and 3 when a dependency is missing or not answering.

## Local quality gate

Use the patched Go toolchain named in `go.mod`, or a newer patched release. Clone [go-quality](https://github.com/mattjoyce/go-quality) at `~/Projects/go-quality`. In each new workbench clone run `git config core.hooksPath .githooks`. The hook runs the same gate as CI before each push.

## Reading

- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): the stages of a session, the seam with fpv, where state lives, how parts fail.
- [docs/LADDER.md](docs/LADDER.md): the rungs, one card each in [docs/cards/](docs/cards/) until the board moves (rung 1.6).
- [docs/history/](docs/history/): how the project started.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
