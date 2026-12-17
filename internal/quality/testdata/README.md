# 12-12 oracle replay

`labels-2026-12-12.json` is the blind visual oracle. Its note defines full static
as receiver no-picture. Its four stills sample a second and do not label every
frame. Follow-up observations live under eye_checked_by_claude, with their
sampling times recorded separately. The compact fixture retains every measured
frame in each labelled second, including partial final seconds. The fixture
covers 114 seconds. A mixed observation can specify expected_state when the
three-frame state bar intentionally leaves it clean. Borderline observations
are replayed and logged without asserting a state or counting them as clean
or damage ground truth.

`labelled-frames-2026-12-12.traces.gz` uses the repository's `internal/traces`
format and reader. Each log is one labelled second, with its source file and
second in `info`. Original picture columns, integer precision and clip clocks
are preserved. `incoming_match` is camera-motion `quality` at three decimals,
assigned from pair i-1 to i to picture frame i. This retains the incoming match
for the first frame of a selected second. Missing remains Missing.

The source was the read-only local cache at
`/Users/mattjoyce/labels-1212/cache`, resolved through `index.json` and read with
`traces.Read`. The fixture is about 195 KiB. No source media was decoded.

`labelled-baselines-2026-12-12.json` stores source SHA-256 and full-clip baseline
summaries from `quality.Analyze` with the recorded Params. All six cached clips
were replayed. Each labelled clip used its own baseline, with static excluded.
These summaries avoid recomputing baselines from a sample deliberately enriched
for extreme saturation, sharpness and match. The regression test pins Params to
the summaries. It exercises the real adapter, signatures and second aggregation
with those summaries. Synthetic tests separately verify baseline estimation,
static exclusion and session fallback. It is not a full-clip baseline replay.

Thresholds were chosen using VID00002, VID00003 and VID00004 only. The candidate
was frozen before grading VID00005 and VID00006 labels. The original held-out results
were recorded once and did not cause another tuning pass. The review replay
re-grades those same clips without further threshold tuning. All eight current
misses are named and asserted in `oracle_test.go`, with reasons. An unexpected
failure or a resolved exception fails the test. The original picture measures
and `picture.Version` are unchanged. Thin coloured bands need a regional measure
to distinguish them reliably from scenery and OSD with this small oracle.
The low-match gate also hides damage when incoming match stays at or above
match_max, before the three-frame state bar is considered.

## Reproduce from full caches

The helper is excluded from the normal suite by the `oraclecache` build tag.
From the repository root, run this read-only replay to write complete results
and print clip and suspicious-second medians.

```sh
go test -v -tags oraclecache ./internal/quality -run '^TestReplayCache$' -args \
  -oracle-cache=/Users/mattjoyce/labels-1212/cache \
  -oracle-output=/tmp/rung63-replay.json
```

Add `-oracle-regenerate` to replace both labelled-frames and labelled-baselines
in this directory. It verifies each source manifest digest and source hash,
reads the full clips through PictureClip and Analyze, and selects all sampled
labels plus every second in eye_checked_by_claude. It keeps the incoming match
from the original preceding frame, including at selected-second boundaries.
The input directory and source media remain read only. The output fixture is
about 195 KiB. Run `go test ./internal/quality` after regeneration.

For the before replay, archive c1e771a into a fresh directory and copy the
current oracle_cache_test.go helper there before running the same command
without -oracle-regenerate. The helper uses that revision's production Params,
PictureClip and Analyze, so it does not emulate the old classifier.

Review measurements, confusion and honest known misses are recorded in
[review-2026-12-17.md](review-2026-12-17.md). The current test includes all 49
Claude eye-checked seconds. The original held-out set was inspected during
this requested re-grade, so future tuning should obtain new held-out labels.
