"""Download public natural gas fundamentals (no API keys needed).

- EIA weekly storage history: https://ir.eia.gov/ngs/ngshistory.xls
- Daily mean temperature 2008+ for major gas-demand cities: Open-Meteo archive API

Writes ml/data/external/ (git-ignored). Parsed as data only.

    python scripts/fetch_fundamentals.py
"""

from __future__ import annotations

import json
import urllib.request
from pathlib import Path

import pandas as pd

OUT = Path(__file__).resolve().parents[1] / "data/external"
CITIES = {
    "new_york": (40.71, -74.01), "chicago": (41.88, -87.63), "boston": (42.36, -71.06),
    "philadelphia": (39.95, -75.17), "detroit": (42.33, -83.05), "atlanta": (33.75, -84.39),
    "houston": (29.76, -95.37), "dallas": (32.78, -96.80),
}


def fetch(url: str) -> bytes:
    req = urllib.request.Request(url, headers={"User-Agent": "tradingbud-research"})
    with urllib.request.urlopen(req, timeout=120) as r:
        return r.read()


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    (OUT / "eia_ngs_history.xls").write_bytes(fetch("https://ir.eia.gov/ngs/ngshistory.xls"))

    end = pd.Timestamp.now(tz="UTC").date() - pd.Timedelta(days=3)
    frames = []
    for name, (lat, lon) in CITIES.items():
        url = ("https://archive-api.open-meteo.com/v1/archive?"
               f"latitude={lat}&longitude={lon}&start_date=2008-01-01&end_date={end}"
               "&daily=temperature_2m_mean&timezone=UTC")
        d = json.loads(fetch(url))["daily"]
        frames.append(pd.DataFrame({"date": pd.to_datetime(d["time"]), "city": name,
                                    "temp_c": d["temperature_2m_mean"]}))
        print(f"{name}: {len(d['time'])} days")
    pd.concat(frames).to_parquet(OUT / "weather_daily.parquet", index=False)


if __name__ == "__main__":
    main()
