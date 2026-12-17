import numpy as np
import pandas as pd

from tests.test_dataset import synthetic_candles
from tradingbud_ml import dataset, dataset_tf


def test_resample_buckets_and_close_time():
    h1 = synthetic_candles(n=48)
    bars = dataset_tf.resample(h1, "H4")
    assert len(bars) == 12
    first = h1.iloc[:4]
    assert bars.open[0] == first.open.iloc[0] and bars.close[0] == first.close.iloc[-1]
    assert bars.high[0] == first.high.max() and bars.low[0] == first.low.min()
    assert bars.closes_at[0] == pd.Timestamp("2024-01-01 04:00")


def test_tf_features_do_not_use_future_bars():
    h1 = synthetic_candles(n=3000)
    bars = dataset_tf.resample(h1, "H4")
    full = dataset.indicators(bars, "US100")
    checked = 0
    for i in (200, 400, 600):
        cut = dataset.indicators(bars.iloc[: i + 1].reset_index(drop=True), "US100")
        for (_, _, xa), (_, _, xb) in zip(dataset.features_at(full, i), dataset.features_at(cut, i)):
            for k, v in xa.items():
                assert np.isclose(v, xb[k], equal_nan=True), f"bar {i}: {k} leaks"
                checked += 1
    assert checked > 0


def test_build_charges_costs_and_enters_after_close():
    h1 = synthetic_candles(n=3000)
    df = dataset_tf.build(h1, "US100", "H4")
    assert len(df) > 0
    r = df["r_x20"].dropna()
    assert ((r >= -1.5) & (r <= 2.0)).all()  # can't beat the target; costs only reduce
    assert (df["bars_x20"].dropna() >= 0).all()
