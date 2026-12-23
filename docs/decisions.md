# Decision log

| Date | Decision | Why |
|---|---|---|
| 2026-12-15 | Go for services, Python only for ML | Hourly decisions don't need Rust's speed; Go is simpler and has first-class GCP SDKs. XGBoost and Vertex AI training live in Python. |
| 2026-12-15 | Gemini on Vertex AI as the LLM | The whole stack is on Google Cloud; Gemini supports supervised tuning on Vertex AI. |
| 2026-12-15 | Postgres (Cloud SQL), not SQLite | Multiple users and multiple Cloud Run instances need a shared database. |
| 2026-12-15 | LLM starts in shadow mode | It must beat the ML on unseen data before it can act. |
| 2026-12-15 | LLM proposes ML changes; a validation gate and a human approve them | Keeps the live model's behaviour auditable. |
| 2026-12-15 | Keyless CI (Workload Identity Federation) | No long-lived GCP keys in GitHub. |
| 2026-12-15 | Start with US100 and US500; gold out; natural gas MFE only if it passes the 2026 replay | See model-selection.md. |
| 2026-12-15 | LLM year-one targets | See llm-charter.md. |
| 2026-12-15 | Choose the champion on the 2026 replay, verified against live trades | Live trades alone are too few; stored backtests overlap training data. |
| 2026-12-15 | Don't adopt USOII or QUINI as-is; retrain US100 with a profit-based label on closed candles | 2026 replay: US500 negative everywhere, US100 marginal and unstable across thresholds. See model-selection.md. |
| 2026-12-15 | TradingFloor decides only on closed candles | TradeLab scored a ~2-minute-old forming candle at hh:02. |
| 2026-12-15 | No champion yet: round 1 (H1) and round 2 (H4/D) produced no model that survives the protocol and the 2026 holdout | See training-protocol.md. Stop searching the same features. |
| 2026-12-15 | Round 3 (natural gas fundamentals) produced no pass | See training-protocol.md. Stop running new ML rounds on these features. |
| 2026-12-17 | Stop tuning: spend reached MX$3,150 against a MX$2,000 budget | Cost estimates were 3–4× too low. Any further paid run needs a confirmed price and the user's approval. |
| 2026-12-17 | Gemini trader experiment failed its 2026 test | Base, RL-tuned and long-only Gemini were all no better than taking every setup. See llm-trader-experiment.md. |
| 2026-12-17 | Candidate strategy: NATURALGAS daily EMA21 bounce, stop 1 ATR, target 3 ATR, fixed exit | Only setup with an edge in 2018–25 (+0.17R, 7/8 years) that held on 2026 (+0.20R). Wider stops and managed exits did not improve it. |
| 2026-12-17 | Forecast for the candidate (one position at a time, Capital.com costs): about 11 trades and a median of +3.4R a year; 28% chance of a losing year; typical worst drawdown 4R | `ml/scripts/forecast.py`. Backtest still to be checked for Capital.com's daily futures-roll price adjustment. |
| 2026-12-17 | Round 6: no technical setup passes on any of 11 instruments (803 configurations) | Results match a no-edge distribution. See training-protocol.md and research-papers.md. |
| 2026-12-17 | Trend following: real edge on price (12-month signal, Sharpe 0.78 before costs) but CFD overnight funding eats it | Needs Capital.com's real funding per instrument, or a futures broker. See training-protocol.md round 7. |
| 2026-12-17 | MFE regression fails; no further model experiments | Predicted vs actual MFE uncorrelated. Final roster decision rests on the EMA21 candidate and trend following. |
| 2026-12-17 | Trend following on Capital.com CFDs rejected with real funding (best: +3%/yr, Sharpe 0.27, drawdown -31%) | Viable only with futures (another broker). Final roster: NATURALGAS daily EMA21 bounce in paper trading. |
| 2026-12-17 | Cost-aware trend on CFDs fails (best Sharpe 0.19); Gemini removed from trading decisions | Trend profits come from long index/gold positions, the ones funding taxes most. User: fundamentals don't matter for trend following. |
| 2026-12-17 | Intraday momentum on US indices rejected: reversed in 2024–26 on 15-minute data | Round 12. Remaining candidate: NATURALGAS daily EMA21 bounce. |
| 2026-12-17 | 5-minute opening-range breakout rejected (US100 +0.03R, t 0.24; US500 -0.21R) | Round 14. Search concluded; see the summary in training-protocol.md. |
| 2026-12-17 | Rename to TradingFloor; pivot to a manual-trading assistant over MCP (Claude/ChatGPT), no UI | Avoid confusion with CodeTrend; the user decides entries and exits. See mcp-plan.md. |
| 2026-12-17 | No automatic stop (stop tools on request); single user; Cloud Run + SQLite/Litestream; Secret Manager; Model Armor; passkey approvals; ntfy alerts | User's decisions. Claude recommended an automatic emergency stop; recorded as declined. |
