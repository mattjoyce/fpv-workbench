# Regional breakup replay, 2026-12-17

Before is fdb7f68 with picture version 1 and the original complete local cache. After uses picture version 3, a temporal chroma burst with six-MAD regional corroboration and temporal chroma burst, a one-second-radius local reference and a one-frame regional bar with incoming match below 0.3. Whole-frame signatures and their three-frame bar are unchanged. Both replays use production PictureClip and Analyze with all six full clips. No baseline is estimated from selected labels.

The temporary ThinkPad binary rebuilt picture traces one clip at a time using the configured workbench cache. The installed binary and service were not changed. The regional fixture includes one neighbouring second on each side, and regeneration compares every target Second with its complete-clip result exactly.

## Known readings

Breakup is a share of picture frames. Counts show flagged picture frames, excluding receiver no-picture. VID00002 s244 is the asserted oracle miss. VID00006 s244 is included separately because the request also names it, but it has no eye label.

| Clip | Second | Label | Before state | Before breakup | After state | After breakup | After regional | After flags |
|---|---:|---|---|---:|---|---:|---:|---:|
| VID00002.mov | 77 | clean | breakup | 0.200000 | breakup | 0.200000 | 0.000000 | 12/60 |
| VID00002.mov | 100 | tearing | clean | 0.000000 | breakup | 0.016667 | 0.016667 | 1/60 |
| VID00002.mov | 101 | mixed | breakup | 0.133333 | breakup | 0.166667 | 0.033333 | 10/60 |
| VID00002.mov | 102 | tearing | breakup | 0.050000 | breakup | 0.116667 | 0.083333 | 7/60 |
| VID00002.mov | 206 | tearing | clean | 0.000000 | breakup | 0.016667 | 0.016667 | 1/60 |
| VID00002.mov | 244 | mixed | clean | 0.000000 | clean | 0.000000 | 0.000000 | 0/60 |
| VID00004.mov | 21 | tearing | clean | 0.000000 | breakup | 0.016667 | 0.016667 | 1/60 |
| VID00004.mov | 178 | tearing | clean | 0.000000 | clean | 0.000000 | 0.000000 | 0/60 |
| VID00005.mov | 61 | clean | clean | 0.000000 | breakup | 0.016667 | 0.016667 | 1/60 |
| VID00006.mov | 140 | mixed | clean | 0.000000 | clean | 0.000000 | 0.000000 | 0/60 |
| VID00006.mov | 244 | unlabelled | clean | 0.000000 | breakup | 0.016667 | 0.016667 | 1/60 |
| VID00006.mov | 287 | snow | clean | 0.153846 | clean | 0.153846 | 0.000000 | 2/13 |

## Whole clips

Counts are seconds whose state is breakup. Frames count the damage union before the state bar, so isolated flags can appear inside clean seconds.

| Clip | Before breakup seconds | After breakup seconds | Before flagged frames | After flagged frames |
|---|---:|---:|---:|---:|
| VID00001.mov | 10 | 10 | 74 | 74 |
| VID00002.mov | 27 | 91 | 528 | 678 |
| VID00003.mov | 26 | 96 | 509 | 696 |
| VID00004.mov | 14 | 74 | 141 | 270 |
| VID00005.mov | 16 | 62 | 499 | 584 |
| VID00006.mov | 14 | 88 | 169 | 315 |

## Every clean labelled second

The table includes all blind-still and Claude eye-check clean labels. A new flag means a newly flagged frame, even when the second remains clean. A new false positive means a clean label whose state changes from clean to breakup.

| Clip | Second | Origin | Before state | Before breakup | After state | After breakup | After regional |
|---|---:|---|---|---:|---|---:|---:|
| VID00002.mov | 77 | blind stills | breakup | 0.200000 | breakup | 0.200000 | 0.000000 |
| VID00002.mov | 103 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 141 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 147 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 153 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 245 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 246 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 247 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 248 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 249 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 250 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 251 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 252 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 253 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 254 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 255 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 256 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 257 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00002.mov | 262 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 50 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 61 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 62 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 63 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 64 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 72 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 113 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 144 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 166 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 168 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 217 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00003.mov | 277 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 3 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 26 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 185 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 206 | blind stills | clean | 0.000000 | breakup | 0.016667 | 0.016667 |
| VID00004.mov | 221 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 222 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 223 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 224 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 225 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 226 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 227 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 228 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 229 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 230 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 231 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 232 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 233 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 234 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 235 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 298 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 299 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00004.mov | 301 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00005.mov | 61 | blind stills | clean | 0.000000 | breakup | 0.016667 | 0.016667 |
| VID00005.mov | 87 | Claude eye check | clean | 0.000000 | breakup | 0.033333 | 0.033333 |
| VID00005.mov | 133 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00005.mov | 166 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00005.mov | 195 | blind stills | clean | 0.000000 | breakup | 0.016667 | 0.016667 |
| VID00005.mov | 206 | blind stills | clean | 0.000000 | breakup | 0.016667 | 0.016667 |
| VID00005.mov | 246 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 1 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 23 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 76 | Claude eye check | clean | 0.000000 | breakup | 0.083333 | 0.083333 |
| VID00006.mov | 158 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 172 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 188 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 222 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 232 | blind stills | clean | 0.000000 | clean | 0.000000 | 0.000000 |
| VID00006.mov | 258 | Claude eye check | clean | 0.000000 | clean | 0.000000 | 0.000000 |

New clean-label false positives are VID00004.mov s206, VID00005.mov s61, VID00005.mov s87, VID00005.mov s195, VID00005.mov s206, VID00006.mov s76.

New or increased flags on clean labels are VID00004.mov s206 from 0/60 to 1/60; VID00005.mov s61 from 0/60 to 1/60; VID00005.mov s87 from 0/60 to 2/60; VID00005.mov s195 from 0/60 to 1/60; VID00005.mov s206 from 0/60 to 1/60; VID00006.mov s76 from 0/60 to 5/60.

The existing blind-still clean exception at VID00002 s77 remains a false positive. Its whole-frame excess HF and low incoming match remain ambiguous with scene texture. The 44 Claude eye-check clean seconds are reported separately from these 25 original blind-still clean seconds. Borderline labels remain unasserted.

## Choices and limits

The regional band layout uses [48,330), excluding the lower OSD without pretending to mask the central STATS screen. The temporal burst subtracts co-located luminance motion and uses full-width row medians in the maximum-chroma-HF window, then subtracts the median across all rows. Equal-HF ties choose the greater burst. Local references protect sustained overlays, but can also suppress damage that persists through most of their window. Six MAD, the one-second radius, relaxed 0.3 match gate and one-frame confirmation are shared Params, with no file or second cases. The old whole-frame measures retain [70,330). Raw measures remain independent of thresholds, motion and placement. Regional corroboration relaxes the incoming match gate from 0.1 to 0.3, allowing lighter damage while excluding strong stable matches. One supported regional flag crosses the state bar. Missing incoming match leaves regional damage unmeasured.

Summary method workbench-breakup-2 and algorithm picture-signatures-2 create new vq identities. Existing method facts remain standing and no supersedes or submission is performed.

The independent-maxima candidate was frozen before replaying VID00005 and VID00006 and failed with eight new clean false positives. The final temporal burst measure is a design correction after that full replay. Earlier labels were also already inspected during rung 6.3. This exercise provides regression evidence, without a new independent validation claim.
