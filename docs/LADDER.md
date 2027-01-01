# fpv-workbench ladder

**Goal.** A Go workbench, in its own repository, for exploring flying sessions: one binary that serves the explorer (video, events, telemetry, quality lanes, audio, spans and references), reading facts from Anam and evidence from the fpv data folder, plus the analysis that turns raw device files into what the explorer shows. The fpv folder stays the data and the memory; the workbench holds code only.

**Rungs** are the stable steps. Each one leaves the workbench working and committed. Fractional rungs insert (1.25 between 1.2 and 1.3). One card per rung; `blocked_by` names card files.

**Review.** Hickey x Armstrong is the project's primary luminary pair (Matt, 2026-12-12) and the standing lens. Each rung that adds design opens with the Before questions (what is data and what is process, where does state live, what is complected) and each rung that adds code closes with the After pass. The go-quality gate must pass before a rung is done. Tests that need Matt's flight data run when the config names a reachable data root and skip otherwise, so CI stays green without the NAS; a rung whose tests use that data is done only after they pass on a machine that has it (rung 1.4, L2).

## Where state lives

One table, in `ARCHITECTURE.md` under "Where state lives" (rung 1.4 merged the two copies). Nothing in the workbench is the only copy of anything.

## Rungs

The shape is in `ARCHITECTURE.md`: stages 2 to 4 are `workbench` commands invoked by Claude in fpv (or any AI) against the session folder and Anam; stage 5 is `workbench serve`, the explorer.

| Rung | Card | What stands at the end of it |
|---|---|---|
| 1.1 | `1.1-create-the-repository` | Go module, GitHub primary (public, `main`), NAS and ThinkPad clones |
| 1.2 | `1.2-quality-gate-and-ci` | go-quality gate local and in CI, pre-push hook, JS lint |
| 1.3 | `1.3-config-and-data-contract` | One config: data root, Anam, cache, address |
| 1.4 | `1.4-design-review-before-code` | Hickey x Armstrong Before pass on ARCHITECTURE and the ladder |
| 1.5 | `1.5-move-tooling-out-of-fpv` | Explorer and tool scripts copied in as reference with provenance; each leaves fpv at the rung that ports it |
| 1.6 | `1.6-board-and-standards` | Board in kanban-cards, CLAUDE.md, standards |
| 2.1 | `2.1-session-and-evidence-model` | Session folder, evidence, session file and Anam as values |
| 2.15 | `2.15-anam-reader` | The live Anam reader, a snapshot with its W, typed errors |
| 2.2 | `2.2-job-queue-and-cache` | Supervised one-at-a-time jobs, derived cache |
| 2.3 | `2.3-extract-blackbox-and-radio` | `extract`: decoded traces for every log |
| 2.4 | `2.4-status-and-doctor` | `status` and `doctor` for agents |
| 3.1 | `3.1-align-blackbox-to-radio` | Blackbox on the radio clock to 10 ms; packs |
| 3.1b | `3.1b-throttle-fit-through-the-curve` | The throttle fit takes the radio stick through the curve each log's header states |
| 3.2 | `3.2-align-video-to-blackbox` | Clips placed by gyro and camera motion, OSD as a check |
| 3.2b | `3.2b-one-start-per-clip` | A clip gets one start; fits over a still picture or at another start are refused, and near fits at the same start join |
| 3.3 | `3.3-propose-placements` | `propose`: the second submission, as fpv facts files |
| 3.4 | `3.4-submit-12-12` | 12-12 sent to Anam after Matt's clip check; clip placements as `analysis.placement` v2 |
| 4.1 | `4.1-events` | Crashes, knocks, pulls, turtles, blocked arms |
| 4.2 | `4.2-propose-events-and-explain` | Events and flights proposed; `explain` |
| 4.3 | `4.3-harden-records` | Records proposal and submitter hardened after the 4.2 audit |
| 5.1 | `5.1-serve` | The explorer in Go, today's page and API shapes unchanged, parity with the Python one |
| 5.2 | `5.2-retire-the-python-explorer` | Python explorer gone |
| 5.3 | `5.3-stick-overlay` | Two Mode 2 stick gimbals over the video, from the blackbox, with a toggle |
| 5.3b | `5.3b-stick-through-the-curve` | The stick overlay shows the throttle where the pilot's thumb was, by undoing the curve each log's header states |
| 5.4 | `5.4-remux-prefill` | `workbench remux`: the explorer's remuxed clips made ahead into the cache, by a shared per-clip job seam |
| 5.5 | `5.5-video-size` | The explorer's video box fits the window by default and can be resized by hand, the size remembered |
| 5.6 | `5.6-arm-events-and-stick-drag` | The explorer shows arm and disarm as events made from the blackbox logs, and the stick pair can be dragged, its place remembered |
| 5.7 | `5.7-graph-overlay` | Readout graphs dragged onto the video, sized, and placed over OSD elements |
| 5.8 | `5.8-flight-time` | A moment is shown, and copied, as pack and flight time, counted as the goggle timer counts it |
| 4.4 | `4.4-arm-disarm-flip-events` | `events` gives arm, disarm and turtle flip as their own kinds, proposable once Anam's definition names them |
| 6 | `6-quality-indices` | Per-second quality lanes |
| 6.2b | `6.2b-frame-pass-across-cores` | The full-size frame pass uses more than one core |
| 6.6 | `6.6-stick-use-histograms` | Stick use per pack |
| 6.5a | `6.5a-cleaner-in` | The cleaner and grader under `internal/clean` and `internal/grade`, with `workbench clean` |
| 6.5b | `6.5b-clean-profiles-and-viewer` | Cleaner profiles, cached session-aware `workbench clean` and explorer version dropdown |
| 6.5 | `6.5-clean-and-grade-video` | fpv's video cleaner and colour grader brought in as cached jobs, played by `serve` |
| 7 | `7-audio-align-play-sim` | Zoom audio aligned and playing; motor sound sim |
| 7.1 | `7.1-sound-align` | Each Zoom WAV placed on the radio clock by the motor tone predicted from eRPM, the recorder's own clock reported against it |
| 7.2 | `7.2-zoom-sound-play` | The explorer plays the Zoom recording, as a cached stereo mix, in step with the video |
| 7.3 | `7.3-motor-sound-sim` | The trainer's four-motor sound engine folded into the explorer, driven by the blackbox eRPM and playing in step with the video and timeline, labelled as a simulation |
| 8 | `8-battery-sag` | Sag and internal resistance per battery |
| 9 | `9-run-on-unraid` | The workbench in Docker on Unraid, next to the disks, with the viewer and an HTTP command channel |

Rungs 6 to 8 are one card each until reached, then split. Stage 1 (ingest) stays in fpv as a skill: fpv card `fpv-ingest-skill`.
