"""Round 3: natural gas daily, with and without fundamentals
(docs/training-protocol.md, "Round 3 protocol").

    python scripts/fetch_fundamentals.py   # once
    python scripts/train_round3.py
"""

from __future__ import annotations

import sys
import warnings
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import train_walkforward as tw

from tradingbud_ml import dataset, dataset_tf, fundamentals

INSTRUMENT, TF = "NATURALGAS", "D"


def with_fundamentals(df: pd.DataFrame) -> tuple[pd.DataFrame, list[str]]:
    fund = fundamentals.load(tw.ML_DIR / "data/external")
    f = fundamentals.join(df.closes_at, fund)
    cols = list(f.columns)
    out = pd.concat([df.reset_index(drop=True), f], axis=1)
    # Direction-signed copies, so linear models can learn "surplus is bearish".
    sign = out.dir.to_numpy(np.float64)
    for c in cols:
        out[f"s_{c}"] = out[c] * sign
    return out, cols + [f"s_{c}" for c in cols]


def events(candidates, name: str) -> pd.DataFrame:
    path = tw.ML_DIR / f"data/events_{INSTRUMENT}_{TF}_{name}.parquet"
    if path.exists():
        return pd.read_parquet(path)
    candles = pd.read_parquet(tw.ML_DIR / "data/candles.parquet")
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        df = dataset_tf.build(candles, INSTRUMENT, TF, candidates=candidates)
    df.to_parquet(path, index=False)
    return df


def main():
    pd.set_option("display.width", 250)
    pd.set_option("display.max_columns", 30)
    tw.MIN_VAL_TRADES = 15
    tw.SOLID["trades"] = 100

    ev = events(dataset.features_at, "events")
    tech = dataset.feature_columns(ev)
    ev_f, fund_cols = with_fundamentals(ev)
    daily = events(dataset_tf.daily_decision, "daily")
    daily_tech = dataset.feature_columns(daily)
    daily_f, _ = with_fundamentals(daily)
    signed_tech = [c for c in daily_tech if c != "is_long"]
    for c in signed_tech:
        daily_f[f"s_{c}"] = daily_f[c] * daily_f.dir

    variants = {
        "A_events_tech": (ev_f, tech),
        "B_events_tech_fund": (ev_f, tech + fund_cols),
        "C_daily_tech_fund": (daily_f, daily_tech + [f"s_{c}" for c in signed_tech] + fund_cols),
    }
    rows = []
    for vname, (df, feats) in variants.items():
        df = df[df.ts >= "2018-01-01"].copy()
        df[feats] = df[feats].astype(np.float64)
        print(f"\n=== {vname}: {len(df):,} candidates, {len(feats)} features", flush=True)
        for exit_name in dataset_tf.EXITS[TF]:
            base = tw.summarize(tw.walk_forward(df, feats, exit_name, None), None)
            out = [{"model": "no-ML", **base}]
            for model_name in tw.MODELS:
                res = tw.summarize(tw.walk_forward(df, feats, exit_name, model_name), base["exp_r"])
                out.append({"model": model_name, **res})
            for o in out:
                rows.append({"variant": vname, "exit": exit_name, **o})
            print(pd.DataFrame(out).assign(exit=exit_name).to_string(index=False), flush=True)
    table = pd.DataFrame(rows)
    table.to_csv(tw.ML_DIR / "data/walkforward/round3_results.csv", index=False)
    passed = table[table.solid.eq(True)]
    print("\nPASSED:", passed.to_string(index=False) if len(passed) else "none")


if __name__ == "__main__":
    main()
