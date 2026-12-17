import numpy as np
import pandas as pd
import pytest

from tradingbud_ml import dataset


def synthetic_candles(n=1500, seed=7, epic="US100"):
    rng = np.random.default_rng(seed)
    ts = pd.date_range("2024-01-01", periods=n, freq="h")
    close = 15000 + np.cumsum(rng.normal(0, 20, n))
    open_ = np.concatenate([[close[0]], close[:-1]])
    high = np.maximum(open_, close) + rng.uniform(1, 15, n)
    low = np.minimum(open_, close) - rng.uniform(1, 15, n)
    return pd.DataFrame({"epic": epic, "resolution": "HOUR", "ts": ts, "open": open_,
                         "high": high, "low": low, "close": close,
                         "volume": rng.uniform(100, 1000, n)})


@pytest.mark.parametrize("epic", ["US100", "NATURALGAS"])
def test_features_do_not_use_future_bars(epic):
    """Features at bar i must be identical whether or not later bars exist."""
    c = synthetic_candles(epic=epic)
    if epic == "NATURALGAS":
        for k in ("open", "high", "low", "close"):
            c[k] = c[k] / 5000  # NG-like price scale
    full = dataset.indicators(c, epic)
    checked = 0
    for i in (400, 800, 1200):
        cut = dataset.indicators(c.iloc[: i + 1].reset_index(drop=True), epic)
        a, b = dataset.features_at(full, i), dataset.features_at(cut, i)
        assert [(e, d) for e, d, _ in a] == [(e, d) for e, d, _ in b]
        for (_, _, xa), (_, _, xb) in zip(a, b):
            for k, v in xa.items():
                assert np.isclose(v, xb[k], equal_nan=True), f"bar {i}: {k} leaks future data"
                checked += 1
    assert checked > 0, "no events detected; leakage test checked nothing"


def test_simulate_stop_first_on_same_bar():
    r, k = dataset.simulate(100.0, 1, 1.0, 1.0, np.array([101.5]), np.array([98.5]),
                            np.array([100.0]), spread=0.0)
    assert (r, k) == (-1.0, 1)


def test_simulate_target_and_timeout():
    r, _ = dataset.simulate(100.0, -1, 2.0, 3.0, np.array([100.5]), np.array([96.0]),
                            np.array([97.0]), spread=0.0)
    assert r == 1.5
    r, k = dataset.simulate(100.0, 1, 2.0, 3.0, np.array([101.0, 101.0]),
                            np.array([99.5, 99.5]), np.array([100.5, 101.0]), spread=0.2)
    assert np.isclose(r, 0.5 - 0.1) and k == 2
