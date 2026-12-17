import math

from tradingbud_ml.evaluation import PromotionGate, trading_metrics


def test_metrics_basic():
    m = trading_metrics([2.0, -1.0, 2.0, -1.0, -1.0])
    assert m.trades == 5
    assert m.win_rate == 0.4
    assert math.isclose(m.profit_factor, 4 / 3)
    assert math.isclose(m.total_r, 1.0)
    # Equity path 2, 1, 3, 2, 1 -> worst drop from peak 3 is 2R.
    assert math.isclose(m.max_drawdown_r, 2.0)


def test_drawdown_counts_losses_from_start():
    assert math.isclose(trading_metrics([-1.0, -1.0, 3.0]).max_drawdown_r, 2.0)


def test_empty():
    assert trading_metrics([]).trades == 0


def test_gate_rejects_small_sample():
    ok, reasons = PromotionGate().passes(trading_metrics([2.0] * 10))
    assert not ok
    assert "only 10 trades" in reasons[0]
