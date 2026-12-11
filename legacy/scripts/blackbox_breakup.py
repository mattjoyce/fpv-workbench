#!/usr/bin/env python3
"""Line a decoded Betaflight blackbox log up with a DVR clip and test video
breakup against what the craft was doing.

Usage:
  blackbox_breakup.py LOG.csv NOISE.csv OSD.csv OUT_BINS.csv [--from S] [--to S]

LOG.csv    blackbox_decode output (--unit-rotation raw --unit-vbat V --unit-amperage A)
NOISE.csv  per-frame metrics from noise_metrics.py
OSD.csv    OSD readings from osd_read.py, used only to find the time offset
OUT_BINS   half-second bins with breakup fraction and blackbox values

--from/--to limit the statistics to a video-time window (default 10 to 202 s).
"""
import argparse

import numpy as np
import pandas as pd
from scipy.stats import spearmanr

BIN = 0.5
LUMA_HF_MAX = 50  # same thresholds as the lab notes
SAT_MIN = 4


def load_log(path):
    d = pd.read_csv(path, skipinitialspace=True)
    t = (d["time (us)"].values - d["time (us)"].values[0]) / 1e6
    # Betaflight logs x, y, z of the attitude quaternion scaled to 32767, w >= 0.
    x, y, z = (d[f"imuQuaternion[{i}]"].values / 32767.0 for i in range(3))
    w = np.sqrt(np.clip(1 - x * x - y * y - z * z, 0, 1))
    gyro = d[[f"gyroADC[{i}]" for i in range(3)]].values.astype(float)
    acc = d[[f"accSmooth[{i}]" for i in range(3)]].values / 2048.0
    return pd.DataFrame(
        {
            "log_t": t,
            "throttle": (d["rcCommand[3]"].values - 1000) / 10.0,
            "amps": d["amperageLatest (A)"].values,
            "volts": d["vbatLatest (V)"].values,
            "rssi": d["rssi"].values,
            "roll": np.degrees(np.arctan2(2 * (w * x + y * z), 1 - 2 * (x * x + y * y))),
            # positive is nose down, checked against the horizon in DVR frames
            "pitch": np.degrees(np.arcsin(np.clip(2 * (w * y - z * x), -1, 1))),
            "yaw": np.degrees(np.arctan2(2 * (w * z + x * y), 1 - 2 * (y * y + z * z))),
            "tilt": np.degrees(np.arccos(np.clip(1 - 2 * (x * x + y * y), -1, 1))),
            "gyro_rate": np.sqrt((gyro**2).sum(1)),
            "g_force": np.sqrt((acc**2).sum(1)),
            "rpm": d[[f"eRPM[{i}]" for i in range(4)]].values.mean(1) * 100 / 6,  # 12 poles
        }
    )


def find_offset(log, osd):
    """Video time minus log time, from the best match of OSD throttle to logged throttle."""
    grid = np.arange(0, log.log_t.iloc[-1], 0.1)
    smooth = log.throttle.rolling(80, center=True, min_periods=1).mean().values
    thr = np.interp(grid, log.log_t, smooth)
    best = (-2, 0.0)
    for lag in np.arange(-10, 20, 0.1):
        lt = osd.t.values - lag
        ok = (lt > 0) & (lt < grid[-1]) & osd.throttle.notna().values
        if ok.sum() < 200:
            continue
        r = np.corrcoef(np.interp(lt[ok], grid, thr), osd.throttle.values[ok])[0, 1]
        best = max(best, (r, lag))
    return best[1], best[0]


def shift_p(bad, key, rng, n=2000):
    """Circular-shift permutation test. Breakup comes in runs, so a plain
    chi-square would overstate significance. Shifting keeps the runs intact."""

    def stat(b):
        g = pd.DataFrame({"b": b, "k": key}).groupby("k").b
        return ((g.mean() - b.mean()) ** 2 * g.size()).sum()

    obs = stat(bad)
    shifts = rng.integers(150, len(bad) - 150, n)
    return float(np.mean([stat(np.roll(bad, s)) >= obs for s in shifts]))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("log"), ap.add_argument("noise"), ap.add_argument("osd"), ap.add_argument("out")
    ap.add_argument("--from", dest="t0", type=float, default=10)
    ap.add_argument("--to", dest="t1", type=float, default=202)
    a = ap.parse_args()

    log = load_log(a.log)
    lag, r = find_offset(log, pd.read_csv(a.osd))
    log["t"] = log.log_t + lag
    print(f"arm at video time {lag:.1f} s (throttle match r={r:.2f}), disarm at {log.t.iloc[-1]:.1f} s")

    noise = pd.read_csv(a.noise)
    noise["bad"] = ((noise.luma_hf > LUMA_HF_MAX) | (noise.sat < SAT_MIN)).astype(float)

    log["bin"] = (log.t // BIN).astype(int)
    noise["bin"] = (noise.t // BIN).astype(int)
    cols = ["throttle", "amps", "volts", "rssi", "roll", "pitch", "tilt", "gyro_rate", "g_force", "rpm"]
    bins = noise.groupby("bin").agg(breakup=("bad", "mean")).join(log.groupby("bin")[cols].mean(), how="inner")
    bins.insert(0, "t", bins.index * BIN)
    bins.round(3).to_csv(a.out, index=False)

    sel = bins[(bins.t >= a.t0) & (bins.t < a.t1)]
    print(f"\n{len(sel)} bins from {a.t0:g} to {a.t1:g} s, {100 * sel.breakup.mean():.1f}% of frames broken up")
    print("Spearman correlation with breakup fraction:")
    for c in cols:
        v = sel[c].abs() if c == "roll" else sel[c]
        rho, p = spearmanr(sel.breakup, v)
        print(f"  {c + (' (abs)' if c == 'roll' else ''):12s} {rho:+.2f}  p={p:.2f}")

    fr = noise[(noise.t >= a.t0) & (noise.t < a.t1)].reset_index(drop=True)
    for c in ("tilt", "throttle"):
        fr[c] = np.interp(fr.t, log.t, log[c])
    fr["heading"] = np.degrees(np.interp(fr.t, log.t, np.unwrap(np.radians(log.yaw)))) % 360
    rng = np.random.default_rng(1)
    for name, key, labels in (
        ("tilt", np.minimum(fr.tilt // 15, 5), lambda k: f"{int(k * 15)} to {int(k * 15 + 15)} deg" if k < 5 else "75 deg and up"),
        ("heading", fr.heading // 45, lambda k: f"{int(k * 45)} to {int(k * 45 + 45)} deg"),
        ("throttle", np.minimum(fr.throttle // 15, 3), lambda k: f"{int(k * 15)} to {int(k * 15 + 15)}" if k < 3 else "45 and up"),
    ):
        key = np.asarray(key)
        print(f"\nBreakup by {name} (shift test p={shift_p(fr.bad.values, key, rng):.2f}):")
        g = pd.DataFrame({"b": fr.bad, "k": key}).groupby("k").b
        for k, n, m in zip(g.size().index, g.size(), g.mean()):
            print(f"  {labels(k):16s} {n / 30:6.1f} s  {100 * m:4.1f}%")


if __name__ == "__main__":
    main()
