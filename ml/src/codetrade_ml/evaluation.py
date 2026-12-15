"""Trading metrics used to compare models and decide promotions.

Classification metrics (AUC, precision, F1) say whether the model ranks setups
well; trading metrics say whether acting on it makes money. A model is only
promoted when both hold on data it has never seen. P&L is measured in R
(multiples of the risk taken) so results are comparable across position sizes.
"""

from __future__ import annotations

from dataclasses import dataclass

import numpy as np


@dataclass(frozen=True)
class TradingMetrics:
    trades: int
    win_rate: float
    profit_factor: float
    expectancy_r: float
    max_drawdown_r: float
    total_r: float


def trading_metrics(pnl_r: list[float] | np.ndarray) -> TradingMetrics:
    r = np.asarray(pnl_r, dtype=float)
    if r.size == 0:
        return TradingMetrics(0, 0.0, 0.0, 0.0, 0.0, 0.0)
    gains = r[r > 0].sum()
    losses = -r[r < 0].sum()
    equity = np.cumsum(r)
    drawdown = np.maximum.accumulate(np.concatenate([[0.0], equity]))[1:] - equity
    return TradingMetrics(
        trades=int(r.size),
        win_rate=float((r > 0).mean()),
        profit_factor=float(gains / losses) if losses > 0 else float("inf"),
        expectancy_r=float(r.mean()),
        max_drawdown_r=float(drawdown.max()),
        total_r=float(r.sum()),
    )


@dataclass(frozen=True)
class PromotionGate:
    """Minimum bar for a challenger to replace the champion."""

    min_trades: int = 100
    min_profit_factor: float = 1.3
    min_expectancy_r: float = 0.05
    max_drawdown_r: float = 15.0

    def passes(self, m: TradingMetrics) -> tuple[bool, list[str]]:
        reasons = []
        if m.trades < self.min_trades:
            reasons.append(f"only {m.trades} trades, need {self.min_trades}")
        if m.profit_factor < self.min_profit_factor:
            reasons.append(f"profit factor {m.profit_factor:.2f} < {self.min_profit_factor}")
        if m.expectancy_r < self.min_expectancy_r:
            reasons.append(f"expectancy {m.expectancy_r:.3f}R < {self.min_expectancy_r}R")
        if m.max_drawdown_r > self.max_drawdown_r:
            reasons.append(f"drawdown {m.max_drawdown_r:.1f}R > {self.max_drawdown_r}R")
        return (not reasons, reasons)
