#!/usr/bin/env python3
"""Pair EdgeTX radio logs with decoded blackbox logs and check the sticks agree.

Usage: radio_bbl_match.py <RadioLogs dir> <decoded blackbox csv dir>

Radio logs that never armed (every FM value ends in "!") are skipped. The rest
are paired in order with btfl_NNN.01.csv files. For each pair the blackbox clock
(us since FC power-on) is placed on the radio clock by the shift that best
matches radio CH3 (throttle, us) to rcCommand[3]; searched within 3 s of
"blackbox first frame = radio first row". Then each axis is compared:
radio CH1..CH4 (AETR, us) against rcCommand[0..3] interpolated at the radio
sample times. Reports correlation, least-squares gain and offset, residual RMS.
"""
import csv, sys, glob, os
from datetime import datetime
import numpy as np

AXES = [("roll", "CH1(us)", 0), ("pitch", "CH2(us)", 1), ("yaw", "CH4(us)", 2), ("throttle", "CH3(us)", 3)]


def radio_logs(d):
    out = []
    for f in sorted(glob.glob(os.path.join(d, "*.csv"))):
        rows = list(csv.DictReader(open(f)))
        if not rows or all(r["FM"].endswith("!") for r in rows):
            continue
        t = np.array([datetime.strptime(r["Date"] + " " + r["Time"], "%Y-%m-%d %H:%M:%S.%f").timestamp() for r in rows])
        ch = {c: np.array([float(r[c]) for r in rows]) for _, c, _ in AXES}
        out.append((os.path.basename(f), t, ch))
    return out


def bbl(f):
    with open(f) as fh:
        hdr = [h.strip() for h in fh.readline().split(",")]
        data = np.loadtxt(fh, delimiter=",", usecols=[hdr.index("time (us)")] + [hdr.index(f"rcCommand[{i}]") for i in range(4)])
    return data[:, 0] / 1e6, data[:, 1:]


def corr(a, b):
    if a.std() == 0 or b.std() == 0:
        return float("nan")
    return float(np.corrcoef(a, b)[0, 1])


def main(rdir, bdir):
    radios = radio_logs(rdir)
    bbls = sorted(glob.glob(os.path.join(bdir, "btfl_*.01.csv")))
    print(f"{len(radios)} armed radio logs, {len(bbls)} blackbox logs")
    last_s = None
    for (rname, rt, ch), bf in zip(radios, bbls):
        bt, rc = bbl(bf)
        base = rt[0] - bt[0]  # bbl time + shift = radio epoch time
        thr = ch["CH3(us)"]
        best = None
        for d in np.arange(-3.0, 3.0001, 0.01):
            s = base + d
            m = (rt >= bt[0] + s) & (rt <= bt[-1] + s)
            if m.sum() < 10:
                continue
            b = np.interp(rt[m] - s, bt, rc[:, 3])
            c = corr(thr[m], b)
            score = c if not np.isnan(c) else -np.mean(np.abs(thr[m] - b))
            if best is None or score > best[0]:
                best = (score, d)
        d = best[1]
        s = base + d
        # A log with the throttle held still (turtle, or armed and left) has
        # nothing to align on: keep the last good power-on time when the arm
        # times agree with it to within 2 s (same battery, same FC clock).
        if thr.std() < 20 and last_s is not None and abs((base - last_s)) < 2:
            s = last_s
            how = "power-on from previous log (throttle still)"
        elif thr.std() < 20:
            # Nothing to fit and no earlier power-on to borrow: take the
            # blackbox's first frame as the radio log's first row.
            s = base
            how = "first frame = first radio row (throttle still)"
            last_s = s
        else:
            how = "aligned on throttle"
            last_s = s
        m = (rt >= bt[0] + s) & (rt <= bt[-1] + s)
        arm = datetime.fromtimestamp(bt[0] + s).strftime("%H:%M:%S.%f")[:-4]
        print(f"\n{rname} <-> {os.path.basename(bf)}  bbl {bt[-1]-bt[0]:.1f} s, radio {rt[-1]-rt[0]:.1f} s, "
              f"first bbl frame at radio {arm}, power-on at radio {datetime.fromtimestamp(s).strftime('%H:%M:%S.%f')[:-4]}, "
              f"{m.sum()} overlapping radio rows, {how}")
        print(f"  {'axis':8} {'corr':>7} {'gain':>7} {'offset':>8} {'rms us':>7} {'max us':>7}")
        for name, c, i in AXES:
            x = ch[c][m]
            y = np.interp(rt[m] - s, bt, rc[:, i])
            if name == "yaw":
                y = -y  # Betaflight's rcCommand yaw sign is the reverse of the stick
            if name != "throttle":
                y = y + 1500
            r = corr(x, y)
            if x.std() > 0:
                g, o = np.polyfit(x, y, 1)
            else:
                g, o = float("nan"), float(np.mean(y - x))
            res = y - x
            print(f"  {name:8} {r:7.4f} {g:7.3f} {o:8.1f} {np.sqrt(np.mean(res**2)):7.1f} {np.max(np.abs(res)):7.1f}")


if __name__ == "__main__":
    main(*sys.argv[1:3])
