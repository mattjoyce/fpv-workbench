# Rung 6 design: quality indices (2026-12-17)

Read-only pass. Rung 5.2 merged while I read, so line references are to `main` at 2e57bab and to fpv as it stands today.

## 1. Hickey and Armstrong, before

**Values, facts and cache**
- Per-frame picture measures are a value, a function of the clip's bytes, the measure version and the ffmpeg build. They are derived cache, already a row in the state table (`docs/ARCHITECTURE.md:51`).
- Per-second lanes, baselines and the cross-session fit are functions of cached traces and one `Params` value. They take milliseconds and are never stored, as events are not (`ARCHITECTURE.md:181`).
- The only new fact is the clip summary, `media.video-quality`, once fpv's submitter posts it.
- Labelled stretches (clean, snowy, colour loss, lookout) are judgement, kept as data in `testdata/` (`ARCHITECTURE.md:247`).
- The processes are one ffmpeg decode per clip in the heavy slot, a serve request, and propose.

**Kept apart**
- Measure and threshold. The cache holds raw numbers, never a "bad" flag, so a new threshold needs no decode.
- Index and placement. A lane is binned on its source's own clock and carries no time. The page places it with the `start` it already holds (`docs/api-v1.md:85`), so a superseded placement recomputes nothing.
- Video link and control link. Radio numbers are never an input to breakup.
- Measurement and the cleaner's control state (section 4).

**What fails alone**
- One clip's measure job. Its failure is a stored result (A2). Link lanes still draw.
- One lane request. It reads the cache, starts no job and never waits on the slot (the pattern is `internal/serve/cache.go:44-94`).
- A flat picture is a state, `no-picture`, as in `ARCHITECTURE.md:167`.
- Outside our supervision, the cleaner's ffmpeg does not take the workbench's heavy slot.

Extra pairs are Fielding x Nygard on 6.1, Ousterhout x Liskov on 6.2 and Brooker x Helland on 6.4.

## 2. The split

| Rung | Stands at the end |
|---|---|
| 6.1 | Link and context lanes in the explorer from traces already cached. New route, one page change, no ffmpeg |
| 6.2 | `picture-stats` job. Raw picture lanes appear with no page change |
| 6.3 | Breakup index with per-clip baselines, `workbench quality` report, breakup lanes |
| 6.4 | Clip summaries proposed as `media.video-quality`. The workbench takes the type |
| 6.6 | Fit across sessions and flags, after 6.5 |

## 3. Each sub-rung

**The bin, everywhere.** Second n of a source holds its samples with time in [n, n+1) s from the source's first sample (radio row, blackbox frame, clip frame). A second with no sample is null.

### 6.1 Link and context lanes

Computes, from cached traces only, in raw units with no baselines:

| Lane | Unit | Per second |
|---|---|---|
| `rx_lq_min`, `rx_rssi_min`, `rx_snr_min` | %, dBm, dB | min of `rqly`, `rss1`, `rsnr` |
| `tx_lq_min`, `tx_rssi_min`, `tx_power_max` | %, dBm, mW | min of `tqly`, `trss`, max of `tpwr` |
| `throttle_mean`, `current_mean`, `vbat_min`, `acc_z_mean` | %, A, V, g | from the blackbox log |

- **Cache.** No new job. A pure function in a new `internal/quality`. The radio logs at 10 rows a second (checked on `Air75II-2026-12-12-055414.csv`).
- **Anam.** Nothing.
- **Explorer.** `GET /api/v2/lanes?id=&lt;fact id&gt;` answers `{schema, id, bin_s, lanes}`, where each lane has `key`, `label`, `unit`, `lo`, `hi`, `bad` and `v`. It carries no times, so the answer is a function of the cache entry and gets a strong ETag. v1 is untouched (`docs/api-v1.md:7-8`). The page gains one panel of heat strips over the session, drawn from whatever lanes arrive, with the existing scrubber for click to seek (`internal/serve/static/app.js:473`).

Done when
- [ ] Binning is table driven and tested on made logs. A gap gives null, a `Missing` cell is skipped, a log under a second gives one bin.
- [ ] The route answers for a radio and a blackbox id while the slot is held, gives 404 with no entry and 304 on a matching ETag.
- [ ] Every v1 golden passes unchanged. `docs/api-v2.md` and a Contracts row exist.
- [ ] The page pin (`internal/serve/static_test.go:16-30`) changes once, here. New JavaScript passes Biome with every recommended rule on.
- [ ] In a browser on 12-12, each log's lowest `rx_lq_min` equals its `link_quality_min_pct` on Anam, and a click lands there.
- [ ] The gate exits 0.

### 6.2 Picture measures

- **Computes**, per frame at the clip's full rate, from full-size `yuv420p` planes with the bit-exact decode of `internal/video/stream.go:156` and no scaling. All values are 8-bit code values.
  - `luma_mean` and `luma_sd` (brightness, contrast).
  - `sat` and `hf`, exactly as clean-proto's `measureFrameStats` (`osd.go:19-54`).
  - `hf_exc`, the mean of max(0, hfx − 2 hfy) (`adaptive.go:119-124`).
  - `chroma_hf` and `rowjit`, as `scripts/noise_metrics.py:36-40`.
  - `diff_prev`, the mean absolute luma change from the frame before.
- **Cache.** Job `picture-stats`, heavy slot, one clip at a time. The key is the clip's sha256, `picture.Version` and ffmpeg's version and digest. The output is a trace file of a new kind, `picture`. `camera-motion` keeps its key, so no placement moves.
- **One copy.** Extract stages a clip once for both jobs. Today one file is one job (`internal/extract/extract.go:384-391`) and the copy off the share is about 90 s (`ARCHITECTURE.md:171`).
- **Anam.** Nothing.
- **Explorer.** The same route answers for a recording id with per-second medians of brightness, contrast, saturation, sharpness, motion and match.

Done when
- [ ] `internal/picture` is pure functions over planes. `sat`, `hf` and mono match clean-proto on a committed vectors file.
- [ ] The job stores a failure as a result, refuses a variable rate, and gives the same bytes twice on one machine.
- [ ] A clip with neither entry is read off the share once (a test counts).
- [ ] The page pin is unchanged and the new lanes draw.
- [ ] 12-12 is measured on a data machine after the cleaner's owner says its ffmpeg is idle. Seconds per clip go on the card.

### 6.3 Breakup index and baselines

- **Baseline per clip, from the clip alone.** The median and MAD of `sat`, `rowjit` and `hf_exc` over its picture frames. When more than half the frames fail, the baseline comes from the session's other clips of the same recorder and `baseline_basis` says so (precedent `clip_rate_basis`, `ARCHITECTURE.md:164`).
- **Signatures per frame.**
  - Colour loss is `sat` under 10 per cent of baseline. This provisional change from 35 per cent needs Matt's acknowledgement. Training clean seconds include VID00003 s50 with 30/60 frames below 35 per cent and none below 10 per cent. The smaller ratio reserves dropout for near greyscale RF colour-killer loss. It was not fitted to s101 reaching a requested share. Colour noise is a separate chroma_hf outlier with excess and low incoming match.
  - Tearing is `rowjit` over baseline plus 3 MAD with incoming camera match below 0.1.
  - Snow is `hf_exc` over baseline plus 6 MAD with incoming camera match below 0.1, independent of chroma.
  - Frozen and black come from `diff_prev` and `luma_mean`.
  - Plain `hf` is not a signature, since foliage makes it.
- **Per second.** `breakup` is the share of picture frames with any damage signature, 0 to 1, plus separate colour_loss and colour_noise shares and the other signature shares. No-picture frames are excluded from these denominators. The state requires at least three flagged picture frames, after the no-picture state check. Black and no_picture are explanatory shares of all frames.
- **Cache.** None. `workbench quality &lt;session&gt;` writes `workbench.quality/1` to stdout and nothing else.
- **Explorer.** Breakup lanes through the same route.

Done when
- [ ] Halving a made clip's saturation leaves its colour share unchanged. Adding still texture leaves its snow share unchanged.
- [ ] The function takes no radio trace.
- [ ] A labels oracle for 12-12 is in `testdata/`, confirmed by Matt. Labelled breakup reads over the bar and clean under.
- [ ] VID00002 second 101 shows the 17-frame colour loss (`kanban/video-cleaner.md:27`) as a colour share of 0.2 or more.
- [ ] Every threshold is in one `Params`, named in the report. Same bytes on a rerun. Runs with Anam down.

### 6.4 Summaries to Anam

- One `media.video-quality` per clip in propose's `fpv-analysis` file, with id `vq:&lt;12 hex&gt;/workbench-breakup-1`. It covers the whole clip on the clip's clock, with 30 s bins and runs merged at 0.3 s, the shape `scripts/anam_measure.py:239-268` writes today.
- **What changes under Q3** (`ARCHITECTURE.md:266`). In one fpv commit, not ours, `anam_measure.py` stops writing the type and `scripts/anam_submit.py:83-84` adds it to `WORKBENCH_TYPES`.
- A new method slug is a new identity, so nothing is superseded. The one fact made the old way stands (`vq:884c356c9aa8/noise-metrics-c320348`, the only entry in any placements file).

Done when
- [ ] Each payload validates against the live definition. If `method.params` is closed, a version 2 is drafted and rehearsed on the scratch record first, as in 3.4.
- [ ] A second submission admits nothing. Golden bytes agree on arm64, amd64 and CI.
- [ ] A clip with no `picture-stats` is held with its reason.
- [ ] The Q3 line is rewritten and fpv's guard is live.

### 6.6 Fit across sessions

- Joins each clip second to context through align's placements, with the clip's rate.
- For bands of throttle, current, sag and RX signal it finds the usual breakup share across sessions.
- A run well outside its band is flagged with a hint, per card 11 note 3. The hint is path with an RSSI dip, power with current and sag, scene or video side with neither.
- Significance is by the circular shift test of `scripts/blackbox_breakup.py:69-79`.
- Flags live in the quality report and as a lane. They are never facts or a new event kind.

Done when
- [ ] Made sessions with a planted relation give the planted flags.
- [ ] A session with a missing cache is skipped and named. Under a stated number of sessions the answer is "not enough data".

## 4. Not measuring twice

Two definitions of the same words exist today:

| | `sat` | `hf` | Pixels | Rate |
|---|---|---|---|---|
| `noise_metrics.py` | L2 norm | full second difference | all, rows 70 to 330 | 30 a second |
| clean-proto | L1 norm | half the second difference | every second one, rows 48 to 400 | full |

A third would be worse. So 6.2 ports `measureFrameStats` as is into `internal/picture`, with a vectors file as the contract, and at 6.5 the cleaner imports that package.

The index does not read `FrameHealth` (`main.go:1105-1112`). Its `luma` and `chroma` are blend weights after a fast-attack, slow-release filter (`adaptive.go:296-297`), which is the cleaner's state and lags by design.

Ask the owner
1. Are `measureFrameStats` and `CellExc` settled? The band includes the OSD rows at 340 and 374 unmasked.
2. Will you run the vectors file now and take `internal/picture` at 6.5?
3. What `CellExc` values did you see on clean and snowy stretches?
4. When does your ffmpeg run?
5. (Added after the 6.2 review.) The workbench's `hf_exc` is a whole-frame mean, not your per-cell, OSD-masked `CellExc`, so your lo and hi thresholds do not carry over. And the workbench decodes with bit-exact flags where you use default sws flags. Are both acceptable for 6.5?

## 5. Questions for Matt, with the answer I would proceed on

1. **Per-second rows on Anam?** No, summaries only. The rows rebuild from the sha256 and method the fact names.
2. **Summary range?** The whole clip on its own clock, with `no-picture` seconds counted apart. An armed range would tie the fact to the alignment.
3. **Who labels the stretches?** Claude drafts from your notes and stills, and you confirm.
4. **Numbering?** The fit is 6.6, and card 6.5 is blocked by 6.2 only.
5. **Biome.** Eight rules were to come back "in the first rung that edits the page" (`docs/cards/5.1-serve.md:37`) and are still off after f5fdda7. Keep them off for `app.js` by an override, lint new files fully, and fix the 27 failures in a small rung of their own.
6. **Radio columns.** Card 11 lists TSNR, 2RSS, antenna and RF mode, and none is extracted (`internal/radiolog/radiolog.go:31-49`). On the log I read, 2RSS is always 0, ANT 1 and RFMD 7. Add `tsnr` and `rfmd` as radio job version 3 inside 6.2, then rerun extract on the ThinkPad once, since a new key makes `/api/tx` answer 404 until then.
7. **Card 11's CSV.** `work/quality/&lt;clip&gt;.csv` becomes the cache trace and the report, since the workbench writes no derived file into fpv.

## Checked and not checked

- **Measured, one clip.** On VID00002 the cached `camera-motion` peak height falls below the clean seconds' tenth percentile in 26 of the 27 seconds where the old method calls a fifth of the frames bad (rank correlation −0.49). It also falls on some clean seconds, so match is a supporting signal only.
- **Not read.** The live definition of `media.video-quality`. The token is off limits and the Anam record reachable here has no such type.
- **Not run.** The gate, any test, any ffmpeg.
- **Untested here.** `CellExc` as a snow signature is the cleaner's, and k is unset until the labels exist.
