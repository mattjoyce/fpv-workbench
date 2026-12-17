# Regional breakup replay, 2026-12-17

Regenerated on 2026-12-18 from delivered production PictureClip and Analyze over complete clips. Main is d7c019dc991498ee9b4ffad4a6819a9be89cfcdf, with picture version 1 and workbench-breakup-1. HEAD has picture version 3 and workbench-breakup-2. The frozen defaults use six MAD, a symmetric one-second-radius regional reference, incoming match strictly below 0.3 and RegionalMinFrames 1. Whole-frame paths retain incoming match below 0.1 and BreakupMinFrames 3. The Params SHA-256 is cd194dccc0d430730df2667a1bd31a72382afd73fa5da7651f7d494cfd942b25.

The regional path catches colour bands. Of 732 regional frames on 12-12, 730 are colour noise and 25 carry the tearing signature, with overlap. A tearing signature is not proof of visible light tearing. The regional path does not yet catch light tearing, which remains open work. About 12 candidates were tried on the same labelled seconds, so all 12-12 footage is training data, not held out.

The independent audit confirmed visible RF colour banding in 15 of 15 randomly sampled newly flagged unlabelled 12-12 seconds and 6 of 6 seconds with a single regional flag. This is supporting visual evidence on training footage, not an independent held-out accuracy estimate.

## 12 December complete clips

Counts are seconds whose state is breakup. Flagged frames count the union before the state bar. Shares divide by picture frames. Both versions analyze all six clips with their complete baselines.

| Clip | Main breakup seconds | HEAD breakup seconds | Main flagged frames | HEAD flagged frames | HEAD regional frames |
|---|---|---|---|---|---|
| VID00001.mov | 10 | 10 | 74 | 74 | 0 |
| VID00002.mov | 27 | 91 | 528 | 678 | 165 |
| VID00003.mov | 26 | 96 | 509 | 696 | 192 |
| VID00004.mov | 14 | 74 | 141 | 270 | 131 |
| VID00005.mov | 16 | 62 | 499 | 584 | 90 |
| VID00006.mov | 14 | 88 | 169 | 315 | 154 |

## Known misses

These five exceptions remain asserted in oracle_test.go. A resolved exception fails the test. Disputed labels are reported separately with no asserted state.

| Clip | Second | Label | Main state | HEAD state | HEAD flags | Reason |
|---|---|---|---|---|---|---|
| VID00002.mov | 77 | clean | breakup | breakup | 12/60 | Whole-frame texture ambiguity gives twelve snow flags on a clean label. |
| VID00002.mov | 244 | mixed | clean | clean | 0/60 | No corroborated regional flag. Whole-frame low-match signatures miss the isolated rainbow damage. |
| VID00004.mov | 178 | tearing | clean | clean | 0/60 | No corroborated regional flag. Whole-frame row jitter remains within 2.5 MAD with no excess-HF outlier. |
| VID00006.mov | 140 | mixed | clean | clean | 0/60 | No corroborated regional flag. Whole-frame match remains at or above 0.1 while damaged. |
| VID00006.mov | 287 | snow | clean | clean | 2/13 | Two whole-frame flags in thirteen picture frames remain below the three-frame bar. |

## Resolved exceptions and requested readings

The three resolved exceptions below are removed from the known-miss map. Their triggering regional frames measure colour noise. Their original tearing labels remain preserved, so these recoveries do not establish light-tearing detection. VID00006 s244 has no eye label.

| Clip | Second | Effective label | Main state | HEAD state | HEAD flags | HEAD regional | Colour loss | Colour noise |
|---|---|---|---|---|---|---|---|---|
| VID00002.mov | 100 | tearing | clean | breakup | 1/60 | 1/60 | 0.000000 | 0.016667 |
| VID00002.mov | 101 | mixed | breakup | breakup | 10/60 | 2/60 | 0.066667 | 0.050000 |
| VID00002.mov | 102 | tearing | breakup | breakup | 7/60 | 5/60 | 0.000000 | 0.083333 |
| VID00002.mov | 206 | tearing | clean | breakup | 1/60 | 1/60 | 0.000000 | 0.016667 |
| VID00004.mov | 21 | tearing | clean | breakup | 1/60 | 1/60 | 0.000000 | 0.016667 |
| VID00005.mov | 61 | mixed | clean | breakup | 1/60 | 1/60 | 0.000000 | 0.016667 |
| VID00006.mov | 244 | unlabelled | clean | breakup | 1/60 | 1/60 | 0.000000 | 0.016667 |

## Every originally clean labelled second

Original labels remain unchanged. Confirmed corrections and disputed observations are identified explicitly. The oracle asserts no state for disputed or borderline observations. One original clean-label false positive remains at VID00002 s77. None of the remaining undisputed, uncorrected clean labels becomes breakup.

| Clip | Second | Origin | Current interpretation | Main state | HEAD state | HEAD flags | HEAD regional |
|---|---|---|---|---|---|---|---|
| VID00002.mov | 77 | blind stills | clean | breakup | breakup | 12/60 | 0/60 |
| VID00002.mov | 103 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 141 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 147 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 153 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 245 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 246 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 247 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 248 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 249 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 250 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 251 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 252 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 253 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 254 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 255 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 256 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 257 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00002.mov | 262 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 50 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 61 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 62 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 63 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 64 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 72 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 113 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 144 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 166 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 168 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 217 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00003.mov | 277 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 3 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 26 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 185 | blind stills | clean | clean | clean | 0/56 | 0/56 |
| VID00004.mov | 206 | blind stills | mixed correction, claude | clean | breakup | 1/60 | 1/60 |
| VID00004.mov | 221 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 222 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 223 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 224 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 225 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 226 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 227 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 228 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 229 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 230 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 231 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 232 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 233 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 234 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 235 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 298 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 299 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00004.mov | 301 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00005.mov | 61 | blind stills | mixed correction, opus | clean | breakup | 1/60 | 1/60 |
| VID00005.mov | 87 | Claude eye check | mixed correction, opus | clean | breakup | 2/60 | 2/60 |
| VID00005.mov | 133 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00005.mov | 166 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00005.mov | 195 | blind stills | disputed, no asserted state | clean | breakup | 1/60 | 1/60 |
| VID00005.mov | 206 | blind stills | disputed, no asserted state | clean | breakup | 1/60 | 1/60 |
| VID00005.mov | 246 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 1 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 23 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 76 | Claude eye check | disputed, no asserted state | clean | breakup | 5/60 | 5/60 |
| VID00006.mov | 158 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 172 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 188 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 222 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 232 | blind stills | clean | clean | clean | 0/60 | 0/60 |
| VID00006.mov | 258 | Claude eye check | clean | clean | clean | 0/60 | 0/60 |

## Label change record

All changes are dated 2026-12-18 and attributed to sol. The original label and original note are retained in the JSON. Only independently confirmed damage has a correction.

| Clip | Second | Original | Delivered interpretation | Frame indices | Independent review | Visible evidence or uncertainty |
|---|---|---|---|---|---|---|
| VID00004.mov | 206 | clean | mixed correction, expected breakup | 12384 | claude | Visible horizontal colour banding in the frame at 206.4 s, confirmed by claude. |
| VID00005.mov | 61 | clean | mixed correction, expected breakup | 3664 | opus | Visible RF colour bands in frame 3664, confirmed by opus. |
| VID00005.mov | 87 | clean | mixed correction, expected breakup | 5272 | opus | Visible RF colour bands in frame 5272, confirmed by opus. |
| VID00005.mov | 195 | clean | disputed, no asserted state | 11711,11714,11716 | unconfirmed | Sol reported colour bands in these stills. Independent confirmation is absent. The original clean label is preserved, with no asserted state. |
| VID00005.mov | 206 | clean | disputed, no asserted state | 12419 | opus found unclear | Opus found the orange patch unclear. The original clean label is preserved, with no asserted state. |
| VID00006.mov | 76 | clean | disputed, no asserted state | 4572,4573,4603,4604,4615 | unconfirmed | Sol reported colour bands in these stills. Independent confirmation is absent. The original clean label is preserved, with no asserted state. |

Still paths and contact sheets for each observation remain in labels-2026-12-12.json. No new images were inspected for this completion pass.

## 17 December held-out complete clips

The ThinkPad ran a locally built temporary binary under /tmp with -buildvcs=false and --config ~/.config/fpv-workbench/config.yaml. Extraction processed one clip at a time and wrote only the workbench cache. The installed binary and service were unchanged. Main reads its verified version 1 cache. HEAD reads its newly extracted version 3 cache. Counts do not measure accuracy until an independent reviewer examines the sample below.

| Clip | Main breakup seconds | HEAD breakup seconds | Main flagged frames | HEAD flagged frames | HEAD regional frames |
|---|---|---|---|---|---|
| VID00012.mov | 32 | 99 | 467 | 617 | 155 |
| VID00013.mov | 8 | 70 | 69 | 179 | 110 |
| VID00014.mov | 30 | 96 | 489 | 657 | 173 |
| VID00015.mov | 9 | 74 | 47 | 179 | 132 |
| VID00016.mov | 0 | 1 | 0 | 1 | 1 |

## Independent 20-second check list

Seed is 20261218 using Python random.Random and sample without replacement from sorted clip/second pools. The newly flagged pool contains 261 seconds that are clean on main, breakup on HEAD and have regional evidence. The unflagged pool contains 758 fully measured, full seconds that are clean on HEAD with zero union flags. Draw ten from each pool in that order. For a newly flagged second, inspect its earliest regional flag. For an unflagged second, inspect a uniformly selected frame in that second after its pool draw. Frame numbers are zero based at 60/1 fps and name the frame to inspect, not a previously viewed still.

**Unreviewed.** Sol has not looked at these seconds or frames. A separate reviewer must judge visible damage without treating the algorithm category as ground truth. There are no image files or visual judgments for this held-out list.

| Sample category | Clip | Second | Frame to inspect | Frame time in seconds |
|---|---|---|---|---|
| newly flagged | VID00015.mov | 35 | 2116 | 35.266667 |
| newly flagged | VID00012.mov | 63 | 3791 | 63.183333 |
| newly flagged | VID00014.mov | 65 | 3900 | 65.0 |
| newly flagged | VID00014.mov | 73 | 4391 | 73.183333 |
| newly flagged | VID00012.mov | 106 | 6378 | 106.3 |
| newly flagged | VID00014.mov | 89 | 5359 | 89.316667 |
| newly flagged | VID00015.mov | 121 | 7269 | 121.15 |
| newly flagged | VID00015.mov | 164 | 9842 | 164.033333 |
| newly flagged | VID00013.mov | 72 | 4324 | 72.066667 |
| newly flagged | VID00014.mov | 41 | 2462 | 41.033333 |
| unflagged | VID00013.mov | 301 | 18116 | 301.933333 |
| unflagged | VID00014.mov | 182 | 10939 | 182.316667 |
| unflagged | VID00014.mov | 23 | 1405 | 23.416667 |
| unflagged | VID00013.mov | 31 | 1876 | 31.266667 |
| unflagged | VID00014.mov | 248 | 14909 | 248.483333 |
| unflagged | VID00012.mov | 18 | 1129 | 18.816667 |
| unflagged | VID00012.mov | 221 | 13311 | 221.85 |
| unflagged | VID00013.mov | 163 | 9817 | 163.616667 |
| unflagged | VID00013.mov | 178 | 10700 | 178.333333 |
| unflagged | VID00013.mov | 3 | 193 | 3.216667 |

## Reproduction and provenance

The committed oraclecache helper verifies source and output digests before reading traces. The contextual fixture retains neighbouring seconds, and regeneration asserts exact equality of each target Second against complete-clip analysis. It does not re-estimate baselines from selected labels. The 12-12 source cache is /Users/mattjoyce/labels-1212/regional-chroma-excess-cache for HEAD and /Users/mattjoyce/labels-1212/cache for main. The held-out cache is ~/.cache/fpv-workbench on the ThinkPad.

Run the following from the relevant source checkout, replacing CATALOG, OUTPUT and FLAGS with the appropriate paths. Main uses its own helper and version 1 input. HEAD uses its own helper and version 3 input. The held-out index contains only camera-motion and picture-stats entries for the five clips, with evidence SHA-256 and verified cache_entry paths.

```sh
go test -tags oraclecache ./internal/quality -run '^TestReplayCache$' -args \
  -oracle-cache=CATALOG -oracle-output=OUTPUT -oracle-flags=FLAGS
```

The main helper has no oracle-flags option. Omit it for main. To regenerate the 12-12 fixture and baseline Params, add -oracle-regenerate only in the HEAD checkout. Do not use it on 17 December. The list above uses measured output only, without opening media.

Raw replay JSON SHA-256 values follow. Main uses production CLI quality for 17 December and the committed full-cache helper for 12 December. HEAD uses the full-cache helper for both. The 17 December helper results were compared exactly with CLI quality after normalizing evidence paths to basenames.

| Replay | SHA-256 |
|---|---|
| fpv63b-12-main.json | 224b649e10b9283be8c238c1db85434817f9cde126a867be09d57a6bdc9a9b7b |
| fpv63b-12-head.json | fe38e35a709bc0c5229de46ba913763b6cdafa89ae5b237bd0ba5ea97d2269b0 |
| fpv63b-17-main.json | 11f5a409114772dd1caebdc572cd290b2ffa1832a7f89320141de7f4d7cbbff4 |
| fpv63b-17-head.json | a3cd047ab8e07daa2030d507f07cd98934522e109a132c0c4ac65b89f02683fb |

Summary method workbench-breakup-2 and algorithm picture-signatures-2 create new vq identities relative to main. Existing method facts remain standing. No supersedes and no submission to Anam were performed.
