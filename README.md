# TradingFloor

A trading assistant for Capital.com CFDs, used from ChatGPT or Claude through
MCP, live at <https://tradingbud.codetrend.com>. It has two modes of use:

- **Manual (V1, in use):** the user decides and the assistant executes.
  TradingFloor provides market data, analysis, alerts, a market watcher and
  weekly summaries. Every trade, close and stop change is approved with the
  user's passkey.
- **Autopilot (V2, LIVE):** three AI teams (Gemini, OpenAI, Anthropic), plus
  ideas ChatGPT submits, compete on the same live snapshots. A rotating
  committee picks one decision: enter now, wait for an entry level, or stay
  out. The pick trades live within a fixed risk policy, and every idea is
  paper-traded so the teams can be compared. Rounds run all through the entry
  window (22:00–11:00 Mexico City, Sunday to Friday) with no daily round cap;
  per-provider AI budgets bound the cost.

## Web

- `/`: landing with a live floor preview and the teams' money.
- `/app/floor`: the floor, a side-scrolling building each round travels
  through (lookout, team tower, judges, committee, decision doors, trading
  room, audit); every agent is a character. Public, no money.
- `/app`: the owner's dashboard (passkey): the Capital.com account live,
  open trades between stop and target, AI spend.
- `/app/leaderboard`: real money (owner) and paper tests, in plain money.

Built from `web/` (React, PixiJS) into the binary; data from `/api/app/*`
and a live event stream.

## Documentation

- [docs/architecture.md](docs/architecture.md): services, code map,
  orchestration (schedules, the autopilot workflow, rounds, candidates,
  position management), the model gateway, the execution path, data and
  events, security, delivery.
- [docs/autopilot.md](docs/autopilot.md): what the autopilot decides and
  why: risk policy, rounds, champion, cost control, evaluation.
- [infra/terraform/README.md](infra/terraform/README.md): infrastructure as
  code, production state, new environments.

> Not financial advice.

## Status (2026-12-22)

| Area | State |
|---|---|
| MCP server: OAuth 2.1 + passkeys, invite-only users, encrypted broker credentials | live |
| Trading tools with passkey approvals, auto take-profit, trailing stops, breakeven | live |
| Updates to ChatGPT (MCP events `trading.update`), market watcher, weekly summary | live |
| Context tools: news and calendar screened by Model Armor, gas storage, weather | live |
| Monitoring: log metrics, uptime check, 7 alert policies, dashboard | live |
| CI/CD: GitHub Actions → Artifact Registry → Cloud Run, smoke test, auto-rollback | live |
| V2 model gateway (Vertex Gemini, Claude via workload identity federation, OpenAI) | live, all three providers checked |
| V2 Risk Engine, Execution Service, season engine, Position Manager, scoreboard | live, **LIVE trading** (switched on by passkey) |
| V2 evaluation: BigQuery export and views, baselines, counterfactuals, unmanaged twins, per-role leaderboards, cross-provider rubric evaluation, Vertex AI managed evaluation of every round winner, Performance Review Agent | live |
| V2 Model Armor on every model call, gateway retries, circuit breakers, fallbacks, daily budgets, Cloud Trace | live |
| V2 candidate pipeline (WAIT, delayed reviews, ChatGPT `propose_trade`), spec §16 tools, regime view, owner `/console` | live |
| V2 infrastructure: Cloud SQL PostgreSQL, separate execution service, outbox + Pub/Sub + dead letters, Cloud Tasks, Workflows | live (production only) |
| Terraform (`infra/terraform`) | manages production (imported, no drift); creates dev/staging when needed |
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
internal/shadow     market snapshot builder; round 17 shadow trader (no longer scheduled)
internal/store      PostgreSQL (Cloud SQL) in production, SQLite in tests and locally (migrations 1–20)
internal/execsvc    the execution service boundary (the only broker writer)
internal/eventbus   outbox publisher and idempotent Pub/Sub consumer
internal/tasks      Cloud Tasks scheduling; internal/analytics BigQuery export; internal/tracing OTLP
internal/site       landing page and /scoreboard
ml/                 Python research: backtests, ML and LLM experiments
deploy/             monitoring setup; .github/workflows CI and deploy
```

## Running

Deploys happen by pushing to `main`. The pipeline runs gofmt, vet,
`go test -race` on SQLite and the suite again on PostgreSQL 16, ruff and
pytest, builds the image, deploys the execution service and then the main
service, smoke-tests and rolls both back if it fails. Docs-only commits
don't deploy.

Locally, with a Capital.com key in `ml/.env` (git-ignored):

```
go test ./...
go build -o tradingbud ./cmd/tradingbud
ENV_FILE=ml/.env ./tradingbud          # http://127.0.0.1:8080/mcp
```

Cloud configuration (also in `infra/terraform`): Cloud Run `tradingbud`
(us-central1, 1 instance, 15-minute request timeout) and the private
`tradingbud-execution`, runtime service account `tradingbud-run`, Cloud SQL
`tradingbud-pg`, Pub/Sub `tradingbud-events`, Cloud Tasks
`tradingbud-reviews`, Workflows `tradingbud-autopilot`.
- **Secrets (Secret Manager):** `tradingbud-master-key`,
  `tradingbud-monitor-token`, `tradingbud-bootstrap-invite`,
  `tradingbud-openai-key`, `tradingbud-db-password`.
- **Claude:** signs in without a key, by workload identity federation
  (`ANTHROPIC_FEDERATION_RULE_ID`, `ANTHROPIC_ORGANIZATION_ID`; not secrets).
- **Cloud Scheduler:** `tradingbud-monitor` and `tradingbud-candidates` every
  minute, `tradingbud-autopilot` (starts the workflow) every 15 minutes,
  `tradingbud-weekly` on Sundays.
- **AI budgets (USD):** monthly Google 70, OpenAI 20, Anthropic 60; daily
  3.50, 1, 3. Changed from ChatGPT (`autopilot_set_budget`).
- **Location policy:** the project allows the organization's US locations
  plus `global` (for Vertex AI's managed evaluation).

## Research

[docs/training-protocol.md](docs/training-protocol.md) records 18
pre-registered rounds: ML, LLM decisions (live shadow and backtest),
technical setups on 11 markets, trend following, intraday, S/R and breaks.
None beat Capital.com's CFD costs reliably. The `docs/research-*.md` files
summarize the literature. The autopilot is run as an experiment with a
bounded risk budget, not because research found an edge.
