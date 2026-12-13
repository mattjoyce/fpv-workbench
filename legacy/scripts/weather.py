#!/usr/bin/env python3
"""Fetch hourly weather for a flying spot and day from Open-Meteo and save it as CSV.

Usage:
  weather.py LAT LON YYYY-MM-DD OUT.csv [--tz Australia/Sydney]

LAT and LON are decimal degrees, south and west negative.

Open-Meteo returns weather model output for the grid cell nearest the point,
not a measurement at the field. The script prints which cell it used. Days
within the last 90 use the forecast API, older days the archive API (ERA5 and
similar reanalysis, coarser and available a few days after the date).
No API key is needed. Source: https://github.com/open-meteo/open-meteo
"""
import argparse
import csv
import datetime
import json
import urllib.parse
import urllib.request

HOURLY = [
    "temperature_2m",
    "relative_humidity_2m",
    "dew_point_2m",
    "precipitation",
    "weather_code",
    "cloud_cover",
    "cloud_cover_low",
    "surface_pressure",
    "wind_speed_10m",
    "wind_direction_10m",
    "wind_gusts_10m",
]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("lat", type=float), ap.add_argument("lon", type=float)
    ap.add_argument("date"), ap.add_argument("out")
    ap.add_argument("--tz", default="Australia/Sydney")
    a = ap.parse_args()

    age = (datetime.date.today() - datetime.date.fromisoformat(a.date)).days
    host = "api.open-meteo.com/v1/forecast" if age <= 90 else "archive-api.open-meteo.com/v1/archive"
    query = urllib.parse.urlencode(
        {
            "latitude": a.lat,
            "longitude": a.lon,
            "start_date": a.date,
            "end_date": a.date,
            "timezone": a.tz,
            "wind_speed_unit": "kmh",
            "hourly": ",".join(HOURLY),
            "daily": "sunrise,sunset",
        }
    )
    url = f"https://{host}?{query}"
    with urllib.request.urlopen(url, timeout=30) as r:
        d = json.load(r)

    h, units = d["hourly"], d["hourly_units"]
    cols = ["time"] + HOURLY
    with open(a.out, "w", newline="") as f:
        w = csv.writer(f)
        w.writerow([c if c == "time" else f"{c} ({units[c]})" for c in cols])
        w.writerows(zip(*(h[c] for c in cols)))

    print(f"source      {host}")
    print(f"asked for   {a.lat:.5f}, {a.lon:.5f}")
    print(f"grid cell   {d['latitude']:.5f}, {d['longitude']:.5f}, elevation {d['elevation']:.0f} m")
    print(f"timezone    {d['timezone']} ({d['timezone_abbreviation']})")
    print(f"sunrise     {d['daily']['sunrise'][0][11:]}   sunset {d['daily']['sunset'][0][11:]}")
    print(f"wrote       {len(h['time'])} hours to {a.out}")


if __name__ == "__main__":
    main()
