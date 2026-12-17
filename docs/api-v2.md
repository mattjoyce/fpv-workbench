# HTTP API version 2

Version 2 adds source-relative quality lanes. [Version 1](api-v1.md) and its
bare routes keep their existing shapes.

## `GET /api/v2/lanes?id=<fact id>`

Reads the verified trace cache for a radio or blackbox fact in the current
snapshot. It starts no job, opens no source media and never takes the heavy
slot. A blackbox fact selects its log index, defaulting to 1. Radio selects
log 1. Decoder version and source digest select the same cache key as extract.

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
