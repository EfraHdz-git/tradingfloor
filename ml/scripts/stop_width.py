"""Round 4: wider stops (docs/training-protocol.md, "Round 4 protocol").

    python scripts/stop_width.py

Every TradeLab event is re-simulated hour by hour with stops of 1.5, 2 and 3 ATR
and targets of 1R and 2R. Writes data/walkforward/round4_results.csv.
"""

from __future__ import annotations

import warnings
from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset, dataset_tf

ML = Path(__file__).resolve().parents[1]
FILES = {"H1": "events_{i}.parquet", "H4": "events_{i}_H4.parquet", "D": "events_{i}_D.parquet"}
STOPS = (1.5, 2.0, 3.0)
TARGETS_R = (1.0, 2.0)
HOLD_BASE = {"H1": 24, "H4": 12, "D": 8}
FUNDING_PER_DAY = dataset_tf.FUNDING_PER_DAY
BOUNCES = {"EMA9_BOUNCE", "EMA21_BOUNCE", "EMA50_BOUNCE"}


def first_true(mask: np.ndarray) -> int:
    idx = np.flatnonzero(mask)
    return int(idx[0]) if len(idx) else len(mask)


def trade(entry, d, stop_dist, target_dist, hi, lo, cl, ts, spread):
    """Net R and hours held. Vectorized: first stop vs first target, stop wins ties."""
    if d == 1:
        ks, kt = first_true(lo <= entry - stop_dist), first_true(hi >= entry + target_dist)
    else:
        ks, kt = first_true(hi >= entry + stop_dist), first_true(lo <= entry - target_dist)
    if ks <= kt and ks < len(hi):
        gross, k = -1.0, ks
    elif kt < len(hi):
        gross, k = target_dist / stop_dist, kt
    else:
        gross, k = d * (cl[-1] - entry) / stop_dist, len(hi) - 1
    days = (ts[k] - ts[0]) / np.timedelta64(1, "D") + 1 / 24
    cost = spread / stop_dist + FUNDING_PER_DAY * entry / stop_dist * days
    return gross, cost


def run(instrument: str, tf: str, candles: pd.DataFrame) -> pd.DataFrame:
    ev = pd.read_parquet(ML / "data" / FILES[tf].format(i=instrument))
    ev = ev[ev.ts >= "2018-01-01"][["ts", "bar", "event", "dir", "atr", "year"]]
    h1 = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    h_ts = h1.ts.to_numpy()
    op, hi, lo, cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    if tf != "H1":
        bars = dataset_tf.resample(h1, tf)
        b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    spread = dataset.SPREAD[instrument]
    gap = dataset_tf.MAX_GAP.to_timedelta64()
    out = []
    for e in ev.itertuples():
        i, d, a = int(e.bar), int(e.dir), e.atr
        j0 = i + 1 if tf == "H1" else int(np.searchsorted(h_ts, closes[i]))
        for s in STOPS:
            for t in TARGETS_R:
                hold = int(HOLD_BASE[tf] * s * t)
                if tf == "H1":
                    j1 = j0 + hold
                else:
                    if i + 1 + hold >= len(b_ts):
                        continue
                    j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + hold]))
                if j1 > len(h1) or j1 - j0 < 2 or np.diff(h_ts[j0:j1]).max() > gap:
                    continue
                gross, cost = trade(op[j0], d, s * a, t * s * a, hi[j0:j1], lo[j0:j1],
                                    cl[j0:j1], h_ts[j0:j1], spread)
                out.append((e.year, e.event, s, t, gross, cost))
    return pd.DataFrame(out, columns=["year", "event", "stop", "target_r", "gross", "cost"]) \
        .assign(net=lambda x: x.gross - x.cost)


def summarize(df: pd.DataFrame) -> dict:
    hist, y26 = df[df.year <= 2025], df[df.year == 2026]
    yearly = hist.groupby("year").net.mean()
    return {"trades": len(hist), "gross": round(hist.gross.mean(), 3),
            "cost": round(hist.cost.mean(), 3), "net_18_25": round(hist.net.mean(), 3),
            "win%": round(100 * (hist.net > 0).mean()), "yrs_pos": int((yearly > 0).sum()),
            "n_2026": len(y26), "net_2026": round(y26.net.mean(), 3) if len(y26) else None}


def main():
    pd.set_option("display.width", 220)
    candles = pd.read_parquet(ML / "data/candles.parquet")
    rows = []
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        for instrument in ("US100", "NATURALGAS"):
            for tf in ("H1", "H4", "D"):
                df = run(instrument, tf, candles)
                for (s, t), g in df.groupby(["stop", "target_r"]):
                    for subset, gg in (("all events", g), ("EMA bounces", g[g.event.isin(BOUNCES)])):
                        rows.append({"instrument": instrument, "tf": tf, "set": subset,
                                     "stop_atr": s, "target_R": t, **summarize(gg)})
                print(f"done {instrument} {tf}", flush=True)
    table = pd.DataFrame(rows)
    table["pass_hist"] = (table.net_18_25 >= 0.10) & (table.yrs_pos >= 6) & (table.trades >= 100)
    table["pass_2026"] = table.pass_hist & (table.net_2026 > 0)
    table.to_csv(ML / "data/walkforward/round4_results.csv", index=False)
    print(table.to_string(index=False))


if __name__ == "__main__":
    main()
