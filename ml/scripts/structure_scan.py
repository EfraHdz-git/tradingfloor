"""Round 16: trendline breaks, support/resistance bounces, and break of structure
again (docs/training-protocol.md, "Round 16 protocol").

Same data, costs, simulation, exits and selection as round 6: only the signals
differ. The simulation is strategy_scan.run with this module's signals.

    python scripts/structure_scan.py

Writes data/walkforward/round16_results.csv and round16_trades.parquet.
"""

from __future__ import annotations

import warnings

import numpy as np
import pandas as pd

import strategy_scan as base

BOS_KEEP = {"BOS_TREND", "BOS_RETEST", "BOS_SWING"}


def pivots(hi: np.ndarray, lo: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    """5-bar fractal swing highs/lows: True at the pivot bar (usable 2 bars later)."""
    n = len(hi)
    sh, sl = np.zeros(n, bool), np.zeros(n, bool)
    for p in range(2, n - 2):
        sh[p] = hi[p] > hi[p - 1] and hi[p] > hi[p - 2] and hi[p] > hi[p + 1] and hi[p] > hi[p + 2]
        sl[p] = lo[p] < lo[p - 1] and lo[p] < lo[p - 2] and lo[p] < lo[p + 1] and lo[p] < lo[p + 2]
    return sh, sl


def last_opposite_swing(piv: list[tuple[int, float]], i: int) -> float | None:
    usable = [v for p, v in piv if p + 2 <= i]
    return usable[-1] if usable else None


def struct_stop(d: int, swing: float | None, entry_ref: float, a: float) -> float | None:
    if swing is None:
        return None
    stop = swing - d * 0.1 * a
    dist = d * (entry_ref - stop) / a
    return stop if np.isfinite(dist) and 0.5 <= dist <= 3.0 else None


def signals(ind: dict, n: int) -> list[tuple[int, str, int, float | None]]:
    hi, lo, cl, a = ind["hi"], ind["lo"], ind["cl"], ind["atr"]
    sh, sl = pivots(hi, lo)
    out: list[tuple[int, str, int, float | None]] = []

    def emit(i: int, name: str, d: int, swing: float | None, ref: float):
        out.append((i, name, d, None))
        stop = struct_stop(d, swing, ref, a[i])
        if stop is not None:
            out.append((i, name + "_SW", d, stop))

    # Break of structure (continuation): round 6's rules, unchanged.
    for s in base.ROUND6_SIGNALS(ind, n):
        if s[1] in BOS_KEEP:
            out.append(s)

    highs = [(p, hi[p]) for p in range(n) if sh[p]]
    lows = [(p, lo[p]) for p in range(n) if sl[p]]
    used_lines: set[tuple[int, int, int]] = set()
    broken: list[tuple[int, int, float, float, int, int]] = []  # (bar, d, slope, icpt, p1, p3)
    last_level_signal: dict[tuple[int, int], int] = {}

    for i in range(60, n - 1):
        ai = a[i]
        if not np.isfinite(ai) or ai <= 0:
            continue
        hs = [(p, v) for p, v in highs if i - 120 <= p and p + 2 <= i]
        ls = [(p, v) for p, v in lows if i - 120 <= p and p + 2 <= i]

        # Trendline break (reversal) and retest.
        for d, piv, opp in ((1, hs, ls), (-1, ls, hs)):
            if len(piv) < 3:
                continue
            (p1, v1), (p2, v2), (p3, v3) = piv[-3:]
            monotone = (v1 > v2 > v3) if d == 1 else (v1 < v2 < v3)
            if not monotone or p3 - p1 < 15 or (d, p1, p3) in used_lines:
                continue
            slope = (v3 - v1) / (p3 - p1)
            if abs(v1 + slope * (p2 - p1) - v2) > 0.2 * ai:
                continue
            line = lambda k: v1 + slope * (k - p1)  # noqa: E731
            if d * (cl[i] - line(i)) > 0.25 * ai:
                used_lines.add((d, p1, p3))
                emit(i, "TL_BREAK", d, last_opposite_swing(opp, i), cl[i])
                broken.append((i, d, slope, v1 - slope * p1, p1, p3))
        keep = []
        for b, d, slope, icpt, p1, p3 in broken:
            if i <= b:
                keep.append((b, d, slope, icpt, p1, p3))
                continue
            lv = icpt + slope * i
            touched = (lo[i] <= lv + 0.25 * ai) if d == 1 else (hi[i] >= lv - 0.25 * ai)
            if touched and d * (cl[i] - lv) > 0:
                opp = ls if d == 1 else hs
                emit(i, "TL_RETEST", d, last_opposite_swing(opp, i), cl[i])
                continue
            if i - b < 10:
                keep.append((b, d, slope, icpt, p1, p3))
        broken = keep

        # Support/resistance bounces.
        for d, piv in ((1, ls), (-1, hs)):
            seen = set()
            for p, v in piv:
                if p in seen:
                    continue
                cluster = [(q, w) for q, w in piv if abs(w - v) <= 0.25 * ai]
                seen.update(q for q, _ in cluster)
                touches = len(cluster)
                if touches < 2:
                    continue
                level = float(np.mean([w for _, w in cluster]))
                key = (d, int(round(level / (0.25 * ai))))
                if i - last_level_signal.get(key, -99) < 5:
                    continue
                rng = hi[i] - lo[i]
                if rng <= 0:
                    continue
                if d == 1:
                    ok = (cl[i - 1] > level and lo[i] <= level + 0.25 * ai and lo[i] >= level - 0.5 * ai
                          and cl[i] > level and cl[i] >= lo[i] + 0.5 * rng)
                    swing = min(lo[i], level)
                else:
                    ok = (cl[i - 1] < level and hi[i] >= level - 0.25 * ai and hi[i] <= level + 0.5 * ai
                          and cl[i] < level and cl[i] <= hi[i] - 0.5 * rng)
                    swing = max(hi[i], level)
                if not ok:
                    continue
                last_level_signal[key] = i
                emit(i, "SR2", d, swing, cl[i])
                if touches >= 3:
                    emit(i, "SR3", d, swing, cl[i])
    return out


def main():
    base.ROUND6_SIGNALS = base.signals
    base.signals = signals  # run() uses the module's signals
    pd.set_option("display.width", 240)
    candles = pd.read_parquet(base.ML / "data/candles.parquet")
    out_dir = base.ML / "data/walkforward"
    all_trades, rows = [], []
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        for instrument in base.INSTRUMENTS:
            for tf in ("H4", "D"):
                raw = base.run(instrument, tf, candles)
                for (strat, ex), g in raw.groupby(["strategy", "exit"]):
                    s = base.sequence(g)
                    all_trades.append(s)
                    d, c, fin = (base.period_stats(s, base.DISCOVERY), base.period_stats(s, base.CONFIRM),
                                 base.period_stats(s, [base.FINAL]))
                    rows.append({"instrument": instrument, "tf": tf, "strategy": strat, "exit": ex,
                                 "n_disc": d["n"], "net_disc": d["mean"], "t_disc": d["t"],
                                 "yrs_disc": d["yrs_pos"], "n_conf": c["n"], "net_conf": c["mean"],
                                 "yrs_conf": c["yrs_pos"], "n_2026": fin["n"], "net_2026": fin["mean"]})
                print(f"done {instrument} {tf}: {len(raw):,} raw trades", flush=True)
    t = pd.DataFrame(rows)
    t["pass_disc"] = (t.net_disc >= 0.10) & (t.t_disc >= 2.5) & (t.n_disc >= 60) & (t.yrs_disc >= 4)
    t["pass_conf"] = t.pass_disc & (t.net_conf > 0.05) & (t.yrs_conf >= 2)
    t.round(3).to_csv(out_dir / "round16_results.csv", index=False)
    pd.concat(all_trades).to_parquet(out_dir / "round16_trades.parquet", index=False)
    print(f"\n{len(t)} configurations; discovery passes {int(t.pass_disc.sum())}; "
          f"confirmed {int(t.pass_conf.sum())}")
    cols = ["instrument", "tf", "strategy", "exit", "n_disc", "net_disc", "t_disc", "yrs_disc",
            "n_conf", "net_conf", "yrs_conf", "n_2026", "net_2026"]
    print("\nDiscovery passes:")
    print(t[t.pass_disc][cols + ["pass_conf"]].round(3).to_string(index=False))
    print("\nBest discovery results with at least 60 trades (for context, not passes):")
    print(t[t.n_disc >= 60].sort_values("t_disc", ascending=False).head(15)[cols].round(3).to_string(index=False))
    print("\nBy strategy family (mean net R in discovery / confirmation, all configs):")
    t["family"] = t.strategy.str.replace("_SW", "", regex=False)
    print(t.groupby("family")[["net_disc", "net_conf"]].mean().round(3).to_string())


if __name__ == "__main__":
    main()
