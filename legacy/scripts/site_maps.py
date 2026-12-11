#!/usr/bin/env python3
"""Draw site maps for a flight: an Esri aerial and an OpenStreetMap street map, same box, with markers.

Usage:
  site_maps.py MARKERS.json OUT_DIR

MARKERS.json:
  {"box": [west, south, east, north],
   "markers": [{"label": "1 06:32", "lat": "<lat>", "lon": "<lon>", "kind": "photo", "heading_mag": 358},
               {"label": "P2 moved to", "lat": "<lat>", "lon": "<lon>", "kind": "pilot"}]}

kind "photo" draws a circle with a heading line (magnetic heading, converted to true with
DECLINATION). kind "pilot" draws a triangle.

Writes OUT_DIR/site_aerial.jpg and OUT_DIR/site_osm.png. The aerial comes from Esri World Imagery's
export endpoint, the street map from OSM tiles at zoom 18 (a handful of tiles, generic User-Agent).
Neither needs a key.
"""
import io
import json
import math
import sys
import urllib.request

from PIL import Image, ImageDraw, ImageFont

DECLINATION = 12.8  # Sydney, degrees east
UA = {"User-Agent": "fpv-site-map/1.0"}
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"


def fetch(url):
    return urllib.request.urlopen(urllib.request.Request(url, headers=UA), timeout=30).read()


def merc(lat):
    return math.log(math.tan(math.pi / 4 + math.radians(lat) / 2))


def aerial(box, width=1400):
    w, s, e, n = box
    height = round(width * (merc(n) - merc(s)) / math.radians(e - w))
    url = ("https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/export"
           f"?bbox={w},{s},{e},{n}&bboxSR=4326&imageSR=3857&size={width},{height}&format=jpg&f=image")
    return Image.open(io.BytesIO(fetch(url))).convert("RGB")


def osm(box, z=18):
    w, s, e, n = box
    def tile(lat, lon):
        k = 2 ** z
        return (lon + 180) / 360 * k, (1 - merc(lat) / math.pi) / 2 * k
    xa, ya = tile(n, w)
    xb, yb = tile(s, e)
    tx0, ty0 = int(xa), int(ya)
    im = Image.new("RGB", ((int(xb) - tx0 + 1) * 256, (int(yb) - ty0 + 1) * 256))
    for tx in range(tx0, int(xb) + 1):
        for ty in range(ty0, int(yb) + 1):
            t = Image.open(io.BytesIO(fetch(f"https://tile.openstreetmap.org/{z}/{tx}/{ty}.png")))
            im.paste(t, ((tx - tx0) * 256, (ty - ty0) * 256))
    return im.crop((int((xa - tx0) * 256), int((ya - ty0) * 256),
                    int((xb - tx0) * 256), int((yb - ty0) * 256))).convert("RGB")


def draw(im, box, markers, photo_col, pilot_col, outline, credit=None):
    w, s, e, n = box
    W, H = im.size
    size = max(14, W // 64)
    f = ImageFont.truetype(FONT, size)
    d = ImageDraw.Draw(im)
    def px(lat, lon):
        return (lon - w) / (e - w) * W, (merc(n) - merc(lat)) / (merc(n) - merc(s)) * H
    for m in markers:
        x, y = px(m["lat"], m["lon"])
        r = size * 0.5
        if m["kind"] == "photo":
            col = photo_col
            if "heading_mag" in m:
                a = math.radians(m["heading_mag"] + DECLINATION)
                L = size * 4
                d.line([x, y, x + L * math.sin(a), y - L * math.cos(a)], fill=col, width=4)
            d.ellipse([x - r, y - r, x + r, y + r], outline=col, width=4)
        else:
            col = pilot_col
            r *= 1.4
            d.polygon([(x, y - r * 1.3), (x - r, y + r * 0.8), (x + r, y + r * 0.8)], outline=col, width=4)
        d.text((x + r + 4, y - size / 2), m["label"], fill=col, font=f, stroke_width=3, stroke_fill=outline)
    m_per_px = (e - w) * 111320 * math.cos(math.radians((n + s) / 2)) / W
    bar = 50 / m_per_px
    d.line([20, H - 25, 20 + bar, H - 25], fill="white", width=6)
    d.text((20, H - 30 - size * 1.4), "50 m", fill="white", font=f, stroke_width=3, stroke_fill="black")
    d.text((W - size * 3, 15), "N ↑", fill="white", font=f, stroke_width=3, stroke_fill="black")
    if credit:
        d.text((W - d.textlength(credit, font=f) - 10, H - size * 1.6), credit, fill="black", font=f,
               stroke_width=2, stroke_fill="white")
    return im


def main():
    spec = json.load(open(sys.argv[1]))
    out = sys.argv[2].rstrip("/")
    box, markers = spec["box"], spec["markers"]
    draw(aerial(box), box, markers, "yellow", "cyan", "black").save(f"{out}/site_aerial.jpg", quality=88)
    draw(osm(box), box, markers, "red", "blue", "white",
         "© OpenStreetMap contributors").save(f"{out}/site_osm.png")
    print(f"wrote {out}/site_aerial.jpg and {out}/site_osm.png")


if __name__ == "__main__":
    main()
