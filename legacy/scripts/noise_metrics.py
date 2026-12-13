"""Per-frame analog noise metrics for an FPV DVR clip.

Usage: uv run --with numpy scripts/noise_metrics.py CLIP OUT.csv [FPS]

Decodes with ffmpeg (yuv420p, native 720x480) and writes one row per frame:
  t        seconds
  luma_hf  mean |horizontal 2nd difference| of luma, snow raises it
  chroma_hf mean |horizontal 2nd difference| of U and V, rainbow speckle raises it
  sat      mean chroma magnitude, drops to ~0 when colour burst is lost
  rowjit   mean |row - row above| minus the same at 2-row spacing, line tearing raises it
Only the picture band between the OSD rows is measured, so OSD text does not
count as high-frequency detail. (The OSD is burned in on the craft, before the
video transmitter, so it breaks up along with the picture.)
"""
import subprocess, sys
import numpy as np

clip, out = sys.argv[1], sys.argv[2]
fps = sys.argv[3] if len(sys.argv) > 3 else "30"
W, H = 720, 480
cmd = ["ffmpeg", "-v", "error", "-i", clip, "-vf", f"fps={fps}", "-pix_fmt", "yuv420p", "-f", "rawvideo", "-"]
p = subprocess.Popen(cmd, stdout=subprocess.PIPE)
fsz = W * H * 3 // 2
y0, y1 = 70, 330  # picture band clear of OSD text
n = 0
with open(out, "w") as f:
    f.write("t,luma_hf,chroma_hf,sat,rowjit\n")
    while True:
        buf = p.stdout.read(fsz)
        if len(buf) < fsz:
            break
        a = np.frombuffer(buf, np.uint8)
        Y = a[: W * H].reshape(H, W)[y0:y1].astype(np.float32)
        U = a[W * H : W * H * 5 // 4].reshape(H // 2, W // 2)[y0 // 2 : y1 // 2].astype(np.float32) - 128
        V = a[W * H * 5 // 4 :].reshape(H // 2, W // 2)[y0 // 2 : y1 // 2].astype(np.float32) - 128
        d2 = lambda x: np.abs(x[:, 2:] - 2 * x[:, 1:-1] + x[:, :-2]).mean()
        luma_hf = d2(Y)
        chroma_hf = (d2(U) + d2(V)) / 2
        sat = np.hypot(U, V).mean()
        rowjit = np.abs(Y[1:] - Y[:-1]).mean() - 0.5 * np.abs(Y[2:] - Y[:-2]).mean()
        f.write(f"{n/float(fps):.4f},{luma_hf:.3f},{chroma_hf:.3f},{sat:.3f},{rowjit:.3f}\n")
        n += 1
