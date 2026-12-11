# fpv-workbench ladder

**Goal.** A Go workbench, in its own repository, for exploring flying sessions: one binary that serves the explorer (video, events, telemetry, quality lanes, audio, spans and references), reading facts from Anam and evidence from the fpv data folder, plus the analysis that turns raw device files into what the explorer shows. The fpv folder stays the data and the memory; the workbench holds code only.

**Rungs** are the stable steps. Each one leaves the workbench working and committed. Fractional rungs insert (1.25 between 1.2 and 1.3). One card per rung; `blocked_by` names card files.

**Review.** Hickey x Armstrong is the project's primary luminary pair (Matt, 2026-12-12) and the standing lens. Each rung that adds design opens with the Before questions (what is data and what is process, where does state live, what is complected) and each rung that adds code closes with the After pass. The go-quality gate must pass before a rung is done.

## Where state lives (the first design decision, from the Before pass)

| What | Kind | Owner | Workbench may |
|---|---|---|---|
| Anam ledger: sessions, packs, events, placements, findings | facts, immutable, superseded by id | Anam daemon, on the ThinkPad | read only (reader token). Writing stays in fpv with the data (Matt, 2026-12-12) |
| Evidence: clips, blackbox, radio logs, WAVs, photos | raw files, immutable, sha256 in Anam | fpv data folder | read only |
| Decoded and derived: blackbox CSV, thinned telemetry, MP4 remux, quality indices | values computed from evidence | workbench cache | create, delete, rebuild at will; keyed by the source's sha256 |
| The workbench itself | code and config | fpv-workbench repo | everything |

Nothing in the workbench is the only copy of anything.

## Rungs

The shape is in `ARCHITECTURE.md`: stages 2 to 4 are `workbench` commands invoked by Claude in fpv (or any AI) against the session folder and Anam; stage 5 is `workbench serve`, the explorer.

| Rung | Card | What stands at the end of it |
|---|---|---|
| 1.1 | `1.1-create-the-repository` | Go module, GitHub primary (public, `main`), NAS and ThinkPad clones |
| 1.2 | `1.2-quality-gate-and-ci` | go-quality gate local and in CI, pre-push hook, JS lint |
| 1.3 | `1.3-config-and-data-contract` | One config: data root, Anam, cache, address |
| 1.4 | `1.4-design-review-before-code` | Hickey x Armstrong Before pass on ARCHITECTURE and the ladder |
| 1.5 | `1.5-move-tooling-out-of-fpv` | Explorer and tool scripts moved with provenance |
| 1.6 | `1.6-board-and-standards` | Board in kanban-cards, CLAUDE.md, standards |
| 2.1 | `2.1-session-and-evidence-model` | Session folder, evidence, session file and Anam as values |
| 2.2 | `2.2-job-queue-and-cache` | Supervised one-at-a-time jobs, derived cache |
| 2.3 | `2.3-extract-blackbox-and-radio` | `extract`: decoded traces for every log |
| 2.4 | `2.4-status-and-doctor` | `status` and `doctor` for agents |
| 3.1 | `3.1-align-blackbox-to-radio` | Blackbox on the radio clock to 10 ms; packs |
| 3.2 | `3.2-align-video-to-blackbox` | Clips placed by gyro and camera motion, OSD as a check |
| 3.3 | `3.3-propose-placements` | `propose`: the second submission, as fpv facts files |
| 4.1 | `4.1-events` | Crashes, knocks, pulls, turtles, blocked arms |
| 4.2 | `4.2-propose-events-and-explain` | Events and flights proposed; `explain` |
| 5.1 | `5.1-serve` | The explorer in Go, parity with the Python one |
| 5.2 | `5.2-retire-the-python-explorer` | Python explorer gone |
| 6 | `6-quality-indices` | Per-second quality lanes |
| 7 | `7-audio-align-play-sim` | Zoom audio aligned and playing; motor sound sim |
| 8 | `8-battery-sag` | Sag and internal resistance per battery |

Rungs 6 to 8 are one card each until reached, then split. Stage 1 (ingest) stays in fpv as a skill: fpv card `fpv-ingest-skill`.
