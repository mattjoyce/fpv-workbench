# fpv-workbench

A workbench for exploring FPV flying sessions, in Go. One binary with two uses:

- `workbench <command>` (extract, align, events, propose, status, explain, doctor): commands that Claude working in the fpv data folder, or any agent, runs against a session folder and Anam. Plain JSON out, safe to rerun.
- `workbench serve`: the session explorer, in the browser (video, events, telemetry, quality lanes, audio).

The workbench reads facts from [Anam](https://github.com/mattjoyce/anam) and evidence from the fpv data folder. It proposes facts files; it never writes to Anam itself. It holds code only, and nothing in it is the only copy of anything.

## Status

Rung 1.1: the module builds and prints its version. Nothing else yet.

```bash
go run ./cmd/workbench version
```

## Local quality gate

Clone [go-quality](https://github.com/mattjoyce/go-quality) at `~/Projects/go-quality`. In each new workbench clone run `git config core.hooksPath .githooks`. The hook runs the same gate as CI before each push.

## Reading

- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): the stages of a session, the seam with fpv, where state lives, how parts fail.
- [docs/LADDER.md](docs/LADDER.md): the rungs, one card each in [docs/cards/](docs/cards/) until the board moves (rung 1.6).
- [docs/history/](docs/history/): how the project started.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
