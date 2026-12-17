# TradingBud architecture

TradingBud is a simpler successor to TradeLab. It trades one instrument (see
[model-selection.md](model-selection.md)) on Capital.com with two models:

- **ML champion:** an XGBoost classifier plus deterministic rules. It decides entries.
- **LLM challenger (Gemini on Vertex AI):** sees the same signals and tools and
  records its own verdict. It competes with the ML and can propose changes to it,
  but gains authority only by beating it on unseen data.

## Components (all on Google Cloud)

| Component | Runs on | Purpose |
|---|---|---|
| `cmd/api` (Go) | Cloud Run, autoscaled | REST and SSE for the UI, auth, multi-user |
| `cmd/worker` (Go) | Cloud Run, exactly 1 instance, always on | Decision cycle on candle close, 1-minute position monitor |
| `ml/` (Python) | Cloud Run (inference), Vertex AI custom jobs (training) | Features, training, evaluation, model registry |
| LLM agent | Gemini on Vertex AI, called from Go with function calling | Challenger verdicts, exit opinions, tuning proposals |
| Web UI | Cloud Run (static) | Clean real-time dashboard (SSE) |
| Postgres | Cloud SQL | Users, candles, signals, decisions, trades, audit log |
| Redis | Memorystore | Cache of latest candles and positions, distributed locks |
| Secret Manager | | System secrets and each user's Capital.com keys |
| BigQuery and GCS | | Training data and model artifacts |
| Cloud Logging and Monitoring | | Structured logs, alerts, uptime checks |
| Gmail API | | Weekly summary emails |

## Decision flow

```
candle close -> features -> rules find setups -> signal
   -> ML scores it  (acting)      -> guardrails -> order with broker-side stop
   -> LLM judges it (shadow)      -> logged in decisions, scored later
```

Both verdicts land in `decisions` against the same `signal_id`, so the two are
always compared on identical inputs.

## Guardrails (deterministic code, never the LLM)

- Order placement is off unless `TRADING_ENABLED=true` and the account's
  `trading_enabled` flag is set.
- Every order carries a stop at the broker. Limits apply per trade, per day and per
  account. Orders carry an idempotency key, so retries can't duplicate them.
- The LLM has read-only tools. Its outputs are validated against a JSON schema;
  anything invalid counts as "no opinion" and never as an action.
- Kill switch: a single flag stops new entries for one user or for everyone.

## Learning loop

1. Every decision is scored by its outcome in R (`decisions.outcome_r`), including
   the trades the LLM would have taken.
2. Supervised tuning of Gemini on its own decisions, labelled by outcome. This is
   the practical form of reinforcement learning here: no online learning on live
   money.
3. The LLM can **propose** ML changes (threshold, retrain window, features). Each
   proposal runs a walk-forward backtest on held-out data, must pass the
   `PromotionGate`, is stored as a new model version, and needs human approval.

## Exits (open question)

Start: the 1-minute monitor handles exits with fixed rules (stop, target, trailing).
The LLM runs as an exit opinion in shadow mode ("I would close now"). After enough
trades, compare its exits with the real ones in R. Only then consider giving it
authority, bounded by the same broker-side stop.

## Phases

0. Repo, CI/CD, Terraform foundation  <- current
1. Export TradeLab data, 2026 out-of-sample test, pick champion
2. Retrain and validate on Vertex AI
3. Go core: market data, signals, execution, monitor (paper trading)
4. Gemini challenger in shadow
5. UI, multi-user, weekly emails
6. Live with small size; LLM exit shadow; tuning loop
