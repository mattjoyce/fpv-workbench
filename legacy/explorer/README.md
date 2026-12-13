# Flight explorer

A local page for going through a flying session: goggle video, the session's events (click one to jump there, 3 s early), telemetry charts that follow the video, a strip of the whole session, and the site map.

```
python3 -I explorer/server.py            # http://<thinkpad-tailnet>:8810/ on the tailnet
python3 -I explorer/server.py --host localhost
```

- **Anam backed.** Sessions, packs, events, logs and clips, and where each sits on the radio clock, all come from the Anam daemon (reader token, read server side). A session shows up once its facts are on the record; see the `anam-fpv` skill.
- **Links to a moment.** `#s=<session id>&t=05:39:37` opens there. Each event's link icon copies one. The address bar follows playback.
- **Files** come from this folder: decoded blackbox CSVs in `work/blackbox/<date>/`, radio logs, the clips. Each clip is remuxed once to MP4 with AAC sound (the goggles' PCM sound does not play in browsers) into `work/explorer-cache/`, about 30 s per clip the first time. Telemetry is thinned to 25 rows a second, keeping the peak g of each bin. Heavy work runs one file at a time.
- **Map.** The Air75 has no GPS, so it shows the site, the markers in `evidence/site_markers.json` and the session's pilot position, not a track.
- **Sidebar sparklines.** Each number has the last 30 s under it, time compressed (asinh) so the last second or two take most of the width; faint guides at 1, 5 and 10 s ago.
- **Focus axis.** The charts can show the whole pack, or focus on now: x = asinh((t - now) / 3 s), linear within a few seconds of the playhead and logarithmic out to 90 s either side. `#...&axis=focus` in a link, or F.
- **Bottom timeline.** Fixed at the foot of the page: the whole session (clips, arms, events) and the clip on screen end to end. Click or drag either to scrub.
- **Spans and references.** Shift-drag on the bottom timeline, or I and O, selects a span (shaded everywhere); Loop replays it. Copy span / Copy moment (C) gives the radio-clock times, the clip and video seconds, the blackbox log and its seconds, the events inside, and a link (`#...&t=05:40:58&to=05:41:12`). The browser only allows clipboard writes on https or localhost, so on the tailnet address the text is also shown, ready to select.
- **Keys.** Space, left and right (2 s, Shift 10 s), comma and full stop (one frame), [ and ] (previous and next event), F (focus axis).
