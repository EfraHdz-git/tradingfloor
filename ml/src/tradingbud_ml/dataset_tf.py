"""Round 2 dataset: events on 4-hour or daily bars built from hourly candles.

Signals and features come from the H4/D bars (same causal code as round 1).
Each trade enters at the first hourly open after the signal bar closes and is
walked through the hourly candles, so the order in which stop and target are
hit is known to the hour. Costs: spread plus overnight funding.
See docs/training-protocol.md, "Round 2 protocol".
"""

from __future__ import annotations

import numpy as np
import pandas as pd

from tradingbud_ml.dataset import SPREAD, WARMUP, features_at, indicators, simulate

FUNDING_PER_DAY = 0.0002  # 0.02% of notional per day held (assumed)
MAX_GAP = pd.Timedelta(hours=80)

TIMEFRAMES = {
    "H4": {"freq": "4h", "min_hourly": 3},
    "D": {"freq": "1D", "min_hourly": 12},
}
EXITS = {
    "H4": {"x15": (1.0, 1.5, 18), "x20": (1.0, 2.0, 30), "x30": (1.0, 3.0, 48)},
    "D": {"x15": (1.0, 1.5, 10), "x20": (1.0, 2.0, 15), "x30": (1.0, 3.0, 30)},
}


def resample(h1: pd.DataFrame, tf: str) -> pd.DataFrame:
    """Aggregate hourly bars into UTC buckets; drop thin buckets."""
    spec = TIMEFRAMES[tf]
    g = h1.assign(bucket=h1.ts.dt.floor(spec["freq"])).groupby("bucket")
    bars = g.agg(open=("open", "first"), high=("high", "max"), low=("low", "min"),
                 close=("close", "last"), volume=("volume", "sum"), n=("ts", "size"),
                 last_ts=("ts", "max")).reset_index().rename(columns={"bucket": "ts"})
    bars = bars[bars.n >= spec["min_hourly"]].reset_index(drop=True)
    bars["closes_at"] = bars.last_ts + pd.Timedelta(hours=1)
    return bars


def daily_decision(ind: dict, i: int) -> list[tuple[str, int, dict]]:
    """Variant C: long and short are candidates on every bar, compact features."""
    cl, a = ind["cl"], ind["atr"][i]
    if i < 21 or not np.isfinite(a) or a <= 0:
        return []
    width = ind["bbu"][i] - ind["bbl"][i]
    x = {
        "ret_1": (cl[i] - cl[i - 1]) / a, "ret_5": (cl[i] - cl[i - 5]) / a,
        "ret_20": (cl[i] - cl[i - 20]) / a, "rsi": ind["rsi"][i], "adx": ind["adx"][i],
        "di_spread": ind["pdi"][i] - ind["mdi"][i],
        "dist_ema21": (cl[i] - ind["e21"][i]) / a, "dist_ema50": (cl[i] - ind["e50"][i]) / a,
        "bb_pos": (cl[i] - ind["bbl"][i]) / width if width > 0 else np.nan,
        "atr_pct": a / cl[i],
    }
    return [("DAILY", 1, {**x, "is_long": 1.0}), ("DAILY", -1, {**x, "is_long": 0.0})]


def build(candles: pd.DataFrame, instrument: str, tf: str, candidates=features_at) -> pd.DataFrame:
    h1 = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    bars = resample(h1, tf)
    ind = indicators(bars, instrument)

    h_ts = h1.ts.to_numpy()
    h_op, h_hi, h_lo, h_cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    b_ts = bars.ts.to_numpy()
    spread = SPREAD[instrument]
    rows = []
    for i in range(WARMUP, len(bars) - 1):
        a = ind["atr"][i]
        if not np.isfinite(a) or a <= 0:
            continue
        evs = candidates(ind, i)
        if not evs:
            continue
        j0 = int(np.searchsorted(h_ts, bars.closes_at[i].to_datetime64()))
        if j0 >= len(h1):
            continue
        entry = h_op[j0]
        for event_type, d, x in evs:
            row = {"ts": pd.Timestamp(b_ts[i]), "closes_at": bars.closes_at[i], "bar": i,
                   "event": event_type, "dir": d, "atr": a, **x}
            for name, (stop_atr, target_atr, horizon) in EXITS[tf].items():
                r, held = np.nan, np.nan
                if i + 1 + horizon < len(bars):
                    j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + horizon]))
                    window = h_ts[j0:j1]
                    gaps_ok = len(window) > 1 and np.diff(window).max() <= MAX_GAP.to_timedelta64()
                    if gaps_ok:
                        stop_dist = stop_atr * a
                        r, k = simulate(entry, d, stop_dist, target_atr * a,
                                        h_hi[j0:j1], h_lo[j0:j1], h_cl[j0:j1], spread)
                        exit_time = h_ts[j0 + k - 1] + np.timedelta64(1, "h")
                        days = (exit_time - h_ts[j0]) / np.timedelta64(1, "D")
                        r -= FUNDING_PER_DAY * entry / stop_dist * days
                        # busy until the signal-timeframe bar in which the trade exits
                        held = int(np.searchsorted(b_ts, exit_time, side="right") - 1 - i)
                row[f"r_{name}"], row[f"bars_{name}"] = r, held
            rows.append(row)
    df = pd.DataFrame(rows)
    df["year"] = df.ts.dt.year
    return df
