"""2026 out-of-sample replay of the TradeLab US100 (USOII) and US500 (QUINI) models.

The models were trained on 2018-2025, so every 2026 bar is unseen. For each
closed 2026 hourly bar this script runs TradeLab's production inference path
unchanged (same functions, same 200-candle window), records every detected
event with its model score, and simulates outcomes in R:

  label   : the exit the model was trained to predict
            (target tier1_mult x ATR, stop 0.75% of price, fixed horizon)
  bracket : a plain candidate exit for TradingBud (stop 1 ATR, target 1.5 ATR, 24 bars)

R = the stop distance. Spread is charged on every trade. When target and stop
fall in the same bar, the stop is assumed to hit first.

It also checks fidelity: do the replay's entry signals line up with the
trades the live system actually placed?

    python scripts/replay_2026.py --tradelab "<path to TradeLab repo>"
"""

from __future__ import annotations

import argparse
import importlib.util
import json
import sys
import types
from pathlib import Path

import numpy as np
import pandas as pd
import xgboost as xgb

ML_DIR = Path(__file__).resolve().parents[1]
WINDOW = 200  # production CANDLE_FETCH_LIMIT

INSTRUMENTS = {
    # threshold, label tier1 x ATR, label horizon, spread in points (assumed Capital.com typical)
    "US100": {"model": "us100", "live": "USOII_GlobalEvent_Classifier_v0",
                  "threshold": 0.50, "tier1": 0.23, "horizon": 12, "spread": 1.8},
    "US500": {"model": "us500", "live": "QUINI_GlobalEvent_Classifier_v0",
                  "threshold": 0.55, "tier1": 0.75, "horizon": 4, "spread": 0.6},
}
HARD_STOP_PCT = 0.0075
BRACKET = {"stop_atr": 1.0, "target_atr": 1.5, "horizon": 24}


def load_tradelab(tradelab: Path):
    """Load the production prediction module without importing its Flask app."""
    app = types.ModuleType("app")
    app.__path__ = []
    cfg = types.ModuleType("app.config")
    cfg.Config = type("Config", (), {"DB_CONNECTION_STRING": "", "MODEL_DIR": ""})
    sys.modules.update({"app": app, "app.config": cfg})
    path = tradelab / "ml-service/app/services/event_entry_prediction_service.py"
    spec = importlib.util.spec_from_file_location("tl_event_entry", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def score_bar(m, instrument, booster, feature_names, w):
    """Production predict() for one window; returns all events with scores."""
    ts, op, hi, lo, cl, vol = (w[c] for c in ("ts", "open", "high", "low", "close", "volume"))
    n = len(cl)
    e9, e21, e50 = m.ema(cl, 9), m.ema(cl, 21), m.ema(cl, 50)
    r14 = m.rsi(cl, 14)
    a14 = m.atr(hi, lo, cl, 14)
    adx, pdi, mdi = m.adx(hi, lo, cl, 14)
    bbu, bbm, bbl, bbw = m.bollinger(cl, 20, 2.0)
    ml_, ms_, mh_ = m.macd_calc(cl, 12, 26, 9)
    vs = m.volume_sma(vol, 20)
    struct = m.compute_structure(hi, lo, cl, op, ts, n)
    commodity = None
    if instrument == "US500":
        commodity = m.compute_index_features_us500(hi, lo, cl, ts, vol, a14, bbw, pdi, mdi, n)
    i = n - 1
    events = m.detect_events_on_candle(i, hi, lo, cl, op, a14, r14, e9, e21, e50, adx, struct,
                                       event_types_allowed=None)
    out = []
    for event_type, direction, meta in events:
        f = m.extract_features(i, event_type, direction, meta, hi, lo, cl, op, vol,
                               e9, e21, e50, r14, a14, adx, pdi, mdi, bbu, bbm, bbl, bbw,
                               ml_, ms_, mh_, vs, struct, ts, commodity=commodity)
        x = np.array([[f.get(k, 0.0) for k in feature_names]])
        s = float(booster.predict(xgb.DMatrix(x, feature_names=feature_names))[0])
        out.append((event_type, 1 if direction == "long" else -1, s, float(a14[i])))
    return out


def simulate(entry, d, stop_dist, target_dist, fwd, spread):
    """Walk forward bars; return (pnl in R, bars held). Stop wins same-bar ties."""
    stop = entry - d * stop_dist
    target = entry + d * target_dist
    for k, (h, l, c) in enumerate(fwd, start=1):
        if (d == 1 and l <= stop) or (d == -1 and h >= stop):
            return -1.0 - spread / stop_dist, k
        if (d == 1 and h >= target) or (d == -1 and l <= target):
            return target_dist / stop_dist - spread / stop_dist, k
    last = fwd[-1][2] if len(fwd) else entry
    return d * (last - entry) / stop_dist - spread / stop_dist, len(fwd)


def replay(m, instrument, cfg, candles):
    meta_path = ML_DIR / f"models/metadata_event_entry_{cfg['model']}.json"
    meta_names = json.loads(meta_path.read_text())["feature_names"]
    booster = xgb.Booster()
    booster.load_model(str(ML_DIR / f"models/xgb_event_entry_{cfg['model']}.json"))

    c = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    c = c.sort_values("ts").reset_index(drop=True)
    arr = {k: c[k].to_numpy(np.float64) for k in ("open", "high", "low", "close", "volume")}
    arr["ts"] = c["ts"].to_numpy()
    hlc = np.column_stack([arr["high"], arr["low"], arr["close"]])
    start = int(np.searchsorted(c["ts"].to_numpy(), np.datetime64("2026-01-01")))
    last = len(c) - max(cfg["horizon"], BRACKET["horizon"]) - 1  # need forward bars

    rows = []
    for i in range(max(start, WINDOW - 1), last + 1):
        w = {k: v[i - WINDOW + 1: i + 1] for k, v in arr.items()}
        for event_type, d, score, a in score_bar(m, instrument, booster, meta_names, w):
            entry = arr["close"][i]
            hs = HARD_STOP_PCT * entry
            lab_r, lab_k = simulate(entry, d, hs, cfg["tier1"] * a,
                                    hlc[i + 1: i + 1 + cfg["horizon"]], cfg["spread"])
            br_r, br_k = simulate(entry, d, BRACKET["stop_atr"] * a, BRACKET["target_atr"] * a,
                                  hlc[i + 1: i + 1 + BRACKET["horizon"]], cfg["spread"])
            rows.append({"instrument": instrument, "bar": i, "ts": c.ts[i], "event": event_type,
                             "dir": d, "score": score, "atr": a, "label_r": lab_r, "label_bars": lab_k,
                             "label_good": lab_r > 0, "bracket_r": br_r, "bracket_bars": br_k})
    return pd.DataFrame(rows)


def sequenced(ev, threshold, r_col, bars_col):
    """One position at a time: best-scoring event per bar, skip while a trade is open."""
    best = ev[ev.score > threshold].sort_values("score", ascending=False).drop_duplicates("bar")
    taken, busy_until = [], -1
    for row in best.sort_values("bar").itertuples():
        if row.bar > busy_until:
            taken.append(getattr(row, r_col))
            busy_until = row.bar + getattr(row, bars_col)
    return np.array(taken)


def summarize(r):
    if len(r) == 0:
        return {"trades": 0}
    gains, losses = r[r > 0].sum(), -r[r < 0].sum()
    eq = np.cumsum(r)
    dd = (np.maximum.accumulate(np.concatenate([[0], eq]))[1:] - eq).max()
    return {"trades": len(r), "win": round((r > 0).mean() * 100, 1),
                "pf": round(gains / losses, 2) if losses else np.inf,
                "exp_r": round(r.mean(), 3), "total_r": round(r.sum(), 1), "max_dd_r": round(dd, 1)}


def fidelity(ev, instrument, cfg, live):
    lv = live[(live.ml_model_version == cfg["live"]) &
              (live.dca_entry_number.fillna(1) == 1)].copy()
    lv = lv[lv.entry_time >= "2026-01-01"]
    passing = ev[ev.score > cfg["threshold"]]
    keys = set(zip(passing.ts, passing.dir))
    lv["d"] = np.where(lv.direction == "BUY", 1, -1)
    hour = lv.entry_time.dt.floor("h")
    res = {}
    for name, offset in (("prev_bar", pd.Timedelta(hours=1)), ("same_bar", pd.Timedelta(0))):
        res[name] = sum((t, d) in keys for t, d in zip(hour - offset, lv.d))
    return dict(live_first_entries=len(lv), **res)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--tradelab", required=True, type=Path)
    args = ap.parse_args()
    m = load_tradelab(args.tradelab)
    candles = pd.read_parquet(ML_DIR / "data/candles.parquet")
    live = pd.read_parquet(ML_DIR / "data/live_trades.parquet")
    out = ML_DIR / "data/replay"
    out.mkdir(parents=True, exist_ok=True)

    for instrument, cfg in INSTRUMENTS.items():
        ev = replay(m, instrument, cfg, candles)
        ev.to_parquet(out / f"events_{instrument}.parquet", index=False)
        print(f"\n=== {instrument}: {ev.bar.nunique()} bars with events, {len(ev)} events, "
              f"{ev.ts.min():%Y-%m-%d} to {ev.ts.max():%Y-%m-%d}")
        print("fidelity vs live:", fidelity(ev, instrument, cfg, live))
        for policy, r_col, b_col in (("label", "label_r", "label_bars"),
                                     ("bracket", "bracket_r", "bracket_bars")):
            print(f"-- exit policy: {policy}")
            for name, thr in (("no ML (all events)", -1.0), ("ML @ production", cfg["threshold"]),
                              ("ML @ 0.60", 0.60), ("ML @ 0.40", 0.40)):
                print(f"   {name:22s}", summarize(sequenced(ev, thr, r_col, b_col)))


if __name__ == "__main__":
    main()
