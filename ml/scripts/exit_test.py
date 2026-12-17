"""Round 5: exit management on NATURALGAS daily EMA21 bounces
(docs/training-protocol.md, "Round 5 protocol").

    python scripts/exit_test.py
"""

from __future__ import annotations

from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset, dataset_tf

ML = Path(__file__).resolve().parents[1]
INSTRUMENT, EVENT = "NATURALGAS", "EMA21_BOUNCE"
STOPS = {1.0: 30, 2.0: 60}  # stop in daily ATR -> max hold in daily bars
EXITS = ("fixed", "breakeven", "partial", "trail")


def simulate(exit_rule: str, entry: float, d: int, atr: float, stop_atr: float,
             hi: np.ndarray, lo: np.ndarray, cl: np.ndarray) -> tuple[float, int]:
    """Gross R and the hour index of the final exit. Hour by hour, stop checked first;
    stop adjustments take effect from the next hour."""
    r = stop_atr * atr                       # 1R in price
    fav = lambda p: d * (p - entry) / r
    stop = entry - d * r
    best = entry
    moved = False
    half_done, banked = False, 0.0
    for k in range(len(hi)):
        adverse, favour = (lo[k], hi[k]) if d == 1 else (hi[k], lo[k])
        size = 0.5 if half_done else 1.0
        if (d == 1 and adverse <= stop) or (d == -1 and adverse >= stop):
            return banked + size * fav(stop), k
        if exit_rule == "partial" and not half_done and fav(favour) >= 1.5:
            half_done, banked = True, 0.5 * 1.5
        if exit_rule != "trail" and fav(favour) >= 3.0:
            return banked + (0.5 if half_done else 1.0) * 3.0, k
        best = max(best, favour) if d == 1 else min(best, favour)
        if exit_rule == "breakeven" and not moved and fav(best) >= 1.0:
            stop, moved = entry, True
        if exit_rule == "trail" and fav(best) >= 1.0:
            trail = best - d * atr
            stop = max(stop, trail) if d == 1 else min(stop, trail)
    return banked + (0.5 if half_done else 1.0) * fav(cl[-1]), len(hi) - 1


def main():
    pd.set_option("display.width", 200)
    candles = pd.read_parquet(ML / "data/candles.parquet")
    ev = pd.read_parquet(ML / "data/events_NATURALGAS_D.parquet")
    ev = ev[(ev.ts >= "2018-01-01") & (ev.event == EVENT)]
    h1 = candles[(candles.epic == INSTRUMENT) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    h_ts = h1.ts.to_numpy()
    op, hi, lo, cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    bars = dataset_tf.resample(h1, "D")
    b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    spread = dataset.SPREAD[INSTRUMENT]
    gap = dataset_tf.MAX_GAP.to_timedelta64()

    rows = []
    for e in ev.itertuples():
        i, d, a = int(e.bar), int(e.dir), e.atr
        j0 = int(np.searchsorted(h_ts, closes[i]))
        for stop_atr, hold in STOPS.items():
            if i + 1 + hold >= len(b_ts):
                continue
            j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + hold]))
            if j1 - j0 < 2 or np.diff(h_ts[j0:j1]).max() > gap:
                continue
            entry, r = op[j0], stop_atr * a
            for rule in EXITS:
                gross, k = simulate(rule, entry, d, a, stop_atr, hi[j0:j1], lo[j0:j1], cl[j0:j1])
                days = (h_ts[j0 + k] - h_ts[j0]) / np.timedelta64(1, "D") + 1 / 24
                cost = spread / r + dataset_tf.FUNDING_PER_DAY * entry / r * days
                rows.append({"year": e.year, "stop_atr": stop_atr, "exit": rule,
                             "gross": gross, "net": gross - cost, "days": days})
    df = pd.DataFrame(rows)
    out = []
    for (s, rule), g in df.groupby(["stop_atr", "exit"], sort=False):
        hist, y26 = g[g.year <= 2025], g[g.year == 2026]
        yearly = hist.groupby("year").net.mean()
        out.append({"stop_atr": s, "exit": rule, "trades": len(hist),
                    "gross": round(hist.gross.mean(), 3), "net_18_25": round(hist.net.mean(), 3),
                    "win%": round(100 * (hist.net > 0).mean()), "yrs_pos": int((yearly > 0).sum()),
                    "avg_days": round(hist.days.mean(), 1), "n_2026": len(y26),
                    "net_2026": round(y26.net.mean(), 3) if len(y26) else None,
                    "by_year": " ".join(f"{v:+.2f}" for v in yearly)})
    table = pd.DataFrame(out)
    table["pass_hist"] = (table.net_18_25 >= 0.10) & (table.yrs_pos >= 6)
    table["pass_2026"] = table.pass_hist & (table.net_2026 > 0)
    table.to_csv(ML / "data/walkforward/round5_results.csv", index=False)
    print(table.to_string(index=False))


if __name__ == "__main__":
    main()
