"""Round 6: find a rule-based strategy per instrument
(docs/training-protocol.md, "Round 6 protocol").

    python scripts/strategy_scan.py

Writes data/walkforward/round6_results.csv (every configuration) and
data/walkforward/round6_trades.parquet (every sequenced trade).
"""

from __future__ import annotations

import warnings
from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset, dataset_tf
from tradingbud_ml import tl_features as f

ML = Path(__file__).resolve().parents[1]
INSTRUMENTS = ["US100", "US500", "NATURALGAS", "OIL_CRUDE", "GOLD", "SILVER", "COPPER",
               "EURUSD", "GBPUSD", "USDJPY", "AUDUSD"]
SPREAD = {"US100": 1.8, "US500": 0.4, "NATURALGAS": 0.005, "OIL_CRUDE": 0.04, "GOLD": 0.50,
          "SILVER": 0.05, "COPPER": 0.006, "EURUSD": 0.00007, "GBPUSD": 0.00013,
          "USDJPY": 0.012, "AUDUSD": 0.00006}
FUNDING = {"NATURALGAS": 0.00011}
FUNDING_DEFAULT = 0.0002
HOLD_BASE = {"H4": 30, "D": 20}
ATR_EXITS = [("s1t2", 1.0, 2.0), ("s1t3", 1.0, 3.0), ("s2t2", 2.0, 2.0)]
SWING_EXITS = [("swt2", 2.0), ("swt3", 3.0)]
DISCOVERY, CONFIRM, FINAL = range(2018, 2023), range(2023, 2026), 2026


def signals(ind: dict, n: int) -> list[tuple[int, str, int, float | None]]:
    """(bar, strategy, direction, structural stop level or None) for every signal."""
    hi, lo, cl, op, a = ind["hi"], ind["lo"], ind["cl"], ind["op"], ind["atr"]
    st, e50 = ind["struct"], ind["e50"]
    out = []
    pending: list[tuple[int, int, float, float]] = []  # (break bar, dir, level, atr)
    for i in range(60, n - 1):
        if not np.isfinite(a[i]) or a[i] <= 0:
            continue
        for ev, direction, _ in f.detect_events_on_candle(
                i, hi, lo, cl, op, a, ind["rsi"], ind["e9"], ind["e21"], e50, ind["adx"], st):
            out.append((i, ev, 1 if direction == "long" else -1, None))
        for d, flag, level_key, stop_key in ((1, "bos_long", "last_swing_high_price",
                                              "last_swing_low_price"),
                                             (-1, "bos_short", "last_swing_low_price",
                                              "last_swing_high_price")):
            if not st[flag][i]:
                continue
            if d * (cl[i] - e50[i]) > 0 and d * (e50[i] - e50[i - 5]) > 0:
                out.append((i, "BOS_TREND", d, None))
            stop = st[stop_key][i] - d * 0.1 * a[i]
            dist = d * (cl[i] - stop) / a[i]
            if np.isfinite(dist) and 0.5 <= dist <= 3.0:
                out.append((i, "BOS_SWING", d, stop))
            pending.append((i, d, st[level_key][i], a[i]))
        keep = []
        for b, d, level, ab in pending:
            if i > b and i - b <= 5:
                touched = (lo[i] <= level + 0.25 * ab) if d == 1 else (hi[i] >= level - 0.25 * ab)
                if touched and d * (cl[i] - level) > 0:
                    out.append((i, "BOS_RETEST", d, None))
                    continue
            if i - b < 5:
                keep.append((b, d, level, ab))
        pending = keep
    return out


def first_true(mask: np.ndarray) -> int:
    idx = np.flatnonzero(mask)
    return int(idx[0]) if len(idx) else len(mask)


def run(instrument: str, tf: str, candles: pd.DataFrame) -> pd.DataFrame:
    h1 = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    h_ts = h1.ts.to_numpy()
    op, hi, lo, cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    bars = dataset_tf.resample(h1, tf)
    ind = dataset.indicators(bars, "OTHER")
    b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    spread, funding = SPREAD[instrument], FUNDING.get(instrument, FUNDING_DEFAULT)
    gap = dataset_tf.MAX_GAP.to_timedelta64()
    rows = []
    for i, strat, d, swing_stop in signals(ind, len(bars)):
        a = ind["atr"][i]
        j0 = int(np.searchsorted(h_ts, closes[i]))
        if j0 >= len(h1):
            continue
        entry = op[j0]
        if swing_stop is None:
            exits = [(name, entry - d * s * a, s * t * a, s, t) for name, s, t in ATR_EXITS]
        else:
            r_px = d * (entry - swing_stop)
            if r_px <= 0:
                continue  # gapped through the stop
            exits = [(name, swing_stop, t * r_px, r_px / a, t) for name, t in SWING_EXITS]
        for name, stop, target_dist, stop_atr, t in exits:
            hold = max(2, int(HOLD_BASE[tf] * stop_atr * t / 2))
            if i + 1 + hold >= len(b_ts):
                continue
            j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + hold]))
            if j1 - j0 < 2 or np.diff(h_ts[j0:j1]).max() > gap:
                continue
            r_px = d * (entry - stop)
            target = entry + d * target_dist
            hs, ls = hi[j0:j1], lo[j0:j1]
            if d == 1:
                ks, kt = first_true(ls <= stop), first_true(hs >= target)
            else:
                ks, kt = first_true(hs >= stop), first_true(ls <= target)
            if ks <= kt and ks < len(hs):
                gross, k = -1.0, ks
            elif kt < len(hs):
                gross, k = target_dist / r_px, kt
            else:
                gross, k = d * (cl[j1 - 1] - entry) / r_px, len(hs) - 1
            days = (h_ts[j0 + k] - h_ts[j0]) / np.timedelta64(1, "D") + 1 / 24
            net = gross - spread / r_px - funding * entry / r_px * days
            rows.append((instrument, tf, strat, name, d, pd.Timestamp(b_ts[i]).year,
                         h_ts[j0], h_ts[j0 + k], net))
    return pd.DataFrame(rows, columns=["instrument", "tf", "strategy", "exit", "dir", "year",
                                       "entry_ts", "exit_ts", "net"])


def sequence(g: pd.DataFrame) -> pd.DataFrame:
    """One position at a time within a configuration."""
    keep, busy = [], np.datetime64("1970-01-01")
    for row in g.sort_values("entry_ts").itertuples():
        if row.entry_ts > busy:
            keep.append(row.Index)
            busy = row.exit_ts
    return g.loc[keep]


def period_stats(x: pd.DataFrame, years) -> dict:
    p = x[x.year.isin(list(years))]
    n = len(p)
    if n < 2:
        return {"n": n, "mean": np.nan, "t": np.nan, "yrs_pos": 0}
    yearly = p.groupby("year").net.sum()
    return {"n": n, "mean": p.net.mean(), "t": p.net.mean() / p.net.std(ddof=1) * np.sqrt(n),
            "yrs_pos": int((yearly > 0).sum())}


def main():
    pd.set_option("display.width", 220)
    candles = pd.read_parquet(ML / "data/candles.parquet")
    out_dir = ML / "data/walkforward"
    all_trades, rows = [], []
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        for instrument in INSTRUMENTS:
            for tf in ("H4", "D"):
                raw = run(instrument, tf, candles)
                for (strat, ex), g in raw.groupby(["strategy", "exit"]):
                    s = sequence(g)
                    all_trades.append(s)
                    d, c, fin = period_stats(s, DISCOVERY), period_stats(s, CONFIRM), \
                        period_stats(s, [FINAL])
                    rows.append({"instrument": instrument, "tf": tf, "strategy": strat, "exit": ex,
                                 "n_disc": d["n"], "net_disc": d["mean"], "t_disc": d["t"],
                                 "yrs_disc": d["yrs_pos"], "n_conf": c["n"],
                                 "net_conf": c["mean"], "yrs_conf": c["yrs_pos"],
                                 "n_2026": fin["n"], "net_2026": fin["mean"]})
                print(f"done {instrument} {tf}: {len(raw):,} raw trades", flush=True)
    t = pd.DataFrame(rows)
    t["pass_disc"] = (t.net_disc >= 0.10) & (t.t_disc >= 2.5) & (t.n_disc >= 60) & (t.yrs_disc >= 4)
    t["pass_conf"] = t.pass_disc & (t.net_conf > 0.05) & (t.yrs_conf >= 2)
    t.round(3).to_csv(out_dir / "round6_results.csv", index=False)
    pd.concat(all_trades).to_parquet(out_dir / "round6_trades.parquet", index=False)
    print(f"\n{len(t)} configurations; discovery passes {int(t.pass_disc.sum())}; "
          f"confirmed {int(t.pass_conf.sum())}")
    cols = ["instrument", "tf", "strategy", "exit", "n_disc", "net_disc", "t_disc", "yrs_disc",
            "n_conf", "net_conf", "yrs_conf"]
    print("\nDiscovery passes:")
    print(t[t.pass_disc][cols + ["pass_conf"]].round(3).to_string(index=False))


if __name__ == "__main__":
    main()
