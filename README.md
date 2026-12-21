# TradingBud

A trading assistant for Capital.com CFDs, used from ChatGPT or Claude through
MCP, live at <https://tradingbud.codetrend.com>. It has two modes of use:

- **Manual (V1, in use):** the user decides and the assistant executes.
  TradingBud provides market data, analysis, alerts, a market watcher and
  weekly summaries. Every trade, close and stop change is approved with the
  user's passkey.
- **Autopilot (V2, built, starts PAUSED):** three AI teams (Gemini, OpenAI,
  Anthropic) compete on the same live snapshots. A committee's pick trades
  live within a fixed risk policy, and every idea is paper-traded so the teams
  can be compared. The design is in [docs/autopilot.md](docs/autopilot.md).

> Not financial advice.

## Status (2026-12-21)

| Area | State |
|---|---|
| MCP server: OAuth 2.1 + passkeys, invite-only users, encrypted broker credentials | live |
| Trading tools with passkey approvals, auto take-profit, trailing stops, breakeven | live |
| Updates to ChatGPT (MCP events `trading.update`), market watcher, weekly summary | live |
| Context tools: news and calendar screened by Model Armor, gas storage, weather | live |
| Monitoring: log metrics, uptime check, 7 alert policies, dashboard | live |
| CI/CD: GitHub Actions → Artifact Registry → Cloud Run, smoke test, auto-rollback | live |
| V2 model gateway (Vertex Gemini, Claude via workload identity federation, OpenAI) | live, all three providers checked |
| V2 Risk Engine, Execution Service, season engine, Position Manager, scoreboard | live, **PAUSED** until switched on by passkey |
| V2 evaluation: BigQuery export and views, baselines, counterfactuals, unmanaged twins, per-role leaderboards, rubric evaluation, Performance Review Agent | live |
| V2 Model Armor on every model call, gateway retries, circuit breakers, fallbacks, daily budgets, Cloud Trace | live |
| V2 candidate pipeline (WAIT, delayed reviews, ChatGPT `propose_trade`), spec §16 tools, regime view, owner `/console` | live |
| V2 infrastructure: Cloud SQL, Pub/Sub, Cloud Tasks, Workflows, separate execution service, Terraform, staging | pending (Phase F) |
| Strategy research rounds 1–18 | closed: no systematic edge after CFD costs ([docs/training-protocol.md](docs/training-protocol.md)) |

## Layout

```
cmd/tradingbud      the single binary: MCP server, monitor, autopilot, landing page
internal/auth       OAuth 2.1 (DCR/PKCE), passkeys, approvals, devices, access requests
internal/trading    manual trading service, risk checks, approvals, every-minute monitor
internal/ai         model gateway: providers, structured output, effort, prices, budgets
internal/auto       autopilot: policy, Risk Engine, Execution Service, screener, seasons,
                    Position Manager, leaderboard, public scoreboard
internal/mcpserver  MCP tools (manual and autopilot_*)
internal/capital    Capital.com REST client; internal/brokers per-user connections
internal/events     MCP events hub (updates to ChatGPT/Claude)
internal/intel      news, calendar, EIA storage, weather, Model Armor
internal/watch      market watcher and weekly summary
internal/shadow     round 17 shadow trader (paused); market snapshot builder
internal/store      SQLite (migrations 1–11), replicated by Litestream to GCS
internal/site       landing page and /scoreboard
ml/                 Python research: backtests, ML and LLM experiments
deploy/             monitoring setup; .github/workflows CI and deploy
```

## Running

Deploys happen by pushing to `main`. The pipeline runs gofmt, vet,
`go test -race`, ruff and pytest, builds the image, deploys to Cloud Run,
smoke-tests the new revision and rolls back if it fails. Docs-only commits
don't deploy.

Locally, with a Capital.com key in `ml/.env` (git-ignored):

```
go test ./...
go build -o tradingbud ./cmd/tradingbud
ENV_FILE=ml/.env ./tradingbud          # http://127.0.0.1:8080/mcp
```

Cloud configuration: Cloud Run `tradingbud` (us-central1, 1 instance,
15-minute request timeout), runtime service account `tradingbud-run`.
- **Secrets (Secret Manager):** `tradingbud-master-key`,
  `tradingbud-monitor-token`, `tradingbud-bootstrap-invite`,
  `tradingbud-openai-key`.
- **Claude:** signs in without a key, by workload identity federation
  (`ANTHROPIC_FEDERATION_RULE_ID`, `ANTHROPIC_ORGANIZATION_ID`; not secrets).
- **Cloud Scheduler:** `tradingbud-monitor` every minute, `tradingbud-autopilot`
  every 15 minutes, `tradingbud-weekly` on Sundays.

## Research

[docs/training-protocol.md](docs/training-protocol.md) records 18
pre-registered rounds: ML, LLM decisions (live shadow and backtest),
technical setups on 11 markets, trend following, intraday, S/R and breaks.
None beat Capital.com's CFD costs reliably. The `docs/research-*.md` files
summarize the literature. The autopilot is run as an experiment with a
bounded risk budget, not because research found an edge.
