"""Natural gas fundamentals as point-in-time daily features.

Every row carries `known_at`: the earliest UTC time the values were public.
Features are joined to a bar only if known_at <= the bar's close, so nothing
from the future can leak in.

- Storage (EIA weekly, Lower 48): week ending Friday W is released Thursday
  W+6 at 10:30 ET, or later in holiday weeks. Treated as known at W+8 days 00:00
  (after the Friday daily bar closes). Values are EIA's latest revisions, not
  the first print; revisions are small.
- Weather (Open-Meteo archive, 8 gas-demand cities): degree days per day,
  treated as known 2 days later. Normals come only from earlier years.
"""

from __future__ import annotations

from pathlib import Path

import numpy as np
import pandas as pd


def storage_features(xls: Path) -> pd.DataFrame:
    raw = pd.read_excel(xls, sheet_name="html_report_history", header=6)
    raw = raw.rename(columns={raw.columns[0]: "week_end"})
    total = next(c for c in raw.columns if "total" in str(c).lower())
    s = raw[["week_end", total]].rename(columns={total: "level"})
    s = s[pd.to_datetime(s.week_end, errors="coerce").notna()].copy()
    s["week_end"] = pd.to_datetime(s.week_end)
    s["level"] = pd.to_numeric(s.level, errors="coerce")
    s = s.dropna().sort_values("week_end").reset_index(drop=True)
    s["change"] = s.level.diff()
    s["woy"] = s.week_end.dt.isocalendar().week.astype(int).clip(upper=52)
    s["year"] = s.week_end.dt.year

    # Five-year averages for the same week, from the five previous years only.
    avg_level, avg_change = [], []
    for row in s.itertuples():
        prior = s[(s.woy == row.woy) & (s.year < row.year) & (s.year >= row.year - 5)]
        avg_level.append(prior.level.mean() if len(prior) >= 3 else np.nan)
        avg_change.append(prior.change.mean() if len(prior) >= 3 else np.nan)
    s["level_5y"], s["change_5y"] = avg_level, avg_change

    out = pd.DataFrame({
        "known_at": s.week_end + pd.Timedelta(days=8),
        "stor_vs_5y_pct": (s.level - s.level_5y) / s.level_5y,
        "stor_change_vs_5y": s.change - s.change_5y,
        "stor_change_4w_vs_5y": (s.change - s.change_5y).rolling(4).sum(),
        "stor_yoy_pct": s.level / s.level.shift(52) - 1,
        "stor_change": s.change,
    })
    return out.dropna().reset_index(drop=True)


def weather_features(parquet: Path) -> pd.DataFrame:
    w = pd.read_parquet(parquet)
    w["temp_f"] = w.temp_c * 9 / 5 + 32
    w["dd"] = (65 - w.temp_f).abs()           # heating or cooling degree days
    w["hdd"] = (65 - w.temp_f).clip(lower=0)
    d = w.groupby("date")[["dd", "hdd"]].mean().sort_index()
    d["doy"] = np.minimum(d.index.dayofyear, 365)
    d["year"] = d.index.year

    # Normal for each day of year from earlier years only (smoothed +-7 days).
    normal = pd.Series(np.nan, index=d.index)
    for y in sorted(d.year.unique()):
        hist = d[(d.year < y) & (d.year >= y - 10)]
        if hist.year.nunique() < 5:
            continue
        clim = hist.groupby("doy").dd.mean().reindex(range(1, 366)).interpolate()
        clim = pd.Series(np.convolve(np.r_[clim.values[-7:], clim.values, clim.values[:7]],
                                     np.ones(15) / 15, mode="valid"), index=clim.index)
        mask = d.year == y
        normal[mask] = clim.reindex(d.doy[mask]).to_numpy()
    d["anom"] = d.dd - normal

    out = pd.DataFrame({
        "known_at": d.index + pd.Timedelta(days=2),
        "dd_7d": d.dd.rolling(7).sum(),
        "dd_7d_anom": d.anom.rolling(7).sum(),
        "dd_30d_anom": d.anom.rolling(30).sum(),
        "hdd_7d": d.hdd.rolling(7).sum(),
    })
    return out.dropna().reset_index(drop=True)


def join(bars_close: pd.Series, table: pd.DataFrame) -> pd.DataFrame:
    """Latest row of `table` known at each bar close (backward as-of join)."""
    left = pd.DataFrame({"closes_at": pd.to_datetime(bars_close).to_numpy()})
    left["_order"] = np.arange(len(left))
    merged = pd.merge_asof(left.sort_values("closes_at"), table.sort_values("known_at"),
                           left_on="closes_at", right_on="known_at", direction="backward")
    return merged.sort_values("_order").drop(columns=["_order", "known_at", "closes_at"]) \
        .reset_index(drop=True)


def load(external_dir: Path) -> pd.DataFrame:
    """Storage and weather features merged on a single known_at timeline."""
    st = storage_features(external_dir / "eia_ngs_history.xls")
    wx = weather_features(external_dir / "weather_daily.parquet")
    both = pd.merge_asof(wx.sort_values("known_at"), st.sort_values("known_at"),
                         on="known_at", direction="backward")
    both = pd.concat([both, pd.merge_asof(st.sort_values("known_at"), wx.sort_values("known_at"),
                                          on="known_at", direction="backward")])
    both = both.sort_values("known_at").drop_duplicates("known_at", keep="last")
    both["season_sin"] = np.sin(2 * np.pi * both.known_at.dt.dayofyear / 365.25)
    both["season_cos"] = np.cos(2 * np.pi * both.known_at.dt.dayofyear / 365.25)
    return both.reset_index(drop=True)
