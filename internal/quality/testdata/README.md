# 12-12 oracle replay

`labels-2026-12-12.json` is the blind visual oracle. Its note defines full static
as receiver no-picture. Its four stills sample a second and do not label every
frame. Follow-up observations live under eye_checked_by_claude, with their
sampling times recorded separately. The compact fixture retains every measured
frame in each labelled second, including partial final seconds. The fixture
covers 114 seconds. A mixed observation can specify expected_state when the
three-frame state bar intentionally leaves it clean. Borderline and disputed observations
are replayed and logged without asserting a state or counting them as clean
or damage ground truth.

`labelled-frames-2026-12-12.traces.gz` uses the repository's `internal/traces`
format and reader. Each log carries a labelled second plus one second of context on each side, with its source file and
second in `info`. Original picture columns, integer precision and clip clocks
are preserved. `incoming_match` is camera-motion `quality` at three decimals,
assigned from pair i-1 to i to picture frame i. This retains the incoming match
for the first frame of a selected second. Missing remains Missing.

The source is the read-only local cache at
`/Users/mattjoyce/labels-1212/regional-chroma-excess-cache`, resolved through `index.json` and read with
`traces.Read`. The original version 1 fixture was about 195 KiB. The delivered version 3 fixture was regenerated from verified complete picture caches decoded on the ThinkPad. Experimental version 2 caches are rejected.

`labelled-baselines-2026-12-12.json` stores source SHA-256 and full-clip baseline
summaries from `quality.Analyze` with the recorded Params. All six cached clips
were replayed. Each labelled clip used its own baseline, with static excluded.
These summaries avoid recomputing baselines from a sample deliberately enriched
for extreme saturation, sharpness and match. The regression test pins Params to
the summaries. It exercises the real adapter, signatures and second aggregation
with those summaries. Synthetic tests separately verify baseline estimation,
static exclusion and session fallback. It is not a full-clip baseline replay.

The original rung 6.3 thresholds were chosen using VID00002, VID00003 and
VID00004 only. That candidate
was frozen before grading VID00005 and VID00006 labels. The original held-out results
were recorded once and did not cause another tuning pass. The review replay
re-grades those same clips without further threshold tuning. Remaining current
misses are named and asserted in `oracle_test.go`, with reasons. An unexpected
failure or a resolved exception fails the test.

Picture version 3 adds two band maxima and temporal chroma_burst. Its cells subtract luma motion before row medians. The largest row median
in the maximum-chroma-HF window subtracts the median across all rows. Equal-HF
ties choose the larger local burst. This rejects minority text and broad
colour shifts while preserving local hue change beyond scene luminance motion. The burst must exceed the larger clip and symmetric one-second-radius
median and MAD by strictly more than 6 MAD, together with either band row
jitter or band chroma HF above 6 MAD. One corroborated regional frame crosses
the state bar with measured incoming match strictly below 0.3. The original
whole-frame paths retain their thresholds and three-frame bar. All policy
thresholds are Params, and summaries use workbench-breakup-2.

Spatial candidates, directional excess and independent extrema were rejected
on the reused labels. The temporal measure is a design correction after those
replays. About 12 candidates used these same labelled seconds. All 12-12 footage is regional training data, not held out. The regional path catches colour bands, with 730 of 732 regional frames classified as colour noise. It does not yet catch light tearing, which remains open work. The 17 December footage is a separate held-out measurement with an unviewed fixed-seed review list, recorded in the regional review. No threshold names a file
or second. See [the regional review](regional-review-2026-12-17.md) for all clean
and known-miss readings. The first chroma burst is Missing rather than zero.
Regional measured-frame coverage requires both burst and incoming match.

`target_bin` identifies the labelled bin in each contextual log. Incoming match
is retained for every context frame. The regeneration helper checks that each
compact target Second exactly equals its full-clip production replay, including
local references, denominator, state and signature shares. Context is excluded
from oracle grading. Full-clip baseline summaries still provide the clip floor.

## Reproduce from full caches

The helper is excluded from the normal suite by the `oraclecache` build tag.
From the repository root, run this read-only replay to write complete results
and print clip and suspicious-second medians.

```sh
go test -v -tags oraclecache ./internal/quality -run '^TestReplayCache$' -args \
  -oracle-cache=/Users/mattjoyce/labels-1212/regional-chroma-excess-cache \
  -oracle-output=/tmp/rung63-replay.json
```

Add `-oracle-regenerate` to replace both labelled-frames and labelled-baselines
in this directory. It verifies each source manifest digest and source hash,
reads the full clips through PictureClip and Analyze, and selects all sampled
labels plus every second in eye_checked_by_claude. It keeps the incoming match
from the original preceding frame, including at selected-second boundaries.
The input directory and source media remain read only. The input picture manifests must match the current picture version. Run `go test ./internal/quality` after regeneration.

For the regional before replay, archive fdb7f68 into a fresh directory and run
that revision's committed oraclecache helper against
`/Users/mattjoyce/labels-1212/cache`, without -oracle-regenerate. That uses the
old production Params, PictureClip and Analyze, rather than emulating them.
The regional after replay uses the current helper and regional-chroma-excess-cache above.

Review measurements, confusion and honest known misses are recorded in
[review-2026-12-17.md](review-2026-12-17.md). The current test includes all 49
Claude eye-checked seconds. The original held-out set was inspected during
this requested re-grade, so future tuning should obtain new held-out labels.

Use `-oracle-frames=/tmp/regional-frames.json` to export the adapted full-clip
measures for investigation. This output is diagnostic data and is not committed.

Confirmed corrections retain the original clean label and note. Each records the visible frame, sol as corrector, claude or opus as confirmer and the date. VID00004 s206 and VID00005 s61 and s87 are confirmed corrections. VID00005 s195 and s206 and VID00006 s76 preserve their original clean labels with disputed observations and no asserted state. They are not counted as clean or damaged ground truth.
