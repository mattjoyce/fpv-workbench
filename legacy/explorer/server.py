#!/usr/bin/env python3
"""Flight explorer: browse a flying session from the Anam record, with video, telemetry and events.

Usage: python3 -I explorer/server.py [--host <thinkpad-tailnet>] [--port 8810]

Everything about a session (packs, events, logs, clips and where each sits on the radio clock) comes
from the Anam daemon, read server side with the reader token; the token never reaches the browser.
The files themselves come from this project folder:

- telemetry: the decoded blackbox CSV for each log (work/blackbox/<date>/btfl_NNN.0I.csv), thinned to
  25 rows a second (peak g kept per bin) and cached in work/explorer-cache/
- link: the EdgeTX radio log named by each txlog fact
- video: each goggle clip remuxed once to MP4 with AAC sound (the .mov's PCM sound does not play in
  browsers), cached in work/explorer-cache/, served with byte ranges so seeking works

Heavy work (decoding a CSV, remuxing a clip) runs one file at a time under a single lock.
Bound to the ThinkPad's Tailscale address by default, so only the private tailnet can reach it.
"""
import csv, json, os, re, subprocess, sys, threading, time, urllib.request, urllib.parse
from datetime import datetime
from http.server import ThreadingHTTPServer, BaseHTTPRequestHandler

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
STATIC = os.path.join(ROOT, "explorer", "static")
CACHE = os.path.join(ROOT, "work", "explorer-cache")
ANAM = os.environ.get("FPV_ANAM", "http://<anam-host>:8807")
TOKEN = open(os.path.expanduser("~/.config/secrets/anam_fpv/reader.token")).read().strip()
HEAVY = threading.Lock()
os.makedirs(CACHE, exist_ok=True)

# ------------------------------------------------------------------ Anam

_anam_cache = {}


def anam(type_):
    """All current facts of one type, payloads only, cached 20 s."""
    hit = _anam_cache.get(type_)
    if hit and time.time() - hit[0] < 20:
        return hit[1]
    q = urllib.parse.urlencode({"zone": "Australia/Sydney", "type": type_})
    req = urllib.request.Request(f"{ANAM}/v1/timeline?{q}", headers={"Authorization": f"Bearer {TOKEN}"})
    with urllib.request.urlopen(req, timeout=15) as r:
        d = json.load(r)
    out = [e["payload"] for e in d.get("entries", []) if e.get("status", "admitted") == "admitted"]
    _anam_cache[type_] = (time.time(), out, d.get("w"))
    return out


def anam_w():
    return max((v[2] or 0 for v in _anam_cache.values()), default=None)


def ts(s):
    return datetime.fromisoformat(s).timestamp()


def session_bundle(sid):
    sessions = {s["id"]: s for s in anam("activity.session")}
    s = sessions[sid]
    site = next((x for x in anam("place.site") if x["id"] == s.get("site_id")), None)
    flights = sorted((f for f in anam("activity.flight") if f.get("session_id") == sid), key=lambda f: f["at"])
    fids = {f["id"] for f in flights}
    events = sorted((e for e in anam("activity.flight-event") if e.get("flight_id") in fids), key=lambda e: e["at"])
    recs = [r for r in anam("media.recording") if r.get("session_id") == sid]
    rec_ids = {x["recording_id"] for f in flights for x in f.get("recordings", [])}
    recs += [r for r in anam("media.recording") if r["id"] in rec_ids and r not in recs]
    arm_ids = {a["log_id"] for f in flights for a in f.get("arms", [])}
    bb = [b for b in anam("activity.flight.betaflight") if b["id"] in arm_ids]
    t0 = ts(s["at"]) - 600
    t1 = ts(s.get("ended_at") or s["at"]) + 600
    tx = [x for x in anam("activity.flight.edgetx") if t0 <= ts(x["at"]) <= t1 and x.get("context", "flight") == "flight"]
    findings = [f for f in anam("record.finding") if sid in f.get("about", []) or fids & set(f.get("about", []))]
    weather = [w for w in anam("place.weather.open-meteo") if site and w.get("site_id") == site["id"] and t0 - 3600 <= ts(w["time"]) <= t1]
    folder = None
    for r in recs + [b["file"] for b in bb]:
        p = r.get("path", "")
        m = re.match(r"(flights/[^/]+)/", p)
        if m:
            folder = m.group(1)
            break
    markers = None
    if folder and os.path.exists(os.path.join(ROOT, folder, "evidence", "site_markers.json")):
        markers = json.load(open(os.path.join(ROOT, folder, "evidence", "site_markers.json")))
    for r in recs:
        r["url"] = f"/video/{r['id'].split(':')[1]}"
        r["start"] = ts(r["at"])
    for b in bb:
        b["start"] = ts(b["at"])
        b["has_csv"] = bb_csv(b) is not None
    for e in events:
        e["t"] = ts(e["at"])
    for f in flights:
        f["start"] = ts(f["at"])
        f["end"] = ts(f.get("ended_at") or f["at"])
    for x in tx:
        x["start"] = ts(x["at"])
    return {"w": anam_w(), "session": s, "site": site, "flights": flights, "events": events, "recordings": recs,
            "blackbox": bb, "radio": tx, "findings": findings, "weather": weather, "markers": markers, "folder": folder}


# ------------------------------------------------------------------ telemetry


def bb_csv(b):
    p = b["file"]["path"]
    m = re.match(r"flights/(\d{4}-\d{2}-\d{2})[^/]*/.*/(btfl_\d+)\.bbl$", p)
    if not m:
        return None
    date, stem = m.groups()
    idx = b.get("log_index", 1)
    for c in (f"work/blackbox/{date}/{stem}.{idx:02d}.csv", f"work/blackbox/{date}/csv/{stem}.{idx:02d}.csv"):
        if os.path.exists(os.path.join(ROOT, c)):
            return os.path.join(ROOT, c)
    return None


def bb_telemetry(b):
    key = b["id"].replace(":", "_").replace("/", "_")
    cache = os.path.join(CACHE, f"{key}.json")
    if os.path.exists(cache):
        return open(cache, "rb").read()
    src = bb_csv(b)
    if not src:
        return None
    with HEAVY:
        if os.path.exists(cache):
            return open(cache, "rb").read()
        start = ts(b["at"])
        BIN = 0.04
        cols = {"t": "time (us)", "roll": "rcCommand[0]", "pitch": "rcCommand[1]", "yaw": "rcCommand[2]", "thr": "rcCommand[3]",
                "v": "vbatLatest (V)", "a": "amperageLatest (A)", "ax": "accSmooth[0]", "ay": "accSmooth[1]", "az": "accSmooth[2]",
                "gr": "gyroADC[0]", "gp": "gyroADC[1]", "gy": "gyroADC[2]",
                "m0": "motor[0]", "m1": "motor[1]", "m2": "motor[2]", "m3": "motor[3]"}
        out = {k: [] for k in ("t", "thr", "roll", "pitch", "yaw", "v", "a", "g", "z", "gr", "gp", "gy", "mot")}
        acc = None
        with open(src) as fh:
            r = csv.reader(fh)
            h = [c.strip() for c in next(r)]
            ix = {k: h.index(c) for k, c in cols.items() if c in h}
            t0 = None
            cur, rows = None, []

            def flush():
                if not rows:
                    return
                n = len(rows)
                mean = lambda k: sum(x[k] for x in rows) / n
                out["t"].append(round(start + cur * BIN, 3))
                for k in ("thr", "roll", "pitch", "yaw"):
                    out[k].append(round(mean(k)))
                out["v"].append(round(mean("v"), 2))
                out["a"].append(round(mean("a"), 2))
                out["g"].append(round(max(x["g"] for x in rows), 2))
                out["z"].append(round(mean("az") / 2048, 2))
                for k in ("gr", "gp", "gy"):
                    out[k].append(round(mean(k)))
                out["mot"].append(round(sum((x["m0"] + x["m1"] + x["m2"] + x["m3"]) / 4 for x in rows) / n))

            for row in r:
                try:
                    v = {k: float(row[i]) for k, i in ix.items()}
                except (ValueError, IndexError):
                    continue
                if t0 is None:
                    t0 = v["t"]
                bi = int((v["t"] - t0) / 1e6 / BIN)
                v["g"] = (v["ax"] ** 2 + v["ay"] ** 2 + v["az"] ** 2) ** 0.5 / 2048
                if bi != cur:
                    flush()
                    cur, rows = bi, []
                rows.append(v)
            flush()
        data = json.dumps({"id": b["id"], **out}, separators=(",", ":")).encode()
        open(cache, "wb").write(data)
        return data


def tx_telemetry(x):
    key = x["id"].replace(":", "_")
    cache = os.path.join(CACHE, f"{key}.json")
    if os.path.exists(cache):
        return open(cache, "rb").read()
    p = os.path.join(ROOT, x["file"]["path"])
    if not os.path.exists(p):
        return None
    with HEAVY:
        off = x["at"][-6:]
        out = {"t": [], "rq": [], "rssi": [], "tqly": [], "pwr": [], "fm": []}
        for row in csv.DictReader(open(p)):
            t = datetime.fromisoformat(f"{row['Date']}T{row['Time']}{off}").timestamp()
            num = lambda k: float(row[k]) if row.get(k) not in (None, "") else None
            out["t"].append(round(t, 2))
            out["rq"].append(num("RQly(%)"))
            out["rssi"].append(num("1RSS(dBm)"))
            out["tqly"].append(num("TQly(%)"))
            out["pwr"].append(num("TPWR(mW)"))
            out["fm"].append(row.get("FM", ""))
        data = json.dumps({"id": x["id"], **out}, separators=(",", ":")).encode()
        open(cache, "wb").write(data)
        return data


# ------------------------------------------------------------------ video


def video_file(hexid):
    rec = next((r for r in anam("media.recording") if r["id"] == f"rec:{hexid}"), None)
    if not rec:
        return None
    src = os.path.join(ROOT, rec["path"])
    dst = os.path.join(CACHE, f"rec_{hexid}.mp4")
    if os.path.exists(dst):
        return dst
    if not os.path.exists(src):
        return None
    with HEAVY:
        if not os.path.exists(dst):
            tmp = dst + ".part.mp4"
            subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", src, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy",
                            "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", tmp], check=True)
            os.replace(tmp, dst)
    return dst


# ------------------------------------------------------------------ HTTP


class H(BaseHTTPRequestHandler):
    def log_message(self, fmt, *a):
        sys.stderr.write("%s %s\n" % (self.address_string(), fmt % a))

    def send(self, code, body, ctype="application/json", extra=()):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-cache")
        for k, v in extra:
            self.send_header(k, v)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def j(self, obj, code=200):
        self.send(code, json.dumps(obj).encode())

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        u = urllib.parse.urlparse(self.path)
        q = dict(urllib.parse.parse_qsl(u.query))
        try:
            if u.path == "/":
                return self.static("index.html")
            if u.path.startswith("/static/"):
                return self.static(u.path[len("/static/"):])
            if u.path == "/api/sessions":
                ss = sorted(anam("activity.session"), key=lambda s: s["at"], reverse=True)
                return self.j({"w": anam_w(), "sessions": [{k: s.get(k) for k in ("id", "title", "at", "ended_at", "site_id", "packs")} for s in ss]})
            if u.path == "/api/session":
                return self.j(session_bundle(q["id"]))
            if u.path == "/api/bb":
                b = next((x for x in anam("activity.flight.betaflight") if x["id"] == q["id"]), None)
                data = b and bb_telemetry(b)
                return self.send(200, data) if data else self.j({"error": "no decoded log"}, 404)
            if u.path == "/api/tx":
                x = next((x for x in anam("activity.flight.edgetx") if x["id"] == q["id"]), None)
                data = x and tx_telemetry(x)
                return self.send(200, data) if data else self.j({"error": "no radio log"}, 404)
            if u.path.startswith("/video/"):
                hexid = u.path.split("/")[-1]
                if not re.fullmatch(r"[0-9a-f]{12}", hexid):
                    return self.j({"error": "bad id"}, 400)
                f = video_file(hexid)
                return self.ranged(f, "video/mp4") if f else self.j({"error": "no video"}, 404)
            return self.j({"error": "not found"}, 404)
        except (BrokenPipeError, ConnectionResetError):
            pass
        except Exception as e:
            try:
                self.j({"error": f"{type(e).__name__}: {e}"}, 500)
            except Exception:
                pass

    def static(self, name):
        p = os.path.normpath(os.path.join(STATIC, name))
        if not p.startswith(STATIC) or not os.path.isfile(p):
            return self.j({"error": "not found"}, 404)
        ctype = {".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css"}.get(os.path.splitext(p)[1], "application/octet-stream")
        self.send(200, open(p, "rb").read(), ctype)

    def ranged(self, path, ctype):
        size = os.path.getsize(path)
        rng = self.headers.get("Range")
        start, end = 0, size - 1
        if rng:
            m = re.match(r"bytes=(\d*)-(\d*)", rng)
            if m:
                if m.group(1):
                    start = int(m.group(1))
                    end = int(m.group(2)) if m.group(2) else size - 1
                else:
                    start = size - int(m.group(2))
            end = min(end, size - 1)
        n = end - start + 1
        self.send_response(206 if rng else 200)
        self.send_header("Content-Type", ctype)
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Content-Length", str(n))
        if rng:
            self.send_header("Content-Range", f"bytes {start}-{end}/{size}")
        self.end_headers()
        if self.command == "HEAD":
            return
        with open(path, "rb") as f:
            f.seek(start)
            left = n
            while left > 0:
                chunk = f.read(min(1 << 20, left))
                if not chunk:
                    break
                self.wfile.write(chunk)
                left -= len(chunk)


def main():
    host = sys.argv[sys.argv.index("--host") + 1] if "--host" in sys.argv else "<thinkpad-tailnet>"
    port = int(sys.argv[sys.argv.index("--port") + 1]) if "--port" in sys.argv else 8810
    srv = ThreadingHTTPServer((host, port), H)
    print(f"flight explorer on http://{host}:{port}/  (Anam {ANAM})", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
