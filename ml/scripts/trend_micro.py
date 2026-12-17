"""Exploratory: 12-month trend following with CME micro futures and whole contracts.

Not a pre-registered test: the variant (tsmom12) was chosen after round 7, and
2026 has been seen. Use it to judge feasibility at small account sizes.

Prices are the Capital.com series (spot for FX and indices; futures-based for
commodities). Futures carry is approximated from Capital.com's own long/short
funding: the midpoint (long pays m, short earns m) removes the broker markup.
Costs: commission per contract side, one tick of slippage per side, and the same
again at every contract roll.

    python scripts/trend_micro.py
"""

from __future__ import annotations

import sys
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import trend_following as tf

# market: (contract, units per contract, tick value USD, rolls per year)
MICROS = {
    "US500": ("MES", 5, 1.25, 4), "US100": ("MNQ", 2, 0.50, 4),
    "GOLD": ("MGC", 10, 1.00, 6), "OIL_CRUDE": ("MCL", 100, 1.00, 12),
    "COPPER": ("MHG", 2500, 1.25, 5), "EURUSD": ("M6E", 12500, 1.25, 4),
    "GBPUSD": ("M6B", 6250, 0.625, 4), "AUDUSD": ("M6A", 10000, 1.00, 4),
}
COMMISSION_SIDE = 1.0  # USD per contract per side incl. exchange fees (approximate)


def carry_per_day(market: str) -> float:
    """Daily carry as a fraction of notional (long pays, short earns)."""
    long_cost, short_cost = tf.FUNDING.get(market, (0.0, 0.0))
    return (long_cost - short_cost) / 2


def simulate(close: pd.DataFrame, equity0: float, vol_target: float) -> tuple[pd.Series, float]:
    mk = list(MICROS)
    px = close[mk].ffill()
    rets = px.pct_change()
    vol = rets.rolling(tf.VOL_WINDOW).std() * np.sqrt(252)
    sig = np.sign(px / px.shift(252) - 1)
    budget = vol_target / np.sqrt(len(mk))
    contracts = pd.Series(0, index=mk, dtype=float)
    equity, curve, active = equity0, [], []
    dates = px.index
    for t in range(1, len(dates)):
        day_days = max((dates[t] - dates[t - 1]).days, 1)
        pnl = 0.0
        for m in mk:
            units, tick, rolls = MICROS[m][1], MICROS[m][2], MICROS[m][3]
            n = contracts[m]
            if n:
                pnl += n * units * (px[m].iloc[t] - px[m].iloc[t - 1])
                notional = abs(n) * units * px[m].iloc[t - 1]
                pnl -= np.sign(n) * carry_per_day(m) * notional * day_days
                pnl -= abs(n) * (2 * COMMISSION_SIDE + 2 * tick) * rolls / 365 * day_days
        equity += pnl
        if t % tf.REBALANCE == 0 and t > 252:
            for m in mk:
                units, tick = MICROS[m][1], MICROS[m][2]
                v, s = vol[m].iloc[t], sig[m].iloc[t]
                if not (np.isfinite(v) and np.isfinite(s)) or v <= 0:
                    continue
                contract_risk = units * px[m].iloc[t] * v
                target = int(np.round(s * max(equity, 0) * budget / contract_risk))
                change = abs(target - contracts[m])
                equity -= change * (COMMISSION_SIDE + tick)
                contracts[m] = target
        curve.append(equity)
        active.append(int((contracts != 0).sum()))
    return pd.Series(curve, index=dates[1:]), float(np.mean(active[252:]))


def summarize(eq: pd.Series) -> dict:
    r = eq.pct_change().dropna()
    r = r[np.isfinite(r)]
    years = len(r) / 252
    return {"cagr": (eq.iloc[-1] / eq.iloc[0]) ** (1 / years) - 1 if eq.iloc[-1] > 0 else -1.0,
            "sharpe": r.mean() / r.std() * np.sqrt(252) if r.std() > 0 else np.nan,
            "max_dd": (eq / eq.cummax() - 1).min()}


def main():
    pd.set_option("display.width", 200)
    close = tf.daily_closes()
    rows = []
    for equity0 in (10_000, 25_000, 50_000):
        for vt in (0.10, 0.20):
            eq, active = simulate(close, equity0, vt)
            hist = eq[(eq.index >= "2019-01-01") & (eq.index < "2026-01-01")]
            y26 = eq[eq.index >= "2026-01-01"]
            s = summarize(hist)
            yearly = hist.groupby(hist.index.year).apply(lambda x: x.iloc[-1] / x.iloc[0] - 1)
            rows.append({"start_equity": equity0, "vol_target": vt,
                         "avg_markets_held": round(active, 1),
                         "cagr_19_25": round(s["cagr"], 3), "sharpe": round(s["sharpe"], 2),
                         "max_dd": round(s["max_dd"], 3), "yrs_pos": int((yearly > 0).sum()),
                         "ret_2026": round(y26.iloc[-1] / y26.iloc[0] - 1, 3),
                         "by_year": " ".join(f"{y}:{v:+.0%}" for y, v in yearly.items())})
    print(pd.DataFrame(rows).to_string(index=False))


if __name__ == "__main__":
    main()
