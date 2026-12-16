# Legacy tool references

These are reference copies for the Go ports. The workbench does not build, gate or run them. The live copies stay in fpv until each port passes parity. The radio and blackbox matcher retires at 3.1 and the flight event detector at 4.1. The explorer was retired at 5.2 and its copies here are deleted; the table keeps where they came from. Other tools retire with their ports.

## Sources

The fpv checkout was at `a46ce4ce53a41c46d89dd41eb5898d7bde591c94` (short name `a46ce4c`). Each path below is relative to the fpv root and has the same path under `legacy/`. Each commit is the last fpv commit that changed that file.

| Source path | fpv commit |
|---|---|
| `explorer/README.md` | `e8b8b6104f967f412b5c211992f6e958338ac9ff` |
| `explorer/server.py` | `4df4e282d722f68b9f5e7df747f290f0a9e67ddf` |
| `explorer/static/app.css` | `e8b8b6104f967f412b5c211992f6e958338ac9ff` |
| `explorer/static/app.js` | `e8b8b6104f967f412b5c211992f6e958338ac9ff` |
| `explorer/static/index.html` | `e8b8b6104f967f412b5c211992f6e958338ac9ff` |
| `scripts/blackbox_breakup.py` | `afded721d080b60dc5de9f34a31e6ff38ba7d299` |
| `scripts/clean_clip.sh` | `4234048abce0ab89d11d1971c81675643a88c4e0` |
| `scripts/flight_events.py` | `2f2ca5cc0853b74e4e729d1dade13eb3b56e457d` |
| `scripts/noise_metrics.py` | `c320348ae6adf4c1cfc4edf875e9967956767b4e` |
| `scripts/osd_read.py` | `c320348ae6adf4c1cfc4edf875e9967956767b4e` |
| `scripts/radio_bbl_match.py` | `9d833d042dfed459db26ec7dec6e0f15e419ee81` |
| `scripts/site_maps.py` | `6228ca28f40982a1f25b1840b2696c7472d971b8` |
| `scripts/weather.py` | `afded721d080b60dc5de9f34a31e6ff38ba7d299` |

The explorer README and server use placeholders for private hosts and omit the owner’s name. The README uses `localhost` for loopback. The marker example in `scripts/site_maps.py` uses placeholders for latitude and longitude.
