"""Yearly forecast for the candidate strategy: NATURALGAS daily EMA21 bounce,
stop 1 ATR, target 3 ATR, fixed exit, one position at a time.

Costs from Capital.com's instrument page (2026-12-17): spread 0.005, overnight
funding 0.011% per day. Outputs per-trade stats, actual yearly results and a
Monte Carlo of possible years, in R and in money for a few account sizes.

    python scripts/forecast.py
"""

from __future__ import annotations

from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset_tf

ML = Path(__file__).resolve().parents[1]
SPREAD, FUNDING = 0.005, 0.00011
STOP_ATR, TARGET_ATR, HOLD = 1.0, 3.0, 30


def trades() -> pd.DataFrame:
    candles = pd.read_parquet(ML / "data/candles.parquet")
    ev = pd.read_parquet(ML / "data/events_NATURALGAS_D.parquet")
    ev = ev[(ev.ts >= "2018-01-01") & (ev.event == "EMA21_BOUNCE")].sort_values("bar")
    h1 = candles[(candles.epic == "NATURALGAS") & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    h_ts = h1.ts.to_numpy()
    op, hi, lo, cl = (h1[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    bars = dataset_tf.resample(h1, "D")
    b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    rows, busy_until = [], np.datetime64("1970-01-01")
    for e in ev.itertuples():
        i, d, a = int(e.bar), int(e.dir), e.atr
        j0 = int(np.searchsorted(h_ts, closes[i]))
        if i + 1 + HOLD >= len(b_ts) or j0 >= len(h_ts) or h_ts[j0] < busy_until:
            continue  # one position at a time
        j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + HOLD]))
        entry, r = op[j0], STOP_ATR * a
        stop, target = entry - d * r, entry + d * TARGET_ATR * a
        k_exit, gross = j1 - 1, d * (cl[j1 - 1] - entry) / r
        for k in range(j0, j1):
            if (d == 1 and lo[k] <= stop) or (d == -1 and hi[k] >= stop):
                k_exit, gross = k, -1.0
                break
            if (d == 1 and hi[k] >= target) or (d == -1 and lo[k] <= target):
                k_exit, gross = k, TARGET_ATR / STOP_ATR
                break
        days = (h_ts[k_exit] - h_ts[j0]) / np.timedelta64(1, "D") + 1 / 24
        cost = SPREAD / r + FUNDING * entry / r * days
        busy_until = h_ts[k_exit] + np.timedelta64(1, "h")
        rows.append({"ts": e.ts, "year": e.year, "dir": d, "entry": entry, "atr": a,
                     "net_r": gross - cost, "days": days})
    return pd.DataFrame(rows)


def main() -> None:
    t = trades()
    hist = t[t.year <= 2026]
    per_year = hist.groupby("year").agg(trades=("net_r", "size"), total_r=("net_r", "sum"))
    print("Per trade (2018-2026):", f"n={len(hist)}, mean {hist.net_r.mean():+.3f}R, "
          f"win {100 * (hist.net_r > 0).mean():.0f}%, avg days held {hist.days.mean():.1f}")
    print("\nActual results by year (one position at a time, real costs):")
    print(per_year.round(1).to_string())

    rng = np.random.default_rng(0)
    rate = per_year.trades.mean()
    sims, dds = [], []
    for _ in range(20000):
        n = rng.poisson(rate)
        r = rng.choice(hist.net_r.to_numpy(), n)
        eq = np.cumsum(r)
        sims.append(eq[-1] if n else 0.0)
        dds.append((np.maximum.accumulate(np.r_[0, eq])[1:] - eq).max() if n else 0.0)
    sims, dds = np.array(sims), np.array(dds)
    q = np.percentile(sims, [10, 25, 50, 75, 90])
    print(f"\nSimulated year ({rate:.0f} trades on average): "
          f"10% {q[0]:+.1f}R | 25% {q[1]:+.1f}R | median {q[2]:+.1f}R | 75% {q[3]:+.1f}R | "
          f"90% {q[4]:+.1f}R; P(losing year) {np.mean(sims < 0):.0%}; "
          f"median worst drawdown {np.median(dds):.1f}R, 90th pct {np.percentile(dds, 90):.1f}R")

    recent = t[t.year >= 2025]
    atr_usd = recent.atr.median()
    print(f"\nRecent daily ATR (1R per unit): {atr_usd:.3f} USD per MMBtu "
          f"(median price {recent.entry.median():.2f})")
    print("Minimum size 10 units risks about", f"{10 * atr_usd:.2f} USD per trade")
    print("\nMoney per year at the median, 10th and 90th percentile, by risk per trade:")
    for usd_risk in (25, 50, 100, 250, 500):
        units = usd_risk / atr_usd
        print(f"  risk {usd_risk:>4} USD/trade ({units:,.0f} units, notional "
              f"~{units * recent.entry.median():,.0f} USD): median {q[2] * usd_risk:+,.0f} USD, "
              f"10% {q[0] * usd_risk:+,.0f}, 90% {q[4] * usd_risk:+,.0f}, "
              f"typical worst drawdown {np.median(dds) * usd_risk:,.0f} USD")


if __name__ == "__main__":
    main()
