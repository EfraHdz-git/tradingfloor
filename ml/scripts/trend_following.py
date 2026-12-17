"""Round 7: diversified trend following across 11 instruments
(docs/training-protocol.md, "Round 7 protocol").

    python scripts/trend_following.py
"""

from __future__ import annotations

from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset_tf

ML = Path(__file__).resolve().parents[1]
INSTRUMENTS = ["US100", "US500", "NATURALGAS", "OIL_CRUDE", "GOLD", "SILVER", "COPPER",
               "EURUSD", "GBPUSD", "USDJPY", "AUDUSD"]
SPREAD = {"US100": 1.8, "US500": 0.4, "NATURALGAS": 0.005, "OIL_CRUDE": 0.04, "GOLD": 0.50,
          "SILVER": 0.05, "COPPER": 0.006, "EURUSD": 0.00007, "GBPUSD": 0.00014,
          "USDJPY": 0.012, "AUDUSD": 0.00006}
# Daily overnight funding as (long, short); positive = cost, negative = credit.
# From Capital.com instrument pages (2026-12-17). Instruments not yet checked use
# the conservative registered default of 0.02% a day in both directions.
FUNDING = {"NATURALGAS": (0.00011, 0.00011), "OIL_CRUDE": (0.00011, 0.00011),
           "GOLD": (0.00016, -0.000079), "SILVER": (0.00015, -0.000072),
           "US100": (0.00023, -0.0000087), "US500": (0.00023, -0.0000087),
           "EURUSD": (0.000085, -0.0000031), "GBPUSD": (0.000043, 0.000039),
           "USDJPY": (-0.000036, 0.00012), "AUDUSD": (0.000025, 0.000058)}
FUNDING_DEFAULT = (0.0002, 0.0002)
TARGET_VOL = 0.10 / np.sqrt(len(INSTRUMENTS))
CAP, REBALANCE, VOL_WINDOW = 3.0, 5, 60


def daily_closes() -> pd.DataFrame:
    candles = pd.read_parquet(ML / "data/candles.parquet")
    cols = {}
    for inst in INSTRUMENTS:
        h1 = candles[(candles.epic == inst) & (candles.resolution == "HOUR")]
        h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
        d = dataset_tf.resample(h1, "D")
        cols[inst] = d.set_index("ts").close
    return pd.DataFrame(cols).sort_index()


def signal(close: pd.DataFrame, variant: str) -> pd.DataFrame:
    if variant == "tsmom12":
        return np.sign(close / close.shift(252) - 1)
    if variant == "tsmom_multi":
        return sum(np.sign(close / close.shift(n) - 1) for n in (21, 63, 252)) / 3
    if variant == "ema50_200":
        fast = close.ewm(span=50, adjust=False).mean()
        slow = close.ewm(span=200, adjust=False).mean()
        return np.sign(fast - slow)
    raise ValueError(variant)


def backtest(close: pd.DataFrame, variant: str) -> tuple[pd.Series, pd.DataFrame]:
    filled = close.ffill()
    rets = filled.pct_change().fillna(0.0)
    vol = rets.rolling(VOL_WINDOW).std() * np.sqrt(252)
    raw = (signal(filled, variant) * TARGET_VOL / vol).clip(-CAP, CAP)
    raw = raw.where(close.notna())                      # no new sizing on days without data
    weights = raw.copy() * np.nan
    rebal_idx = np.arange(0, len(raw), REBALANCE)
    weights.iloc[rebal_idx] = raw.iloc[rebal_idx]
    weights = weights.ffill().fillna(0.0)
    held = weights.shift(1).fillna(0.0)                 # decided at close, earns from next day
    gross = (held * rets)
    spread_frac = pd.DataFrame({i: SPREAD[i] / 2 / filled[i] for i in INSTRUMENTS})
    trade_cost = weights.diff().abs().fillna(weights.abs()) * spread_frac
    days = pd.Series(close.index, index=close.index).diff().dt.days.fillna(1).clip(lower=1)
    long_rate = pd.Series({i: FUNDING.get(i, FUNDING_DEFAULT)[0] for i in INSTRUMENTS})
    short_rate = pd.Series({i: FUNDING.get(i, FUNDING_DEFAULT)[1] for i in INSTRUMENTS})
    funding = (held.clip(lower=0).mul(long_rate, axis=1)
               + (-held).clip(lower=0).mul(short_rate, axis=1)).mul(days, axis=0)
    per_inst = gross - trade_cost.fillna(0.0) - funding
    return per_inst.sum(axis=1), per_inst


def stats(r: pd.Series) -> dict:
    if len(r) < 20:
        return {}
    eq = (1 + r).cumprod()
    dd = (eq / eq.cummax() - 1).min()
    ann = (1 + r).prod() ** (252 / len(r)) - 1
    vol = r.std() * np.sqrt(252)
    return {"ann_return": ann, "ann_vol": vol, "sharpe": r.mean() / r.std() * np.sqrt(252),
            "max_dd": dd}


def main():
    pd.set_option("display.width", 220)
    close = daily_closes()
    rows = []
    for variant in ("tsmom12", "tsmom_multi", "ema50_200"):
        port, per_inst = backtest(close, variant)
        hist = port[(port.index >= "2019-01-01") & (port.index < "2026-01-01")]
        y26 = port[port.index >= "2026-01-01"]
        yearly = hist.groupby(hist.index.year).apply(lambda r: (1 + r).prod() - 1)
        s = stats(hist)
        rows.append({"variant": variant, **{k: round(v, 3) for k, v in s.items()},
                     "yrs_pos": int((yearly > 0).sum()),
                     "ret_2026": round((1 + y26).prod() - 1, 3),
                     "dd_2026": round(stats(y26).get("max_dd", np.nan), 3),
                     "by_year": " ".join(f"{y}:{v:+.1%}" for y, v in yearly.items())})
        contrib = per_inst[(per_inst.index >= "2019-01-01") & (per_inst.index < "2026-01-01")]
        print(f"\n{variant}: contribution by instrument 2019-25 (sum of daily returns):")
        print("  " + "  ".join(f"{k} {v:+.1%}" for k, v in contrib.sum().sort_values().items()))
    t = pd.DataFrame(rows)
    t["pass"] = (t.sharpe >= 0.4) & (t.max_dd >= -0.25) & (t.yrs_pos >= 4) & (t.ret_2026 > 0)
    t.to_csv(ML / "data/walkforward/round7_results.csv", index=False)
    print()
    print(t.to_string(index=False))


if __name__ == "__main__":
    main()
