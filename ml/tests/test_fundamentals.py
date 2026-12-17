import pandas as pd

from tradingbud_ml import fundamentals


def test_join_only_uses_values_already_public():
    table = pd.DataFrame({
        "known_at": pd.to_datetime(["2024-01-05", "2024-01-12", "2024-01-19"]),
        "stor_change": [-100.0, -50.0, 20.0],
    })
    closes = pd.Series(pd.to_datetime(["2024-01-04 00:00", "2024-01-12 00:00", "2024-01-18 23:00",
                                       "2024-01-30 00:00"]))
    out = fundamentals.join(closes, table)
    assert pd.isna(out.stor_change[0])          # nothing public yet
    assert out.stor_change[1] == -50.0          # published exactly at the close
    assert out.stor_change[2] == -50.0          # next report not out yet
    assert out.stor_change[3] == 20.0
