# Research: open-source trading and ML projects (web research, 2026-12-17)

Star counts are approximate (GitHub API, 2026-12-17). "Active" means a push in
Nov–Dec 2026.

## Projects

| Project | Stars / activity | What it is | For us |
|---|---|---|---|
| [freqtrade](https://github.com/freqtrade/freqtrade) + FreqAI | ~58k, active, GPL-3.0 | Crypto bot: backtest, optimize, dry run, live; FreqAI retrains ML on a sliding window | Copy its `lookahead-analysis` and `recursive-analysis` checks, lower-timeframe detail for fills, and walk-forward retraining. Crypto only; no slippage in fills. |
| [NautilusTrader](https://github.com/nautechsystems/nautilus_trader) | ~32k, active, LGPL | Event-driven engine; same strategy code in backtest and live | Design reference for our Go engine: one code path for backtest, paper and live. |
| [QuantConnect Lean](https://github.com/QuantConnect/Lean) | ~23k, active, Apache-2.0 | Engine with pluggable fee, slippage, fill, margin and financing models; supports CFDs and FX | Copy its cost "reality models", especially overnight financing. |
| [vectorbt](https://github.com/polakowo/vectorbt) | ~10k, active (PRO is paid) | Fast vectorized backtests and parameter sweeps | Good for parameter-stability heatmaps; makes it easy to test too many variants. |
| [Microsoft Qlib](https://github.com/microsoft/qlib) | ~51k, active, MIT | End-to-end ML quant platform | Copy its experiment structure: fixed train/valid/test segments, config-driven runs, recorded artifacts. Built for equities. |
| [machine-learning-for-trading](https://github.com/stefan-jansen/machine-learning-for-trading) | ~22k, active | Code for the ML4T book | Best educational reference for the ML pipeline. |
| [mlfinlab](https://github.com/hudson-and-thames/mlfinlab) | ~5k, last push 2023 | López de Prado methods | Not open source (paid licence); implement purged CV ourselves. |
| [FinRL](https://github.com/AI4Finance-Foundation/FinRL), [TensorTrade](https://github.com/tensortrade-org/tensortrade) | ~17k, ~7.4k | Reinforcement-learning trading | Mostly demos; one test split, no walk-forward. Caution. |
| [backtrader](https://github.com/mementum/backtrader) | ~24k, last push 2024 | Classic Python backtester | Unmaintained; avoid for new work. |
| [TradingAgents](https://github.com/TauricResearch/TradingAgents) | ~127k, active | Multi-agent LLM "trading firm" | Backtest covers Jan–Mar 2024 on 3 stocks (Sharpe > 8 on AAPL); look-ahead concern raised in issue #805. Not evidence. |
| [ai-hedge-fund](https://github.com/virattt/ai-hedge-fund) | ~65k, active | LLM investor-persona agents | Its README says it doesn't trade and is educational only. |
| [awesome-systematic-trading](https://github.com/paperswithbacktest/awesome-systematic-trading) | ~16.5k | Libraries plus strategies replicated from papers | Across 4,843 replicated papers: median Sharpe 0.37, only 48% reach t > 1.96. |
| [awesome-quant](https://github.com/wilsonfreitas/awesome-quant) | ~31k | Curated tool list | For finding tools. |
| Capital.com official: [Postman collection](https://github.com/capital-com-sv/capital-api-postman), [Java samples](https://github.com/capital-com-sv/api-java-samples) | small | Official API references (live and demo) | Authoritative endpoint reference. |
| Capital.com community clients (Python and Go, e.g. `iribeirocampos/capital`, `gromson/capitalcom`, `SimonTarara62/capitalcom-cli`) | 0–10 stars each | Unofficial wrappers | Read only for reference; we own our Go client. |

## Lessons for TradingFloor

1. **Automated bias checks in CI**:
   - Look-ahead: rerun on truncated data and compare. We have this for features
     (`tests/test_dataset*.py`).
   - Warm-up: recompute indicators such as EMA21 with different amounts of
     history and flag differences. We don't have this yet; add it for the Go
     indicator code.
2. **Simulate inside the bar.** We walk stops and targets through hourly candles
   for H4 and daily strategies. Still to add: slippage on top of the spread.
3. **Explicit cost models**: spread, slippage, overnight financing, margin, per
   instrument (Lean's approach).
4. **Experiment records** (Qlib's approach): fixed segments, config-driven runs,
   recorded artifacts, and a count of every variant tried.
5. **Correct for multiple testing**: probability of backtest overfitting (CSCV)
   and deflated Sharpe against the number of variants; check parameter
   neighbours (for example EMA 18–25 for the natural gas rule).
6. **One code path for backtest, paper and live** (NautilusTrader), then
   paper-trade on the Capital.com demo and compare real fills and spreads with
   the backtest.

## Warning signs

- Huge star counts are not evidence (TradingAgents, ai-hedge-fund).
- LLM look-ahead: "LLM Trading Agents Earn Beta, Not Alpha" (arXiv 2611.19530):
  no significant alpha across 91 runs, about 78% of returns from market
  exposure. FINSABER (arXiv 2505.07078): LLM advantages fade over 20 years.
- Short test windows, one asset, no costs, and Sharpe above 3 in a README.
- Community strategies with optimized parameters and no out-of-sample test.
- Unmaintained repositories, and "open-looking" ones that are paid.

The report's conclusion: our failure pattern (multiple testing plus cost drag)
is the common one. The next step is a stronger evaluation, not a more complex model.
