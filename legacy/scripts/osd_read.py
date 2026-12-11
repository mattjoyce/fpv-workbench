"""Read Betaflight OSD numbers out of an analog DVR clip by template matching.

Usage: uv run --with numpy scripts/osd_read.py CLIP OUT.csv [--montage templates.pgm]

The OSD is a fixed character grid (24 px columns, ~36 px rows at 720x480), so each
digit sits in a known cell. Digit templates are learned from the clip itself: the
seconds-units digit of the flight timer cycles 0-9 during a clean stretch. --montage writes
the learned templates (0-9 left to right) as a PGM for a visual check.
Layout constants below are for the AIR75 OSD layout recorded on 2026-12-05.
"""
import subprocess, sys
import numpy as np

clip, out = sys.argv[1], sys.argv[2]
FPS = 10
W, H = 720, 480
PW, PH = 20, 28            # patch size
colx = lambda c: 19 + 24 * c
ROW = {"rssi": 340, "thr": 374, "volt": 411, "bot": 447}
TIMER_UNITS = (545, ROW["bot"])
TRAIN = (131.0, 144.0)     # clean stretch, covers all ten digits

def frames():
    p = subprocess.Popen(["ffmpeg", "-v", "error", "-i", clip, "-vf", f"fps={FPS}", "-pix_fmt", "gray", "-f", "rawvideo", "-"], stdout=subprocess.PIPE)
    while True:
        b = p.stdout.read(W * H)
        if len(b) < W * H:
            return
        yield np.frombuffer(b, np.uint8).reshape(H, W).astype(np.float32)

def patch(img, cx, cy, dx=0, dy=0):
    x0, y0 = cx - PW // 2 + dx, cy - PH // 2 + dy
    return img[y0:y0 + PH, x0:x0 + PW]

def norm(p):
    p = p - p.mean()
    s = p.std()
    return p / s if s > 1e-3 else p * 0

def sim(a, b):
    return float((a * b).mean())

F = list(frames())
# --- learn templates: the timer units digit at time t is floor(t - off) % 10.
# TIMER_OFF_INT comes from reading one frame by eye (t=60.0 shows 00:56, checked against the montage); the
# fractional part is whichever gives the tightest per-digit clusters.
TIMER_OFF_INT = 2
def learn(frac):
    acc = {d: [] for d in range(10)}
    for i, f in enumerate(F):
        t = i / FPS
        if not (TRAIN[0] <= t < TRAIN[1]):
            continue
        x = t - TIMER_OFF_INT - frac
        if 0.2 < x % 1 < 0.8:
            acc[int(x) % 10].append(norm(patch(f, *TIMER_UNITS)))
    T = {d: np.mean(v, 0) for d, v in acc.items() if v}
    spread = np.mean([np.mean([(p - T[d]) ** 2 for p in v]) for d, v in acc.items() if v])
    return spread, T
spread, T = min((learn(fr / 10) for fr in range(1, 11)), key=lambda x: x[0])
T = [(d, norm(t)) for d, t in sorted(T.items())]
if "--montage" in sys.argv:
    m = np.hstack([(t - t.min()) / (np.ptp(t) + 1e-6) * 255 for _, t in T]).astype(np.uint8)
    open(sys.argv[sys.argv.index("--montage") + 1], "wb").write(b"P5 %d %d 255\n" % (m.shape[1], m.shape[0]) + m.tobytes())
    print("digits", [d for d, _ in T], "spread %.3f" % spread)

def read(img, cx, cy):
    best = (-1, None)
    for dx in (-3, -2, -1, 0, 1, 2, 3):
        for dy in (-3, -2, -1, 0, 1, 2, 3):
            raw = patch(img, cx, cy, dx, dy)
            if raw.max() < 170:
                continue
            p = norm(raw)
            for d, tpl in T:
                s = sim(p, tpl)
                if s > best[0]:
                    best = (s, d)
    return best

def number(img, cells, row, optional=()):
    """cells: list of (col, weight). Returns value or None if any required digit is unsure."""
    v = 0.0
    for c, w in cells:
        s, d = read(img, colx(c), ROW[row])
        if d is None or s < 0.6:
            if c in optional:
                continue
            return None
        v += d * w
    return v

with open(out, "w") as fo:
    fo.write("t,rssi_dbm,throttle,volt,amps\n")
    for i, f in enumerate(F):
        r = number(f, [(3, 10), (4, 1)], "rssi")
        th = number(f, [(23, 100), (24, 10), (25, 1)], "thr", optional=(23, 24))
        v = number(f, [(2, 1), (4, .1), (5, .01)], "volt")
        a = number(f, [(1, 10), (2, 1), (4, .1), (5, .01)], "bot", optional=(1,))
        fmt = lambda x, p: "" if x is None else f"{x:.{p}f}"
        fo.write(f"{i/FPS:.1f},{'' if r is None else -int(r)},{fmt(th,0)},{fmt(v,2)},{fmt(a,2)}\n")
