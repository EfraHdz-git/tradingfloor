"""Rounds 10 and 11: intraday momentum (hourly, 11 instruments) and natural gas on
EIA storage days (15-minute). See docs/training-protocol.md.

    python scripts/intraday.py
"""

from __future__ import annotations

import sys
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
from strategy_scan import INSTRUMENTS, SPREAD

ML = Path(__file__).resolve().parents[1]
SPREAD = {**SPREAD, "GBPUSD": 0.00014}
CLOSE_HOUR_ET = {"US100": 16, "US500": 16, "EURUSD": 16, "GBPUSD": 16, "USDJPY": 16,
                 "AUDUSD": 16, "OIL_CRUDE": 14, "NATURALGAS": 14, "GOLD": 13, "SILVER": 13,
                 "COPPER": 13}


def to_et(df: pd.DataFrame) -> pd.DataFrame:
    et = df.ts.dt.tz_localize("UTC").dt.tz_convert("America/New_York")
    return df.assign(et=et, date=et.dt.date, hour=et.dt.hour, minute=et.dt.minute,
                     weekday=et.dt.weekday)


def momentum_trades(candles: pd.DataFrame, inst: str) -> pd.DataFrame:
    h = candles[(candles.epic == inst) & (candles.resolution == "HOUR")]
    h = to_et(h.sort_values("ts").drop_duplicates("ts"))
    c = CLOSE_HOUR_ET[inst]
    last = h[h.hour == c - 1].set_index("date")[["open", "close"]]   # the last hour bar
    last.columns = ["entry", "exit"]
    day = last.copy()
    day["prev_close"] = day.exit.shift(1)                             # previous session close
    day = day.dropna()
    day["signal"] = day.entry / day.prev_close - 1
    day["dir"] = np.sign(day.signal)
    spread_bps = SPREAD[inst] / day.entry * 1e4
    day["net_bps"] = day.dir * (day.exit / day.entry - 1) * 1e4 - spread_bps
    med = day.signal.abs().rolling(250, min_periods=100).median().shift(1)
    day["strong"] = day.signal.abs() > med
    day["year"] = pd.to_datetime(day.index).year
    day["instrument"] = inst
    return day.reset_index()


def stats(x: pd.Series, years: pd.Series) -> dict:
    n = len(x)
    if n < 20:
        return {"n": n}
    yearly = x.groupby(years).sum()
    return {"n": n, "mean_bps": round(x.mean(), 2),
            "t": round(x.mean() / x.std(ddof=1) * np.sqrt(n), 2),
            "hit%": round(100 * (x > 0).mean(), 1), "yrs_pos": int((yearly > 0).sum()),
            "yrs": len(yearly)}


def round10(candles: pd.DataFrame) -> None:
    allt = pd.concat([momentum_trades(candles, i) for i in INSTRUMENTS], ignore_index=True)
    rows = []
    for variant in ("all", "strong"):
        sub = allt if variant == "all" else allt[allt.strong]
        for inst, g in sub.groupby("instrument"):
            h, y26 = g[g.year <= 2025], g[g.year == 2026]
            rows.append({"variant": variant, "instrument": inst, **stats(h.net_bps, h.year),
                         "mean_2026": round(y26.net_bps.mean(), 2) if len(y26) else None})
        pooled = sub.groupby(["date", "year"]).net_bps.mean().reset_index()
        h, y26 = pooled[pooled.year <= 2025], pooled[pooled.year == 2026]
        rows.append({"variant": variant, "instrument": "POOLED", **stats(h.net_bps, h.year),
                     "mean_2026": round(y26.net_bps.mean(), 2)})
    t = pd.DataFrame(rows)
    t["pass"] = (t.t >= 2.5) & (t.yrs_pos >= 5)
    t.to_csv(ML / "data/walkforward/round10_results.csv", index=False)
    print("=== Round 10: intraday momentum (net of spread, basis points per trade, 2018-2025)")
    print(t.to_string(index=False))
    gross = allt.assign(g=allt.net_bps + SPREAD_BPS(allt))
    print("\nGross (before spread) mean bps by instrument, all days 2018-25:",
          gross[gross.year <= 2025].groupby("instrument").g.mean().round(2).to_dict())


def SPREAD_BPS(df: pd.DataFrame) -> pd.Series:
    return df.instrument.map(SPREAD) / df.entry * 1e4


def round11(candles: pd.DataFrame) -> None:
    m = candles[(candles.epic == "NATURALGAS") & (candles.resolution == "MINUTE_15")]
    m = to_et(m.sort_values("ts").drop_duplicates("ts"))
    key = m.hour * 100 + m.minute
    p1030 = m[key == 1030].set_index("date").open
    p1100 = m[key == 1100].set_index("date").open
    p1430 = m[key == 1415].set_index("date").close
    wd = m.drop_duplicates("date").set_index("date").weekday
    d = pd.DataFrame({"p1030": p1030, "p1100": p1100, "p1430": p1430, "weekday": wd}).dropna()
    d["dir"] = np.sign(d.p1100 / d.p1030 - 1)
    d["net"] = d.dir * (d.p1430 / d.p1100 - 1) * 1e4 - 0.005 / d.p1100 * 1e4
    d["year"] = pd.to_datetime(d.index).year
    d = d[d.weekday < 5]
    rows = []
    for name, g in (("Thursday (report day)", d[d.weekday == 3]),
                    ("other weekdays (control)", d[d.weekday != 3])):
        h, y26 = g[g.year <= 2025], g[g.year == 2026]
        rows.append({"days": name, **stats(h.net, h.year),
                     "mean_2026": round(y26.net.mean(), 2)})
    t = pd.DataFrame(rows)
    t.to_csv(ML / "data/walkforward/round11_results.csv", index=False)
    print("\n=== Round 11: natural gas, 10:30-11:00 ET move -> trade 11:00-14:30 ET "
          "(momentum; the fade is the mirror image)")
    print(t.to_string(index=False))


def main():
    pd.set_option("display.width", 200)
    candles = pd.read_parquet(ML / "data/candles.parquet")
    round10(candles)
    round11(candles)


if __name__ == "__main__":
    main()
