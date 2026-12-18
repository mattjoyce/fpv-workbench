# Read-only validation

- 2026-12-18 [sol] Baseline is 2ae5075. Built baseline and changed Linux binaries to `/tmp` with `GOOS=linux GOARCH=amd64 go build -buildvcs=false`. All ThinkPad invocations used `--config ~/.config/fpv-workbench/config.yaml`. Ran `events` and `propose --dry-run --out /tmp/41b-before/proposals` or `/tmp/41b-after/proposals` for each session. Reports stay in `/tmp/41b-before` and `/tmp/41b-after` on the ThinkPad. Dry-run writes no proposal files. Nothing in `/mnt/Projects/fpv`, the installed binary, or the serve service was changed. No Anam POST was made and neither `.env` nor `~/.config/secrets` was read.
- 2026-12-18 [sol] Both comparisons read Anam W 778. Event source file, log number and offset form the comparison key. Compared kind, title and the complete values object for all 131 detector events, including classes without an Anam kind. Exactly two change and 129 do not. Class and severity also change on those same two, with no additions or removals. Every proposed event matches an existing Anam id, with no minted or held event in these runs.

| Session | Detector events | Proposed events | Changed kind, title or values |
| --- | --- | --- | --- |
| 2026-12-12-peace-park | 45 | 39 | 0 |
| 2026-12-17-peace-park | 38 | 32 | 1 |
| 2026-12-17-wentworth-common | 48 | 44 | 1 |

Both changed events keep Anam kind `crash`, as the established table maps a knock to crash with minor severity. The detector class changes from `knock` to `crash`, severity from `minor` to `major`, and title from `knock, flew on` to `crash, ended upside down`. Both records propose as `supersede` under the existing id. No second event is minted.

| Existing id | Evidence | Complete values before | Values after | Video review |
| --- | --- | --- | --- | --- |
| `event:2026-12-17-5d683b966dd7-43786` | Wentworth pack 2, `btfl_002.bbl`, log 1, offset 43.786 s, local 19:20:25.446 | `jolts=1, jolt_g=[14.3], peak_g=14.3, width_ms=20, throttle=1205, last_jolt_s=43.786` | All prior values plus `ended_s=10.4, end=inverted, rest={start_s=45.788, duration_s=8.371, z_min_g=-1.044, z_max_g=-0.863, throttle_max=1000, gyro_max_dps=30.2}` | No recording covers this instant in the current placements. No video check claimed. |
| `event:2026-12-17-91e4c27b5f73-10945` | Peace Park, `btfl_009.bbl`, log 1, offset 10.945 s | `jolts=1, jolt_g=[10.4], peak_g=10.4, width_ms=10, throttle=1003, last_jolt_s=10.945` | All prior values plus `ended_s=5.2, end=inverted, rest={start_s=12.947, duration_s=3.161, z_min_g=-0.978, z_max_g=-0.935, throttle_max=1000, gyro_max_dps=20.2}` | `flights/2026-12-17-peace-park/evidence/video/VID00015.mov` at 211.297 s, radio-clock mapping with 43 ms uncertainty. Eye-checked sampled frames from 209.0 to 216.5 s using the Video Understanding plugin. |

The Peace Park frames show an approach to the play structure, a sharp rotation toward the ground at about 211 s, a tumble and an inverted view on the ground by 212 s. The view stays inverted through 216.0 s. Disarm statistics appear at 216.5 s. This supports a crash rather than continued flight or an upright landing. The video check used a ten-second 854-pixel wide, 8 fps, silent copy made in `/tmp`, one clip only, and inspected frames at 2 fps. No audio check is claimed.

Records keep the existing `jolts`, `peak_g` and `width_ms`, and add `ended_s`, `rest_start_s`, `rest_s`, `rest_z_min_g`, `rest_z_max_g`, `rest_throttle_max` and `rest_gyro_max_dps` with the numbers above. Records already omit `jolt_g`, peak `throttle`, `last_jolt_s` and textual attitude. Those detector fields are not newly removed. Both record details replace the flying-on assertion with the zero-throttle rest duration. Their notes name detector method v2 and retain inferred status. This code does not mark a record video-confirmed because the detector itself did not inspect video.

## Open choices

The draft Done when remains unticked for Matt. The new physical inference deliberately requires non-upright rest, preserving upright landings. Upright crash versus upright landing is not resolved by this rung. The two-second settling interval, quarter-second window and exact raw zero-throttle value of 1000 are explicit review choices. The cached log provides a clean end, but no switch-disarm reason, so the detector does not assert reason 4. General automatic reclassification of human-judged or differently sourced events remains outside the narrow v1-default refresh.

## Verification

- 2026-12-18 [sol] The guarded archive of fd87db6 passed `~/Projects/go-quality/check.sh .` with exit 0 at `/Users/mattjoyce/tmp-gate-41b-29143`. Format, vet, lint, vulnerability checking and the full race and shuffle suite passed. The supply-chain step reported skipped because BUMBLEBEE_CATALOG is not set. A second guarded gate is run on the final commit before push, with its result reported in the PR.
- 2026-12-18 [sol] The compiled Linux test binaries passed on the ThinkPad with FPV_WORKBENCH_CONFIG naming the required machine config. `TestThe1212EventsAreTheOnesOnAnam` passed without skipping. `TestLiveRecordsOf1212AreTheEventsAndFlightsOnAnam` passed with five flights and 39 events unchanged. `TestLiveLateDisarmCrashKeepsTheExistingId` passed for both 17 December corrections. Its first live run exposed a test-only decoding mistake because wire.Num has no JSON unmarshal operation. The test now reads just the string fields it checks. Both real correction subtests passed after that fix.
- 2026-12-18 [sol] Diff review found only code, synthetic regressions, the card, architecture and review notes. No credentials, tokens, raw device files, GPS, machine config or private paths to secrets were added. The two clip and log references above are evidence links and derived measurements permitted by the project.
