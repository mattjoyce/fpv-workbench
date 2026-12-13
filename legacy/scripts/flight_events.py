#!/usr/bin/env python3
"""List a session's flight events from its blackbox logs, with shortcuts into the goggle video.

Usage: uv run --with numpy python -I scripts/flight_events.py anam/placements-<date>.json OUT.json [--g 4]

Reads the placements file (blackbox logs with radio-clock `at`, recordings with radio-clock `at`),
then each decoded blackbox CSV in turn, one file at a time, keeping only the columns it needs.

Per arm:
- start attitude from accSmooth[2] (+1 g upright, -1 g on its back); an arm that starts inverted is a turtle
- jolts: peaks of total acceleration over --g (default 4 g), at least 1 s apart
- jolts within 2 s of each other are one incident; the last incident of an arm is a `crash` if the arm
  ends within 4 s of its last jolt with the craft not upright, a `landing` if it ends upright, `takeoff` if it is in the first 2 s,
  otherwise a `knock` (it flew on); a jolt wider than 150 ms at half peak is a `pull` (sustained g in a
  manoeuvre); impacts on 12-12 were 2 to 66 ms wide
- end attitude: upright, tipped (|z| < 0.5 g) or inverted
- disarm reason from the .event file (4 arm switch, 10 turtle switched off while armed)

Each event gets the clip it falls in and the offset into that clip, so it can be opened at that second.
Radio logs that never armed are listed as `blocked`.

Mode flags: on Betaflight 2026.6 alpha the decoder's flightModeFlags names are one bit off:
ANGLE|HORIZON is angle, ANGLE|MAG is horizon, ANGLE alone is acro (checked on 12-11 log 010 against the radio).
"""
import csv, json, sys, os
from datetime import datetime, timedelta
import numpy as np

G = float(sys.argv[sys.argv.index("--g") + 1]) if "--g" in sys.argv else 4.0
places = json.load(open(sys.argv[1]))
out = sys.argv[2]

ts = lambda s: datetime.fromisoformat(s)
clips = sorted(((ts(r["at"]), r["path"], r.get("duration_s")) for r in places["recordings"]), key=lambda x: x[0])
clip_len = {}
for _, p, d in clips:
    if d is None:
        import subprocess
        d = float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", p],
                                 capture_output=True, text=True).stdout.strip())
    clip_len[p] = d


def where(t):
    for st, p, _ in clips:
        dt = (t - st).total_seconds()
        if 0 <= dt <= clip_len[p]:
            return os.path.basename(p), round(dt, 1)
    return None, None


MODE = {"ANGLE_MODE|HORIZON_MODE": "angle", "ANGLE_MODE|MAG": "horizon", "ANGLE_MODE": "acro"}


def load(path):
    with open(path) as fh:
        h = [c.strip() for c in fh.readline().split(",")]
        cols = ["time (us)", "accSmooth[0]", "accSmooth[1]", "accSmooth[2]", "rcCommand[3]", "vbatLatest (V)", "amperageLatest (A)"]
        ix = [h.index(c) for c in cols]
        mi = h.index("flightModeFlags (flags)")
        t, a, mode = [], [], {}
        for row in csv.reader(fh):
            t.append([float(row[i]) for i in ix])
            m = row[mi].strip()
            mode[m] = mode.get(m, 0) + 1
    return np.array(t), mode


events = []
for b in places["blackbox"]:
    d, modes = load(b["csv"])
    t0 = ts(b["at"])
    t = (d[:, 0] - d[0, 0]) / 1e6
    acc = np.linalg.norm(d[:, 1:4], axis=1) / 2048
    z = d[:, 3] / 2048
    n = os.path.basename(b["csv"])[5:8]
    dis = [e["data"]["reason"] for e in map(json.loads, open(b["event"])) if e["name"] == "Disarm"]
    zs, ze = float(np.median(z[:50])), float(np.median(z[-50:]))
    att = lambda v: "upright" if v > 0.5 else ("inverted" if v < -0.5 else "tipped")
    turtle = zs < -0.5
    mode = MODE.get(max((m for m in modes if m != "0"), key=modes.get, default="0"), "unknown")
    base = {"log": n, "csv": b["csv"], "arm_at": b["at"], "arm_s": round(float(t[-1]), 1)}

    def ev(kind, off, **k):
        at = t0 + timedelta(seconds=float(off))
        clip, ct = where(at)
        events.append({**base, "kind": kind, "offset_s": round(float(off), 1), "at": at.isoformat(timespec="milliseconds"),
                       "clock": at.strftime("%H:%M:%S.%f")[:10], "clip": clip, "clip_t": ct, **k})

    ev("turtle" if turtle else "arm", 0, start=att(zs), mode="turtle" if turtle else mode)
    hits = []
    for i in np.argsort(-acc):
        if acc[i] < G:
            break
        if all(abs(t[i] - t[j]) > 1 for j in hits):
            hits.append(i)
    def width(i):
        # ms the total acceleration stays above half the peak (and above 2 g) around the peak
        lim = max(2.0, acc[i] / 2)
        a_, b_ = i, i
        while a_ > 0 and acc[a_ - 1] > lim: a_ -= 1
        while b_ < len(acc) - 1 and acc[b_ + 1] > lim: b_ += 1
        return round(float(t[b_] - t[a_]) * 1000)
    hs = sorted(hits)
    last = {}  # hits within 2 s of the previous one are one incident, classed by its last hit
    for j in reversed(range(len(hs))):
        last[hs[j]] = last[hs[j + 1]] if j + 1 < len(hs) and t[hs[j + 1]] - t[hs[j]] < 2 else hs[j]
    for i in hs:
        L = last[i]
        if L == hs[-1] and t[-1] - t[L] < 4:  # only the incident that ends the arm
            k = "landing" if ze > 0.5 else "crash"
        else:
            k = "takeoff" if t[i] < 2 else "knock"
        if width(i) > 150:
            k = "pull"   # sustained g over 150 ms: a hard manoeuvre, not an impact
        if turtle:
            k = "turtle-flip"
        ev(k, t[i], g=round(float(acc[i]), 1), width_ms=width(i), throttle=int(d[i, 4]))
    ev("disarm", t[-1], end=att(ze), reason=dis[-1] if dis else None,
       volts=round(float(np.median(d[-50:, 5])), 2))
    print(n, f"{t[-1]:6.1f}s", "turtle" if turtle else mode, att(zs), "->", att(ze), "end z %+.2f" % ze, "hits", [f"{t[i]:.1f}s {acc[i]:.1f}g {width(i)}ms" for i in sorted(hits)], file=sys.stderr)

for r in places["radio_logs"]:
    rows = list(csv.DictReader(open(r["file"])))
    if rows and all(x["FM"].endswith("!") for x in rows):
        at = datetime.strptime(rows[0]["Date"] + " " + rows[0]["Time"], "%Y-%m-%d %H:%M:%S.%f").replace(tzinfo=ts(places["blackbox"][0]["at"]).tzinfo)
        clip, ct = where(at)
        events.append({"log": None, "radio": os.path.basename(r["file"]), "kind": "blocked", "offset_s": 0,
                       "at": at.isoformat(timespec="milliseconds"), "clock": at.strftime("%H:%M:%S.%f")[:10],
                       "clip": clip, "clip_t": ct, "fm": rows[0]["FM"]})

events.sort(key=lambda e: e["at"])
json.dump(events, open(out, "w"), indent=1)
print(f"{len(events)} events -> {out}", file=sys.stderr)
