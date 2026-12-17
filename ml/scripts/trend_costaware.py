"""Round 9: cost-aware trend following on CFDs
(docs/training-protocol.md, "Round 9 protocol").

    python scripts/trend_costaware.py
"""

from __future__ import annotations

import sys
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import trend_following as tf

ML = Path(__file__).resolve().parents[1]


def drag(close: pd.DataFrame, direction: pd.DataFrame) -> pd.DataFrame:
    """Yearly funding of the held direction ÷ 60-day annualized volatility (causal)."""
    vol = close.ffill().pct_change().rolling(tf.VOL_WINDOW).std() * np.sqrt(252)
    long_cost = pd.Series({m: tf.FUNDING.get(m, tf.FUNDING_DEFAULT)[0] * 365
                           for m in tf.INSTRUMENTS})
    short_cost = pd.Series({m: tf.FUNDING.get(m, tf.FUNDING_DEFAULT)[1] * 365
                            for m in tf.INSTRUMENTS})
    yearly = direction.gt(0).mul(long_cost, axis=1) + direction.lt(0).mul(short_cost, axis=1)
    return yearly / vol


def make_signal(variant: str):
    base = "tsmom_multi" if variant.startswith("multi") else "tsmom12"
    original = tf.signal

    def sig(close: pd.DataFrame, _ignored: str) -> pd.DataFrame:
        s = original(close, base)
        d = drag(close, np.sign(s))
        if variant.endswith("filter"):
            return s.where(d <= 0.20, 0.0)
        return s * (1 - d / 0.40).clip(lower=0.0, upper=1.0)

    return sig


def main():
    pd.set_option("display.width", 220)
    close = tf.daily_closes()
    original = tf.signal
    rows = []
    for variant in ("tsmom12_filter", "tsmom12_haircut", "multi_filter"):
        tf.signal = make_signal(variant)
        port, per_inst = tf.backtest(close, variant)
        tf.signal = original
        hist = port[(port.index >= "2019-01-01") & (port.index < "2026-01-01")]
        y26 = port[port.index >= "2026-01-01"]
        yearly = hist.groupby(hist.index.year).apply(lambda r: (1 + r).prod() - 1)
        s = tf.stats(hist)
        contrib = per_inst[(per_inst.index >= "2019-01-01") & (per_inst.index < "2026-01-01")].sum()
        rows.append({"variant": variant, **{k: round(v, 3) for k, v in s.items()},
                     "yrs_pos": int((yearly > 0).sum()),
                     "ret_2026_seen": round((1 + y26).prod() - 1, 3),
                     "by_year": " ".join(f"{y}:{v:+.1%}" for y, v in yearly.items())})
        print(f"{variant} contribution 2019-25: "
              + "  ".join(f"{k} {v:+.1%}" for k, v in contrib.sort_values().items()))
    t = pd.DataFrame(rows)
    t["pass"] = (t.sharpe >= 0.4) & (t.max_dd >= -0.25) & (t.yrs_pos >= 4)
    t.to_csv(ML / "data/walkforward/round9_results.csv", index=False)
    print()
    print(t.to_string(index=False))


if __name__ == "__main__":
    main()
