"""Download intraday candles from the Capital.com API.

Credentials come only from environment variables or ml/.env (git-ignored), never
from code or other systems:

    CAPITAL_API_KEY=...        # Settings > API integrations > Generate new key
    CAPITAL_IDENTIFIER=...     # login email
    CAPITAL_PASSWORD=...       # the API key's custom password
    CAPITAL_ENV=demo           # demo or live (demo is enough for price history)

    python scripts/fetch_capital.py --epic US100 --epic US500 --resolution MINUTE_15

Writes data/capital/<EPIC>_<RESOLUTION>.parquet (mid prices). Secrets are never
printed or logged.
"""

from __future__ import annotations

import argparse
import os
import time
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pandas as pd
import requests

ML = Path(__file__).resolve().parents[1]
HOSTS = {"demo": "https://demo-api-capital.backend-capital.com",
         "live": "https://api-capital.backend-capital.com"}
ALIASES = {"US100": ["US100", "NAS100"], "US500": ["US500", "SPX500"]}  # rename history
CHUNK_DAYS = {"MINUTE": 0.6, "MINUTE_5": 3, "MINUTE_15": 10, "MINUTE_30": 20, "HOUR": 40}


def load_env() -> None:
    env = ML / ".env"
    if env.exists():
        for line in env.read_text(encoding="utf-8").splitlines():
            if "=" in line and not line.lstrip().startswith("#"):
                k, v = line.split("=", 1)
                os.environ.setdefault(k.strip(), v.strip())


class Capital:
    def __init__(self) -> None:
        missing = [k for k in ("CAPITAL_API_KEY", "CAPITAL_IDENTIFIER", "CAPITAL_PASSWORD")
                   if not os.environ.get(k)]
        if missing:
            raise SystemExit(f"Missing {', '.join(missing)} (set them in ml/.env)")
        self.host = HOSTS[os.environ.get("CAPITAL_ENV", "demo")]
        self.s = requests.Session()
        self.login()

    def login(self) -> None:
        r = self.s.post(f"{self.host}/api/v1/session",
                        headers={"X-CAP-API-KEY": os.environ["CAPITAL_API_KEY"]},
                        json={"identifier": os.environ["CAPITAL_IDENTIFIER"],
                              "password": os.environ["CAPITAL_PASSWORD"]}, timeout=30)
        if r.status_code != 200 or "CST" not in r.headers:
            raise SystemExit(f"Capital.com login failed: HTTP {r.status_code}")
        self.s.headers.update({"CST": r.headers["CST"],
                               "X-SECURITY-TOKEN": r.headers["X-SECURITY-TOKEN"]})

    def prices(self, epic: str, resolution: str, start: datetime, end: datetime) -> list[dict]:
        params = {"resolution": resolution, "max": 1000,
                  "from": start.strftime("%Y-%m-%dT%H:%M:%S"),
                  "to": end.strftime("%Y-%m-%dT%H:%M:%S")}
        for attempt in range(4):
            r = self.s.get(f"{self.host}/api/v1/prices/{epic}", params=params, timeout=30)
            if r.status_code == 401:
                self.login()
                continue
            if r.status_code == 429:
                time.sleep(2 ** attempt)
                continue
            if r.status_code != 200:
                return []
            return r.json().get("prices", [])
        return []


def mid(p: dict, k: str) -> float:
    return (p[k]["bid"] + p[k]["ask"]) / 2


def fetch(cap: Capital, epic: str, resolution: str, since: datetime) -> pd.DataFrame:
    chunk = timedelta(days=CHUNK_DAYS[resolution])
    rows, end, empty = [], datetime.now(UTC).replace(tzinfo=None), 0
    while end > since and empty < 6:  # walk backwards until history runs out
        start = max(end - chunk, since)
        batch = cap.prices(epic, resolution, start, end)
        empty = 0 if batch else empty + 1
        for p in batch:
            rows.append({"ts": pd.Timestamp(p["snapshotTimeUTC"]), "open": mid(p, "openPrice"),
                         "high": mid(p, "highPrice"), "low": mid(p, "lowPrice"),
                         "close": mid(p, "closePrice"), "volume": p.get("lastTradedVolume")})
        end = start
        time.sleep(0.15)
    df = pd.DataFrame(rows).drop_duplicates("ts").sort_values("ts").reset_index(drop=True)
    return df


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--epic", action="append", required=True)
    ap.add_argument("--resolution", default="MINUTE_15", choices=list(CHUNK_DAYS))
    ap.add_argument("--since", default="2018-01-01")
    a = ap.parse_args()
    load_env()
    cap = Capital()
    out = ML / "data/capital"
    out.mkdir(parents=True, exist_ok=True)
    since = datetime.fromisoformat(a.since)
    for epic in a.epic:
        for name in ALIASES.get(epic, [epic]):
            df = fetch(cap, name, a.resolution, since)
            if len(df):
                df.to_parquet(out / f"{epic}_{a.resolution}.parquet", index=False)
                print(f"{epic} ({name}) {a.resolution}: {len(df):,} candles, "
                      f"{df.ts.min():%Y-%m-%d} to {df.ts.max():%Y-%m-%d}")
                break
        else:
            print(f"{epic}: no data returned")


if __name__ == "__main__":
    main()
