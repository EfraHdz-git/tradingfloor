"""Round 15: NATURALGAS EMA21 bounce, 1 ATR stop / 3 ATR target, across timeframes
(docs/training-protocol.md, "Round 15 protocol").

    python scripts/ng_ema21_timeframes.py
"""

from __future__ import annotations

import warnings
from pathlib import Path

import numpy as np
import pandas as pd

from tradingbud_ml import dataset
from tradingbud_ml import tl_features as f

ML = Path(__file__).resolve().parents[1]
SPREAD, FUNDING = 0.005, 0.00011
STOP_ATR, TARGET_ATR, HOLD_BARS = 1.0, 3.0, 30
MAX_GAP = np.timedelta64(80, "h")
# timeframe: (base data, pandas frequency, base bars per bucket)
TIMEFRAMES = {"5m": ("m5", "5min", 1), "15m": ("m15", "15min", 1), "30m": ("m15", "30min", 2),
              "1h": ("h1", "1h", 1), "4h": ("h1", "4h", 4), "8h": ("h1", "8h", 8),
              "D": ("h1", "1D", 24)}


def load_base() -> dict[str, pd.DataFrame]:
    c = pd.read_parquet(ML / "data/candles.parquet")
    ng = c[c.epic == "NATURALGAS"]
    base = {
        "h1": ng[ng.resolution == "HOUR"],
        "m15": ng[ng.resolution == "MINUTE_15"],
        "m5": pd.read_parquet(ML / "data/capital/NATURALGAS_MINUTE_5.parquet"),
    }
    return {k: v[["ts", "open", "high", "low", "close", "volume"]].sort_values("ts")
            .drop_duplicates("ts").reset_index(drop=True) for k, v in base.items()}


def resample(base: pd.DataFrame, freq: str, per_bucket: int) -> pd.DataFrame:
    if per_bucket == 1:
        bars = base.copy()
        step = pd.Timedelta(freq)
        bars["closes_at"] = bars.ts + step
        return bars.reset_index(drop=True)
    g = base.assign(bucket=base.ts.dt.floor(freq)).groupby("bucket")
    bars = g.agg(open=("open", "first"), high=("high", "max"), low=("low", "min"),
                 close=("close", "last"), volume=("volume", "sum"), n=("ts", "size"),
                 last=("ts", "max")).reset_index().rename(columns={"bucket": "ts"})
    min_n = max(1, per_bucket // 2)
    bars = bars[bars.n >= min_n].reset_index(drop=True)
    step = base.ts.diff().median()
    bars["closes_at"] = bars["last"] + step
    return bars


def first_true(mask: np.ndarray) -> int:
    idx = np.flatnonzero(mask)
    return int(idx[0]) if len(idx) else len(mask)


def run(tf: str, base_all: dict[str, pd.DataFrame]) -> pd.DataFrame:
    base_key, freq, per = TIMEFRAMES[tf]
    base = base_all[base_key]
    bars = resample(base, freq, per)
    ind = dataset.indicators(bars, "OTHER")
    b_ts, closes = bars.ts.to_numpy(), bars.closes_at.to_numpy()
    s_ts = base.ts.to_numpy()
    op, hi, lo, cl = (base[k].to_numpy(np.float64) for k in ("open", "high", "low", "close"))
    rows, busy = [], np.datetime64("1970-01-01")
    for i in range(60, len(bars) - HOLD_BARS - 1):
        a = ind["atr"][i]
        if not np.isfinite(a) or a <= 0:
            continue
        evs = f.detect_events_on_candle(i, ind["hi"], ind["lo"], ind["cl"], ind["op"], ind["atr"],
                                        ind["rsi"], ind["e9"], ind["e21"], ind["e50"], ind["adx"],
                                        ind["struct"], event_types_allowed={"EMA_BOUNCE"})
        evs = [e for e in evs if e[0] == "EMA21_BOUNCE"]
        if not evs:
            continue
        j0 = int(np.searchsorted(s_ts, closes[i]))
        if j0 >= len(base) or s_ts[j0] < busy:
            continue
        j1 = int(np.searchsorted(s_ts, b_ts[i + 1 + HOLD_BARS]))
        if j1 - j0 < 2 or np.diff(s_ts[j0:j1]).max() > MAX_GAP:
            continue
        d = 1 if evs[0][1] == "long" else -1
        entry, r = op[j0], STOP_ATR * a
        stop, target = entry - d * r, entry + d * TARGET_ATR * a
        h, low = hi[j0:j1], lo[j0:j1]
        ks = first_true(low <= stop) if d == 1 else first_true(h >= stop)
        kt = first_true(h >= target) if d == 1 else first_true(low <= target)
        if ks <= kt and ks < len(h):
            gross, k = -1.0, ks
        elif kt < len(h):
            gross, k = TARGET_ATR / STOP_ATR, kt
        else:
            gross, k = d * (cl[j1 - 1] - entry) / r, len(h) - 1
        days = (s_ts[j0 + k] - s_ts[j0]) / np.timedelta64(1, "D") + 1 / 288
        net = gross - SPREAD / r - FUNDING * entry / r * days
        busy = s_ts[j0 + k]
        rows.append({"year": pd.Timestamp(b_ts[i]).year, "net": net, "gross": gross,
                     "cost": gross - net, "days": days, "atr_pct": a / entry * 100})
    return pd.DataFrame(rows)


def main():
    pd.set_option("display.width", 220)
    base = load_base()
    out = []
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        for tf in TIMEFRAMES:
            t = run(tf, base)
            hist, y26 = t[t.year <= 2025], t[t.year == 2026]
            yearly = hist.groupby("year").net.sum()
            n = len(hist)
            out.append({"timeframe": tf, "years": f"{hist.year.min()}-{hist.year.max()}",
                        "trades": n, "per_year": round(n / max(len(yearly), 1), 0),
                        "atr_%": round(hist.atr_pct.median(), 2),
                        "gross_R": round(hist.gross.mean(), 3), "cost_R": round(hist.cost.mean(), 3),
                        "net_R": round(hist.net.mean(), 3),
                        "t": round(hist.net.mean() / hist.net.std(ddof=1) * np.sqrt(n), 2),
                        "yrs_pos": f"{int((yearly > 0).sum())}/{len(yearly)}",
                        "n_2026": len(y26), "net_2026": round(y26.net.mean(), 3),
                        "avg_days": round(hist.days.mean(), 2)})
    t = pd.DataFrame(out)
    t.to_csv(ML / "data/walkforward/round15_results.csv", index=False)
    print(t.to_string(index=False))


if __name__ == "__main__":
    main()
