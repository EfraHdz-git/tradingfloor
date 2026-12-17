"""Build the event dataset: one row per detected event, with causal features
and simulated outcomes under each fixed exit (see docs/training-protocol.md)."""

from __future__ import annotations

import numpy as np
import pandas as pd

from tradingbud_ml import tl_features as f

# Assumed typical Capital.com spreads in price points.
SPREAD = {"US100": 1.8, "US500": 0.6, "NATURALGAS": 0.006}

EXITS = {
    "b10": {"stop_atr": 1.0, "target_atr": 1.0, "horizon": 12},
    "b15": {"stop_atr": 1.0, "target_atr": 1.5, "horizon": 24},
    "b20": {"stop_atr": 1.0, "target_atr": 2.0, "horizon": 48},
}
WARMUP = 60
MAX_GAP = pd.Timedelta(hours=80)  # longer than a weekend: a data hole, not a market close


def indicators(c: pd.DataFrame, instrument: str) -> dict:
    ts = c["ts"].to_numpy()
    op, hi, lo, cl, vol = (c[k].to_numpy(np.float64) for k in ("open", "high", "low", "close", "volume"))
    n = len(cl)
    a14 = f.atr(hi, lo, cl, 14)
    adx, pdi, mdi = f.adx(hi, lo, cl, 14)
    bbu, bbm, bbl, bbw = f.bollinger(cl, 20, 2.0)
    macd_l, macd_s, macd_h = f.macd_calc(cl, 12, 26, 9)
    ind = {
        "ts": ts, "op": op, "hi": hi, "lo": lo, "cl": cl, "vol": vol,
        "e9": f.ema(cl, 9), "e21": f.ema(cl, 21), "e50": f.ema(cl, 50),
        "rsi": f.rsi(cl, 14), "atr": a14, "adx": adx, "pdi": pdi, "mdi": mdi,
        "bbu": bbu, "bbm": bbm, "bbl": bbl, "bbw": bbw,
        "macd_l": macd_l, "macd_s": macd_s, "macd_h": macd_h,
        "vs": f.volume_sma(vol, 20),
        "struct": f.compute_structure(hi, lo, cl, op, ts, n),
        "commodity": None,
    }
    if instrument == "NATURALGAS":
        ind["commodity"] = f.compute_commodity_features_ng(hi, lo, cl, ts, a14, bbw, pdi, mdi, n)
    elif instrument in ("US100", "US500"):
        ind["commodity"] = f.compute_index_features_us500(hi, lo, cl, ts, vol, a14, bbw, pdi, mdi, n)
    return ind


def features_at(ind: dict, i: int) -> list[tuple[str, int, dict]]:
    """All events on bar i with their feature dicts. Uses only bars <= i."""
    out = []
    events = f.detect_events_on_candle(
        i, ind["hi"], ind["lo"], ind["cl"], ind["op"], ind["atr"], ind["rsi"],
        ind["e9"], ind["e21"], ind["e50"], ind["adx"], ind["struct"])
    for event_type, direction, meta in events:
        x = f.extract_features(
            i, event_type, direction, meta, ind["hi"], ind["lo"], ind["cl"], ind["op"], ind["vol"],
            ind["e9"], ind["e21"], ind["e50"], ind["rsi"], ind["atr"], ind["adx"], ind["pdi"],
            ind["mdi"], ind["bbu"], ind["bbm"], ind["bbl"], ind["bbw"], ind["macd_l"],
            ind["macd_s"], ind["macd_h"], ind["vs"], ind["struct"], ind["ts"],
            commodity=ind["commodity"])
        out.append((event_type, 1 if direction == "long" else -1, x))
    return out


def simulate(entry, d, stop_dist, target_dist, hi, lo, cl, spread):
    """Outcome in R over the given forward bars. Stop wins same-bar ties."""
    stop, target = entry - d * stop_dist, entry + d * target_dist
    cost = spread / stop_dist
    for k in range(len(hi)):
        if (d == 1 and lo[k] <= stop) or (d == -1 and hi[k] >= stop):
            return -1.0 - cost, k + 1
        if (d == 1 and hi[k] >= target) or (d == -1 and lo[k] <= target):
            return target_dist / stop_dist - cost, k + 1
    return d * (cl[-1] - entry) / stop_dist - cost, len(hi)


def build(candles: pd.DataFrame, instrument: str) -> pd.DataFrame:
    c = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    c = c.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    ind = indicators(c, instrument)
    ts, op, hi, lo, cl = ind["ts"], ind["op"], ind["hi"], ind["lo"], ind["cl"]
    spread = SPREAD[instrument]
    rows = []
    for i in range(WARMUP, len(c) - 1):
        a = ind["atr"][i]
        if not np.isfinite(a) or a <= 0:
            continue
        evs = features_at(ind, i)
        if not evs:
            continue
        entry = op[i + 1]
        for event_type, d, x in evs:
            row = {"ts": pd.Timestamp(ts[i]), "bar": i, "event": event_type, "dir": d, "atr": a, **x}
            for name, e in EXITS.items():
                j = min(i + 1 + e["horizon"], len(c))
                span_ok = j - (i + 1) == e["horizon"] and \
                    pd.Timestamp(ts[j - 1]) - pd.Timestamp(ts[i]) <= pd.Timedelta(hours=e["horizon"]) + MAX_GAP
                if span_ok:
                    r, k = simulate(entry, d, e["stop_atr"] * a, e["target_atr"] * a,
                                    hi[i + 1:j], lo[i + 1:j], cl[i + 1:j], spread)
                else:
                    r, k = np.nan, np.nan  # outcome unknown: end of data or a data hole
                row[f"r_{name}"], row[f"bars_{name}"] = r, k
            rows.append(row)
    df = pd.DataFrame(rows)
    df["year"] = df.ts.dt.year
    return df


def feature_columns(df: pd.DataFrame) -> list[str]:
    skip = {"ts", "closes_at", "bar", "event", "dir", "atr", "year"}
    return [c for c in df.columns
            if c not in skip and not c.startswith(("r_", "bars_")) and pd.api.types.is_numeric_dtype(df[c])]
