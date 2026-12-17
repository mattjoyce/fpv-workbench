# HTTP API version 2

Version 2 adds source-relative quality lanes. [Version 1](api-v1.md) and its
bare routes keep their existing shapes.

## `GET /api/v2/lanes?id=<fact id>`

Reads the verified trace cache for a radio, blackbox or recording fact in the current
snapshot. It starts no job, opens no source media and never takes the heavy
slot. A blackbox fact selects its log index, defaulting to 1. Radio selects
log 1. Decoder version and source digest select the same cache key as extract.
Recordings select log 1 from `picture-stats` and `camera-motion`, keyed by the
recording sha256, each job version and ffmpeg version with binary digest.
Either cached job can contribute independently. Missing, damaged and failed
entries contribute no lanes; if neither usable log exists the answer is 404.
An unavailable ffmpeg version also answers 404.

The response has exactly `schema`, `id`, `bin_s` and `lanes`.

```json
{"schema":"workbench.lanes/1","id":"tx:example","bin_s":1,"lanes":[{"key":"rx_lq_min","label":"RX link quality","unit":"%","lo":0,"hi":100,"bad":"low","v":[99,null,85]}]}
```

Second n contains samples in [n, n+1) seconds from the source's first sample.
The final partial second is included, so a log shorter than one second gives
one bin. Empty seconds and seconds with only Missing cells are null. Missing
cells are skipped independently for each lane. Absent columns omit their lane.
An empty log gives an empty lanes array. Clock gaps beyond 2^20 seconds and
clocks that go backwards answer 422, bounding memory for damaged traces.

No source times or placements travel in this response. Place bin n at the
bundle's current `start + n * bin_s`. Superseding a fact's placement leaves the
response and its validator unchanged. The page renders any returned lane,
including future recording lanes, without a list of known lane keys.

| Key | Cached column | Unit | Aggregate | Display lo to hi | bad |
|---|---|---|---|---|---|
| rx_lq_min | rqly | % | minimum | 0 to 100 | low |
| rx_rssi_min | rss1 | dBm | minimum | -120 to -30 | low |
| rx_snr_min | rsnr | dB | minimum | -20 to 20 | low |
| tx_lq_min | tqly | % | minimum | 0 to 100 | low |
| tx_rssi_min | trss | dBm | minimum | -120 to -30 | low |
| tx_power_max | tpwr | mW | maximum | 0 to 1000 | none |
| throttle_mean | rc_throttle | % | mean of (command - 1000) / 10 | 0 to 100 | none |
| current_mean | current | A | mean | 0 to 100 | none |
| vbat_min | vbat | V | minimum | 0 to 26 | none |
| acc_z_mean | acc_z | g | mean of raw / 2048 | -8 to 8 | none |
| brightness | luma_mean | code | median | 0 to 255 | none |
| contrast | luma_sd | code | median | 0 to 128 | none |
| saturation | sat | code | median | 0 to 256 | none |
| sharpness | hf | code | median | 0 to 255 | none |
| motion | diff_prev | code | median | 0 to 255 | none |
| match | camera-motion quality | peak | median | 0 to 1 | low |
| breakup | union of picture signatures | share | flagged frames / all frames | 0 to 1 | high |
| colour | sat or chroma_hf with hf_exc relative to baseline | share | colour dropout frames / all frames | 0 to 1 | high |
| tearing | rowjit relative to baseline | share | tearing frames / all frames | 0 to 1 | high |
| snow | hf_exc, chroma_hf and incoming camera match | share | snow frames / all frames | 0 to 1 | high |
| frozen | diff_prev | share | frozen frames / all frames | 0 to 1 | high |
| black | luma_mean | share | black frames / all frames | 0 to 1 | high |
| no_picture | flat, black or receiver-static measures | share | no-picture frames / all frames | 0 to 1 | high |

Recording picture lanes use full-size 8-bit code values. Match is the existing
camera-motion phase-correlation peak height, not an alignment score. Its sample
starts on the earlier frame of each consecutive pair, as the motion trace
records it. All lanes bin on their trace's own clock. Motion skips the Missing
frame-zero diff_prev. Medians skip Missing cells and average the middle two
values for an even count; an all-Missing second is null. The last match bin can
end before the last picture bin because there is one fewer frame pair.

Breakup lanes require a complete picture-stats log. They are appended after the
existing raw lanes and computed with `quality.DefaultParams`, also named by the
`workbench.quality/1` report. The report contract in [ARCHITECTURE](ARCHITECTURE.md)
defines the baseline, thresholds, failure selection and states. Breakup bins use
the clip's rational frame rate from frame zero. All seven shares lie in [0,1].
No-picture frames remain in their denominators and never contribute to breakup.
Black is an explanatory no-picture share. Empty seconds are null.

The baseline normally comes from that clip's picture frames. If more than half
its frames fail under that baseline, the route also reads other recording caches
in the same session, through direct session membership or flight recording links,
and pools eligible picture frames from the same recorder,
identified by dimensions and nominal rational rate. Missing or failed donor
caches are skipped. No donor leaves the clip baseline in use. A donor cache
change can therefore change this recording's response and ETag. Placement times
still have no effect. Nothing is persisted and no job starts.

Colour uses saturation below 0.1 times baseline median, or simultaneous
chroma_hf above baseline plus 3 MAD and hf_exc above baseline plus 6 MAD.
Tearing uses rowjit above baseline plus 3 MAD. Snow requires both chroma and
excess outliers with incoming camera-motion match below 0.1. Plain hf only
identifies receiver static, with hf at least 25, sat at most 1 and measured
frame difference at least 30. Flat and black frames also count as no-picture.
These frames are excluded from baselines and breakup. `no_picture` exposes
their share independently of `black`. The report state uses at least 0.8
no-picture share first, then breakup strictly above 0.05, otherwise clean.
Signature shares are retained for picture frames in transition seconds.

The raw match lane keeps its original earlier-frame clock; the snow signature
attaches each pair's match to its later picture frame. Frame zero and absent
motion have no match. Snow is null in bins without any measured match.
Otherwise its denominator is all frames, so incomplete match coverage makes
snow and breakup lower bounds. The report exposes matched-frame counts; this
lane response retains its existing shape. The other signatures remain
available with picture-only caches. The oracle confirms the VID00002 second
101 colour share at 0.2333. Thresholds were frozen on VID00002 through VID00004
before grading VID00005 and VID00006. Known misses remain for narrow bands and
scene fringe. Whole-frame measures cannot reliably distinguish those cases;
the picture measurement contract and cache version remain unchanged.

Column decimals are applied before conversion. Values are neither clamped nor
normalised. `lo` and `hi` are fixed display hints, without per-log baselines.
`bad` is the direction of concern, `low`, `high` or `none`. The page colors
concern towards red and neutral context by blue intensity. Power, battery,
current, throttle and acceleration have no inferred quality threshold.

The response is JSON with `Cache-Control: no-cache`. A strong `ETag` is the
quoted SHA-256 hex digest of the exact response bytes. `If-None-Match` accepts
that tag, lists, weak equivalents and `*`, returning 304 with no body. A
nonmatching validator returns 200. HEAD has the same headers without a body.

| Status | Meaning |
|---|---|
| 200 | Cached trace read successfully, including an empty lanes array |
| 304 | Representation matches If-None-Match |
| 400 | Missing or empty id |
| 404 | Unknown or unsupported fact, absent or damaged cache, failed job, unavailable decoder version, or absent log index |
| 422 | The cached trace's clock goes backwards or spans over 2^20 seconds |
| 500 | No snapshot, an invalid cached trace, or a cache I/O failure |

Repeated query parameters use the last value. Errors are `{"error":"text"}`.
Unexpected failures are logged once at the HTTP boundary.
