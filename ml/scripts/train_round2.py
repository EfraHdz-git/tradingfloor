"""Round 2 walk-forward (docs/training-protocol.md, "Round 2 protocol").

    python scripts/train_round2.py

Writes data/walkforward/round2_results.csv with every configuration.
"""

from __future__ import annotations

import sys
import warnings
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import train_walkforward as tw

from tradingbud_ml import dataset, dataset_tf

VARIANTS = {"US100": ["both", "long"], "NATURALGAS": ["both"], "US500": ["both", "long"]}
MIN_TRADES = {"H4": 150, "D": 100}
MIN_VAL_TRADES = {"H4": 30, "D": 15}


def load(instrument: str, tf: str, candles: pd.DataFrame) -> pd.DataFrame:
    path = tw.ML_DIR / f"data/events_{instrument}_{tf}.parquet"
    if path.exists():
        return pd.read_parquet(path)
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        df = dataset_tf.build(candles, instrument, tf)
    df.to_parquet(path, index=False)
    return df


def main():
    pd.set_option("display.width", 250)
    pd.set_option("display.max_columns", 30)
    candles = pd.read_parquet(tw.ML_DIR / "data/candles.parquet")
    rows = []
    for instrument, variants in VARIANTS.items():
        for tf in ("H4", "D"):
            tw.MIN_VAL_TRADES = MIN_VAL_TRADES[tf]
            tw.SOLID["trades"] = MIN_TRADES[tf]
            df = load(instrument, tf, candles)
            feats = dataset.feature_columns(df)
            df[feats] = df[feats].astype(np.float64)
            for variant in variants:
                sub = df if variant == "both" else df[df.dir == 1]
                print(f"\n=== {instrument} {tf} {variant}: {len(sub):,} events", flush=True)
                for exit_name in dataset_tf.EXITS[tf]:
                    base = tw.summarize(tw.walk_forward(sub, feats, exit_name, None), None)
                    out = [{"model": "no-ML", **base}]
                    for model_name in tw.MODELS:
                        res = tw.summarize(tw.walk_forward(sub, feats, exit_name, model_name),
                                           base["exp_r"])
                        out.append({"model": model_name, **res})
                    for o in out:
                        rows.append({"instrument": instrument, "tf": tf, "dir": variant,
                                     "exit": exit_name, **o})
                    print(pd.DataFrame(out).assign(exit=exit_name).to_string(index=False),
                          flush=True)
    table = pd.DataFrame(rows)
    table.to_csv(tw.ML_DIR / "data/walkforward/round2_results.csv", index=False)
    print("\nPASSED:", table[table.solid == True].to_string(index=False)
          if (table.solid == True).any() else "none")


if __name__ == "__main__":
    main()
