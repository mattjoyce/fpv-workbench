# 12-12 oracle replay

`labels-2026-12-12.json` is the blind visual oracle. Its note defines full static
as receiver no-picture. Its four stills sample a second and do not label every
frame. The compact fixture retains every measured frame in each labelled
second, including partial final seconds, rather than only those four stills.

`labelled-frames-2026-12-12.traces.gz` uses the repository's `internal/traces`
format and reader. Each log is one labelled second, with its source file and
second in `info`. Original picture columns, integer precision and clip clocks
are preserved. `incoming_match` is camera-motion `quality` at three decimals,
assigned from pair i-1 to i to picture frame i. This retains the incoming match
for the first frame of a selected second. Missing remains Missing.

The source was the read-only local cache at
`/Users/mattjoyce/labels-1212/cache`, resolved through `index.json` and read with
`traces.Read`. The fixture is about 106 KiB. No source media was decoded.

`labelled-baselines-2026-12-12.json` stores source SHA-256 and full-clip baseline
summaries from `quality.Analyze` with the recorded Params. All six cached clips
were replayed. Each labelled clip used its own baseline, with static excluded.
These summaries avoid recomputing baselines from a sample deliberately enriched
for extreme saturation, sharpness and match. The regression test pins Params to
the summaries. It exercises the real adapter, signatures and second aggregation
with those summaries. Synthetic tests separately verify baseline estimation,
static exclusion and session fallback. It is not a full-clip baseline replay.

Thresholds were chosen using VID00002, VID00003 and VID00004 only. The candidate
was frozen before grading VID00005 and VID00006 labels. The held-out results
were recorded once and did not cause another tuning pass. All six remaining
misses are named and asserted in `oracle_test.go`, with reasons. An unexpected
failure or a resolved exception fails the test. The original picture measures
and `picture.Version` are unchanged. Thin coloured bands need a regional measure
to distinguish them reliably from scenery and OSD with this small oracle.
