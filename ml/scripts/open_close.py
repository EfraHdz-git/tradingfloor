"""Round 13: New York open and close strategies on 15-minute US100/US500
(docs/training-protocol.md, "Round 13 protocol").

    python scripts/open_close.py
"""

from __future__ import annotations

from pathlib import Path

import numpy as np
import pandas as pd

ML = Path(__file__).resolve().parents[1]
SPREAD = {"US100": 1.8, "US500": 0.4}
OPEN_SPREAD_MULT = 2.0


def session(inst: str) -> pd.DataFrame:
    m = pd.read_parquet(ML / f"data/capital/{inst}_MINUTE_15.parquet")
    et = m.ts.dt.tz_localize("UTC").dt.tz_convert("America/New_York")
    return m.assign(date=et.dt.date, key=et.dt.hour * 100 + et.dt.minute)


def bar(m: pd.DataFrame, key: int) -> pd.DataFrame:
    return m[m.key == key].set_index("date")[["open", "high", "low", "close"]]


def trades(inst: str) -> pd.DataFrame:
    m = session(inst)
    b930, b1545 = bar(m, 930), bar(m, 1545)
    sp = SPREAD[inst]
    out = []

    # gap15: overnight gap -> trade the 9:30 bar
    prev_close = b1545.close.shift(1)
    g = pd.DataFrame({"sig": np.sign(b930.open / prev_close - 1), "entry": b930.open,
                      "exit": b930.close}).dropna()
    g = g.assign(gross=g.sig * (g.exit / g.entry - 1) * 1e4,
                 cost=OPEN_SPREAD_MULT * sp / g.entry * 1e4)
    out.append(g.assign(rule="gap15"))

    # last15: day's move 9:30 open -> 15:45 open -> trade the 15:45 bar
    last = pd.DataFrame({"sig": np.sign(b1545.open / b930.open - 1), "entry": b1545.open,
                         "exit": b1545.close}).dropna()
    last = last.assign(gross=last.sig * (last.exit / last.entry - 1) * 1e4,
                       cost=sp / last.entry * 1e4)
    out.append(last.assign(rule="last15"))

    # orb15: first candle direction; enter 9:45 open; stop at the other end; exit 16:00
    rows = []
    day_groups = {d: g for d, g in m[(m.key >= 945) & (m.key <= 1545)].groupby("date")}
    for d, first in b930.iterrows():
        if d not in day_groups or first.close == first.open:
            continue
        s = 1.0 if first.close > first.open else -1.0
        day = day_groups[d].sort_values("key")
        if day.key.iloc[0] != 945:
            continue
        entry = day.open.iloc[0]
        stop = first.low if s > 0 else first.high
        if s * (entry - stop) <= 0:
            continue  # already beyond the stop at entry
        exit_px = day.close.iloc[-1]
        for b in day.itertuples():
            if (s > 0 and b.low <= stop) or (s < 0 and b.high >= stop):
                exit_px = b.open if (s > 0 and b.open < stop) or (s < 0 and b.open > stop) else stop
                break
        rows.append({"date": d, "sig": s, "entry": entry, "exit": exit_px,
                     "gross": s * (exit_px / entry - 1) * 1e4,
                     "cost": OPEN_SPREAD_MULT * sp / entry * 1e4})
    out.append(pd.DataFrame(rows).set_index("date").assign(rule="orb15"))

    t = pd.concat(out).reset_index().rename(columns={"index": "date"})
    t["year"] = pd.to_datetime(t.date).dt.year
    t["instrument"] = inst
    return t


def main():
    pd.set_option("display.width", 200)
    allt = pd.concat([trades(i) for i in SPREAD], ignore_index=True)
    rows = []
    for (inst, rule), g in allt.groupby(["instrument", "rule"]):
        for direction, sign in (("with", 1), ("fade", -1)):
            net = sign * g.gross - g.cost
            h, y26 = net[g.year <= 2025], net[g.year == 2026]
            by_year = net[g.year <= 2025].groupby(g.year[g.year <= 2025]).mean()
            rows.append({"instrument": inst, "rule": rule, "direction": direction,
                         "n": len(h), "gross_bps": round(sign * g.gross[g.year <= 2025].mean(), 2),
                         "net_bps": round(h.mean(), 2),
                         "t": round(h.mean() / h.std(ddof=1) * np.sqrt(len(h)), 2),
                         "y2024": round(by_year.get(2024, np.nan), 2),
                         "y2025": round(by_year.get(2025, np.nan), 2),
                         "net_2026": round(y26.mean(), 2), "n_2026": len(y26)})
    t = pd.DataFrame(rows)
    t["pass"] = (t.t >= 2.5) & (t.y2024 > 0) & (t.y2025 > 0) & (t.net_2026 > 0)
    t.to_csv(ML / "data/walkforward/round13_results.csv", index=False)
    print(t.to_string(index=False))


if __name__ == "__main__":
    main()
