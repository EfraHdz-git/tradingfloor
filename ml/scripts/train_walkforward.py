"""Walk-forward experiment defined in docs/training-protocol.md.

    python scripts/train_walkforward.py                 # US100 and NATURALGAS
    python scripts/train_walkforward.py --instrument US500

Writes data/walkforward/results_<instrument>.csv and prints every configuration,
not just the best: the protocol requires reporting all of them.
"""

from __future__ import annotations

import argparse
import warnings
from pathlib import Path

import numpy as np
import pandas as pd
from sklearn.ensemble import HistGradientBoostingClassifier, RandomForestClassifier
from sklearn.impute import SimpleImputer
from sklearn.linear_model import LogisticRegression
from sklearn.pipeline import make_pipeline
from sklearn.preprocessing import StandardScaler
from xgboost import XGBClassifier

from tradingbud_ml import dataset
from tradingbud_ml.evaluation import trading_metrics

ML_DIR = Path(__file__).resolve().parents[1]
TEST_YEARS = [2021, 2022, 2023, 2024, 2025]
MIN_VAL_TRADES = 30
SOLID = {"trades": 150, "pf": 1.3, "exp": 0.10, "years_positive": 4}

MODELS = {
    "logreg": lambda: make_pipeline(SimpleImputer(strategy="median"), StandardScaler(),
                                    LogisticRegression(C=0.1, max_iter=3000)),
    "rf": lambda: make_pipeline(SimpleImputer(strategy="median"),
                                RandomForestClassifier(n_estimators=300, min_samples_leaf=50,
                                                       max_features=0.3, n_jobs=-1,
                                                       random_state=0)),
    "hgb": lambda: HistGradientBoostingClassifier(max_depth=4, learning_rate=0.05, max_iter=300,
                                                  l2_regularization=1.0, random_state=0),
    "xgb": lambda: XGBClassifier(n_estimators=400, max_depth=4, learning_rate=0.03,
                                 subsample=0.8, colsample_bytree=0.8, min_child_weight=20,
                                 n_jobs=-1, random_state=0),
}


def load_events(instrument: str) -> pd.DataFrame:
    path = ML_DIR / f"data/events_{instrument}.parquet"
    if path.exists():
        return pd.read_parquet(path)
    candles = pd.read_parquet(ML_DIR / "data/candles.parquet")
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        df = dataset.build(candles, instrument)
    df.to_parquet(path, index=False)
    return df


def sequence(df: pd.DataFrame, exit_name: str, threshold: float) -> np.ndarray:
    """One position at a time: the best-scoring passing event per bar."""
    cand = df[df.score > threshold].sort_values("score", ascending=False).drop_duplicates("bar")
    taken, busy_until = [], -1
    for bar, r, k in cand.sort_values("bar")[["bar", f"r_{exit_name}", f"bars_{exit_name}"]] \
            .itertuples(index=False):
        if bar > busy_until:
            taken.append(r)
            busy_until = bar + k
    return np.asarray(taken)


def pick_threshold(val: pd.DataFrame, exit_name: str) -> float:
    best_t, best_exp = -np.inf, -np.inf
    for t in [-np.inf, *np.quantile(val.score, np.arange(0.05, 0.95, 0.05))]:
        r = sequence(val, exit_name, t)
        if len(r) >= MIN_VAL_TRADES and r.mean() > best_exp:
            best_t, best_exp = t, r.mean()
    return best_t


def walk_forward(df: pd.DataFrame, feats: list[str], exit_name: str, model_name: str | None):
    rcol = f"r_{exit_name}"
    data = df[df[rcol].notna()].copy()
    yearly = {}
    for y in TEST_YEARS:
        train, val, test = (data[data.year < y - 1].copy(), data[data.year == y - 1].copy(),
                            data[data.year == y].copy())
        if model_name is None:  # no-ML baseline: every event, first per bar
            test["score"] = 1.0
            yearly[y] = sequence(test, exit_name, 0.0)
            continue
        model = MODELS[model_name]()
        model.fit(train[feats].to_numpy(np.float64), (train[rcol] > 0).astype(int))
        val["score"] = model.predict_proba(val[feats].to_numpy(np.float64))[:, 1]
        test["score"] = model.predict_proba(test[feats].to_numpy(np.float64))[:, 1]
        yearly[y] = sequence(test, exit_name, pick_threshold(val, exit_name))
    return yearly


def summarize(yearly: dict, baseline_exp: float | None) -> dict:
    allr = np.concatenate(list(yearly.values()))
    m = trading_metrics(allr)
    per_year = {y: (round(r.mean(), 3) if len(r) else None) for y, r in yearly.items()}
    years_pos = sum(1 for r in yearly.values() if len(r) and r.sum() > 0)
    out = {"trades": m.trades, "win%": round(m.win_rate * 100, 1),
           "pf": round(m.profit_factor, 2), "exp_r": round(m.expectancy_r, 3),
           "total_r": round(m.total_r, 1), "max_dd_r": round(m.max_drawdown_r, 1),
           "years_pos": years_pos, **{f"exp_{y}": v for y, v in per_year.items()}}
    if baseline_exp is not None:
        out["solid"] = (m.trades >= SOLID["trades"] and m.profit_factor >= SOLID["pf"]
                        and m.expectancy_r >= SOLID["exp"]
                        and years_pos >= SOLID["years_positive"]
                        and m.expectancy_r > baseline_exp)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--instrument", action="append")
    args = ap.parse_args()
    out_dir = ML_DIR / "data/walkforward"
    out_dir.mkdir(parents=True, exist_ok=True)
    pd.set_option("display.width", 250)
    pd.set_option("display.max_columns", 30)

    for instrument in args.instrument or ["US100", "NATURALGAS"]:
        df = load_events(instrument)
        feats = dataset.feature_columns(df)
        df[feats] = df[feats].astype(np.float64)
        print(f"\n=== {instrument}: {len(df):,} events, {len(feats)} features, "
              f"{df.ts.min():%Y-%m} to {df.ts.max():%Y-%m}")
        rows = []
        for exit_name in dataset.EXITS:
            base = summarize(walk_forward(df, feats, exit_name, None), None)
            rows.append({"exit": exit_name, "model": "no-ML", **base})
            for model_name in MODELS:
                res = summarize(walk_forward(df, feats, exit_name, model_name), base["exp_r"])
                rows.append({"exit": exit_name, "model": model_name, **res})
        table = pd.DataFrame(rows)
        table.to_csv(out_dir / f"results_{instrument}.csv", index=False)
        print(table.to_string(index=False))


if __name__ == "__main__":
    main()
