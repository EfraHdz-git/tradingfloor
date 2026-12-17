"""Why do trades lose? Re-simulate every event hour by hour and record how each
trade ended, how long it lasted and how far it went in our favour first.

    python scripts/exit_analysis.py

R = stop distance. MFE = maximum favourable excursion before the exit, in R.
Costs (spread, and funding on H4/D) are reported separately from price movement.
"""

from __future__ import annotations

import warnings
from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset, dataset_tf

ML = Path(__file__).resolve().parents[1]

CASES = [  # instrument, timeframe, events file, exit name
    ("US100", "H1", "events_US100.parquet", "b15"),
    ("NATURALGAS", "H1", "events_NATURALGAS.parquet", "b15"),
    ("US100", "H4", "events_US100_H4.parquet", "x20"),
    ("NATURALGAS", "H4", "events_NATURALGAS_H4.parquet", "x20"),
    ("US100", "D", "events_US100_D.parquet", "x20"),
    ("NATURALGAS", "D", "events_NATURALGAS_D.parquet", "x20"),
]


def walk(entry, d, stop_dist, target_dist, hi, lo, cl):
    """Hour-by-hour path. Returns outcome, hours, MFE and MAE (in R, before costs)."""
    stop, target = entry - d * stop_dist, entry + d * target_dist
    mfe = mae = 0.0
    for k in range(len(hi)):
        fav = (hi[k] - entry) if d == 1 else (entry - lo[k])
        adv = (entry - lo[k]) if d == 1 else (hi[k] - entry)
        if (d == 1 and lo[k] <= stop) or (d == -1 and hi[k] >= stop):
            return "stop", k + 1, mfe, 1.0, -1.0
        if (d == 1 and hi[k] >= target) or (d == -1 and lo[k] <= target):
            return "target", k + 1, target_dist / stop_dist, mae, target_dist / stop_dist
        mfe = max(mfe, fav / stop_dist)
        mae = max(mae, adv / stop_dist)
    gross = d * (cl[-1] - entry) / stop_dist
    return ("timeout_win" if gross > 0 else "timeout_loss"), len(hi), mfe, mae, gross


def analyse(instrument, tf, fname, exit_name, candles):
    ev = pd.read_parquet(ML / "data" / fname)
    ev = ev[(ev.ts >= "2018-01-01") & ev[f"r_{exit_name}"].notna()]
    h1 = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    h_ts = h1.ts.to_numpy()
    op, hi, lo, cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    if tf == "H1":
        spec = dataset.EXITS[exit_name]
        stop_atr, target_atr, horizon = spec["stop_atr"], spec["target_atr"], spec["horizon"]
    else:
        stop_atr, target_atr, horizon = dataset_tf.EXITS[tf][exit_name]
        bars = dataset_tf.resample(h1, tf)
        b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    rows = []
    for e in ev.itertuples():
        i, d, a = int(e.bar), int(e.dir), e.atr
        if tf == "H1":
            j0, j1 = i + 1, i + 1 + horizon
        else:
            j0 = int(np.searchsorted(h_ts, closes[i]))
            j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + horizon]))
        if j1 > len(h1) or j0 >= j1:
            continue
        outcome, hours, mfe, mae, gross = walk(op[j0], d, stop_atr * a, target_atr * a,
                                               hi[j0:j1], lo[j0:j1], cl[j0:j1])
        net = getattr(e, f"r_{exit_name}")
        rows.append({"outcome": outcome, "hours": hours, "mfe": mfe, "mae": mae,
                     "gross": gross, "net": net, "cost": gross - net, "dir": d})
    return pd.DataFrame(rows)


def report(df: pd.DataFrame, label: str) -> None:
    n = len(df)
    losers = df[df.net <= 0]
    stops = df[df.outcome == "stop"]
    share = df.outcome.value_counts(normalize=True).mul(100).round(0).to_dict()
    print(f"\n=== {label}: {n:,} trades, net {df.net.mean():+.3f}R, gross {df.gross.mean():+.3f}R, "
          f"cost {df.cost.mean():.3f}R per trade")
    print("   how trades end (%):", share)
    print(f"   losers: {len(losers) / n:.0%} of trades. Of the stop-outs ({len(stops):,}):")
    for lo_, hi_, name in ((0, 0.25, "never got going (MFE < 0.25R)"),
                           (0.25, 0.5, "small run (0.25-0.5R)"),
                           (0.5, 1.0, "in profit then gave back (0.5-1R)"),
                           (1.0, 99, "well in profit then gave back (>= 1R)")):
        m = (stops.mfe >= lo_) & (stops.mfe < hi_)
        print(f"     {name:42s} {m.mean():5.0%}  median hours to stop {stops[m].hours.median():.0f}")
    early = (stops.hours <= max(4, stops.hours.quantile(0.25)))
    print(f"   stop-outs within the first 4 hours: {(stops.hours <= 4).mean():.0%}; "
          f"median hours to stop {stops.hours.median():.0f}, to target "
          f"{df[df.outcome == 'target'].hours.median():.0f}")
    tl = df[df.outcome == "timeout_loss"]
    if len(tl):
        print(f"   timeouts closed at a loss: {len(tl) / n:.0%}; their median MFE {tl.mfe.median():.2f}R")
    gave = df[(df.mfe >= 1.0) & (df.net <= 0)]
    print(f"   all trades that reached +1R and still ended at a loss: {len(gave) / n:.0%}")
    del early


def main():
    candles = pd.read_parquet(ML / "data/candles.parquet")
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        for instrument, tf, fname, exit_name in CASES:
            df = analyse(instrument, tf, fname, exit_name, candles)
            report(df, f"{instrument} {tf} exit {exit_name}")


if __name__ == "__main__":
    main()
