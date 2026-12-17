"""Round 8: MFE regression (docs/training-protocol.md, "Round 8 protocol").

    python scripts/mfe_experiment.py build    # features + outcomes, cached per instrument
    python scripts/mfe_experiment.py run      # walk-forward model and results
"""

from __future__ import annotations

import sys
import warnings
from pathlib import Path

import numpy as np
import pandas as pd
from sklearn.ensemble import HistGradientBoostingRegressor

from tradingbud_ml import dataset, dataset_tf

sys.path.insert(0, str(Path(__file__).resolve().parent))
from strategy_scan import FUNDING, FUNDING_DEFAULT, INSTRUMENTS, SPREAD

ML = Path(__file__).resolve().parents[1]
CACHE = ML / "data/mfe"
HOLD = {"H4": 48, "D": 30}
TARGETS = (1.0, 1.5, 2.0, 2.5, 3.0, 4.0)
BASELINE_T = 2.0
TEST_YEARS = (2021, 2022, 2023, 2024, 2025)
QUANTILES = (0.5, 0.6, 0.7, 0.8, 0.9)


def first_true(mask: np.ndarray) -> int:
    idx = np.flatnonzero(mask)
    return int(idx[0]) if len(idx) else len(mask)


def build(instrument: str, tf: str, candles: pd.DataFrame) -> pd.DataFrame:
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
    for i in range(60, len(bars) - 1 - HOLD[tf]):
        a = ind["atr"][i]
        if not np.isfinite(a) or a <= 0:
            continue
        evs = dataset.features_at(ind, i)
        if not evs:
            continue
        j0 = int(np.searchsorted(h_ts, closes[i]))
        j1 = int(np.searchsorted(h_ts, b_ts[i + 1 + HOLD[tf]]))
        if j0 >= len(h1) or j1 - j0 < 2 or np.diff(h_ts[j0:j1]).max() > gap:
            continue
        entry = op[j0]
        for event, d, x in evs:
            fav = (hi[j0:j1] - entry) * d / a if d == 1 else (entry - lo[j0:j1]) / a
            adv = (entry - lo[j0:j1]) / a if d == 1 else (hi[j0:j1] - entry) / a
            ks = first_true(adv >= 1.0)                       # stop index (or len)
            mfe = float(fav[:ks].max()) if ks > 0 else 0.0     # before the stop hour
            row = {"instrument": instrument, "tf": tf, "ts": pd.Timestamp(b_ts[i]),
                   "year": pd.Timestamp(b_ts[i]).year, "bar": i, "event": event, "dir": d,
                   "mfe": mfe, **x}
            for t in TARGETS:
                kt = first_true(fav >= t)
                if kt < ks:
                    gross, k = t, kt
                elif ks < len(fav):
                    gross, k = -1.0, ks
                else:
                    gross, k = d * (cl[j1 - 1] - entry) / a, len(fav) - 1
                days = (h_ts[j0 + k] - h_ts[j0]) / np.timedelta64(1, "D") + 1 / 24
                row[f"r_{t}"] = gross - spread / a - funding * entry / a * days
                row[f"exit_{t}"] = h_ts[j0 + k]
            row["entry_ts"] = h_ts[j0]
            rows.append(row)
    return pd.DataFrame(rows)


def sequence(df: pd.DataFrame, r_col: pd.Series, exit_col: pd.Series) -> pd.DataFrame:
    """One position at a time per instrument; best predicted candidate per bar."""
    out = []
    d = df.assign(sel_r=r_col.values, sel_exit=exit_col.values)
    for _, g in d.sort_values("pred", ascending=False).drop_duplicates(
            ["instrument", "bar"]).groupby("instrument"):
        busy = np.datetime64("1970-01-01")
        for row in g.sort_values("entry_ts").itertuples():
            if row.entry_ts > busy:
                out.append((row.year, row.sel_r))
                busy = row.sel_exit
    return pd.DataFrame(out, columns=["year", "net"])


def target_for(pred: np.ndarray) -> np.ndarray:
    t = np.full(len(pred), np.nan)
    for x in TARGETS:
        t = np.where(x <= 0.8 * pred, x, t)
    return t


def evaluate(df: pd.DataFrame, feats: list[str]) -> pd.DataFrame:
    df = df.copy()
    inst_cols = pd.get_dummies(df.instrument, prefix="inst", dtype=float)
    df = pd.concat([df, inst_cols], axis=1)
    X_cols = feats + list(inst_cols.columns)
    results = []
    for y in [*TEST_YEARS, 2026]:
        train, val, test = df[df.year < y - 1], df[df.year == y - 1], df[df.year == y]
        model = HistGradientBoostingRegressor(max_depth=4, learning_rate=0.05, max_iter=300,
                                              l2_regularization=1.0, random_state=0)
        model.fit(train[X_cols].to_numpy(np.float64), train.mfe.clip(upper=6.0))
        val = val.assign(pred=model.predict(val[X_cols].to_numpy(np.float64)))
        test = test.assign(pred=model.predict(test[X_cols].to_numpy(np.float64)))

        def rule(part: pd.DataFrame, q: float) -> pd.DataFrame:
            take = part[(part.pred >= q) & np.isfinite(target_for(part.pred.to_numpy()))]
            t = target_for(take.pred.to_numpy())
            r = pd.Series([take.iloc[k][f"r_{t[k]}"] for k in range(len(take))], index=take.index)
            ex = pd.Series([take.iloc[k][f"exit_{t[k]}"] for k in range(len(take))],
                           index=take.index)
            return sequence(take, r, ex)

        best_q, best = None, -np.inf
        for qq in QUANTILES:
            q = float(np.quantile(val.pred, qq))
            s = rule(val, q)
            if len(s) >= 30 and s.net.mean() > best:
                best_q, best = q, s.net.mean()
        model_trades = rule(test, best_q) if best_q is not None else pd.DataFrame(
            columns=["year", "net"])
        base = sequence(test.assign(pred=0.0), test[f"r_{BASELINE_T}"],
                        test[f"exit_{BASELINE_T}"])
        corr = np.corrcoef(test.pred, test.mfe)[0, 1]
        results.append({"year": y, "model_n": len(model_trades),
                        "model_r": model_trades.net.mean() if len(model_trades) else np.nan,
                        "base_n": len(base), "base_r": base.net.mean(),
                        "pred_mfe_corr": corr})
    return pd.DataFrame(results)


def weighted(df: pd.DataFrame, value: str, weight: str) -> float:
    """Trade-weighted mean across years."""
    return float((df[value].fillna(0) * df[weight]).sum() / max(df[weight].sum(), 1))


def main():
    action = sys.argv[1] if len(sys.argv) > 1 else "run"
    CACHE.mkdir(parents=True, exist_ok=True)
    if action == "build":
        candles = pd.read_parquet(ML / "data/candles.parquet")
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            for tf in ("D", "H4"):
                for inst in INSTRUMENTS:
                    path = CACHE / f"{inst}_{tf}.parquet"
                    if path.exists():
                        continue
                    df = build(inst, tf, candles)
                    df.to_parquet(path, index=False)
                    print(f"built {inst} {tf}: {len(df):,} candidates", flush=True)
        return
    pd.set_option("display.width", 200)
    for tf in ("D", "H4"):
        df = pd.concat([pd.read_parquet(CACHE / f"{i}_{tf}.parquet") for i in INSTRUMENTS],
                       ignore_index=True)
        df = df[df.ts >= "2018-01-01"]
        feats = [c for c in dataset.feature_columns(df) if not c.startswith(("exit_", "r_"))
                 and c not in ("mfe", "entry_ts")]
        df[feats] = df[feats].astype(np.float64)
        res = evaluate(df, feats)
        hist = res[res.year <= 2025]
        print(f"\n=== {tf}: {len(df):,} candidates, {len(feats)} features")
        print(res.round(3).to_string(index=False))
        print(f"2021-25 pooled: model {weighted(hist, 'model_r', 'model_n'):+.3f}R on "
              f"{hist.model_n.sum()} trades ({(hist.model_r > 0).sum()}/5 years positive) vs "
              f"baseline {weighted(hist, 'base_r', 'base_n'):+.3f}R on {hist.base_n.sum()}")
        res.to_csv(ML / f"data/walkforward/round8_{tf}.csv", index=False)


if __name__ == "__main__":
    main()
