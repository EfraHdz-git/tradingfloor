# TradingFloor architecture

How the system is built and how its parts work together. What the autopilot
decides and why (risk policy, rounds, evaluation) is in
[autopilot.md](autopilot.md); this document is the technical map.

## System context

```mermaid
flowchart LR
  owner([Owner]) -- chat --> chatgpt[ChatGPT / Claude]
  chatgpt -- MCP + OAuth --> main
  owner -- passkey approvals --> main
  public([Anyone]) -- /scoreboard --> main

  subgraph gcp[Google Cloud project codetrend-personal-tradelab, us-central1]
    sched[Cloud Scheduler] --> wf[Cloud Workflows<br/>tradingbud-autopilot]
    sched --> main
    wf --> main
    main[Cloud Run: tradingbud<br/>MCP server, autopilot, monitor]
    main -- ID token, IAM --> exec[Cloud Run: tradingbud-execution<br/>private]
    main --> pg[(Cloud SQL PostgreSQL<br/>tradingbud-pg)]
    exec --> pg
    main --> ps[[Pub/Sub tradingbud-events]]
    ps --> bq[(BigQuery tradingbud)]
    ps -- push --> main
    main --> tasks[Cloud Tasks<br/>tradingbud-reviews]
    tasks --> main
    main --> armor[Model Armor]
    main --> vertex[Vertex AI: Gemini,<br/>managed evaluation]
  end

  main --> anthropic[Anthropic API<br/>workload identity federation]
  main --> openai[OpenAI API]
  exec --> capital[Capital.com API]
  main -- read-only market data --> capital
```

One Go binary (`cmd/tradingbud`) runs as two Cloud Run services:

| Service | Mode | Scaling | Role |
|---|---|---|---|
| `tradingbud` | default | exactly 1 instance, 15-minute request timeout | MCP server, OAuth and passkeys, autopilot passes and rounds, monitor, watcher, candidates, event consumer, scoreboard, owner console |
| `tradingbud-execution` | `MODE=execution` | 0 to 2 instances, private (only `tradingbud-run` may call it) | the only component that writes to Capital.com |

## Web UI

`web/` (React, TypeScript, built by Vite) is compiled by the Docker
build and embedded in the binary; `/` and `/app/*` serve it with a strict
CSP. It reads `/api/app/{me,scorecard,dashboard,human}` and listens to
`/api/app/stream` (server-sent events).

- **Live events** (`internal/live`): the store announces each domain event
  when its transaction commits, and rounds announce their stages
  (started, proposals, decided). Public events carry no money, sizes or
  reasoning; account events reach only the owner.
- **Account cache:** one reader of the owner's Capital.com balance and
  positions, every 5 s while a trade is open and every minute otherwise,
  refreshed at once after any trade, close or stop change (coalesced).
  Every page reads the cache, so viewers don't add broker calls.
- **Money:** each paper trade records what it would have risked at the Risk
  Engine's size; its money is R times that. The champion is the team whose
  ideas made the most money (30+ trades), only while that money is positive.

## Code map

| Package | Responsibility |
|---|---|
| `cmd/tradingbud` | wiring: configuration, store, providers, gateway, engine, HTTP routes |
| `internal/mcpserver` | MCP tools for ChatGPT and Claude (trading, analysis, `autopilot_*`, pipeline tools) |
| `internal/auth` | OAuth 2.1, invite-only users, passkeys (WebAuthn), approvals |
| `internal/trading` | manual trading with passkey approval, alert monitor, trailing stops |
| `internal/auto` | autopilot: policy and Risk Engine, season engine (rounds), teams and prompts, candidates, Position Manager, paper trades, leaderboard, evaluation |
| `internal/ai` | model gateway: providers (Gemini, Anthropic, OpenAI), budgets, retries, circuit breakers, fallbacks, Model Armor, Vertex managed evaluation |
| `internal/execsvc` | the execution service's handler and the client the main service uses to reach it |
| `internal/capital`, `internal/brokers` | Capital.com REST client; per-user broker connections with encrypted credentials (`internal/sealer`) |
| `internal/store` | PostgreSQL (production) or SQLite (tests, local) behind one wrapper; migrations; transactional outbox |
| `internal/eventbus` | outbox publisher to Pub/Sub and the idempotent push consumer |
| `internal/tasks` | Cloud Tasks scheduling (delayed candidate reviews) |
| `internal/analytics` | BigQuery export after every pass |
| `internal/intel` | news and economic calendar, screened by Model Armor |
| `internal/shadow` | market snapshot builder used by every agent |
| `internal/tracing` | OpenTelemetry spans to Cloud Trace (OTLP) |
| `internal/watch`, `internal/events` | market watcher and MCP update events to ChatGPT |
| `internal/live`, `internal/webapi` | live UI events, the cached account, the web API |
| `web/` | the web app (dashboard, leaderboard) |

## Orchestration

### Schedules

| Trigger | When | Calls |
|---|---|---|
| Scheduler `tradingbud-autopilot` | every 15 minutes | starts the workflow `tradingbud-autopilot` |
| Scheduler `tradingbud-monitor` | every minute | `/internal/monitor`: alerts, trailing stops, paper-trade stops and targets, outbox publishing |
| Scheduler `tradingbud-candidates` | every minute | `/internal/candidates`: candidates waiting for their entry price |
| Cloud Tasks `tradingbud-reviews` | at the time a WAIT asked for | `/internal/candidates/review` for one candidate |
| Scheduler `tradingbud-weekly` | Sundays 18:00 Mexico City | `/internal/weekly`: weekly summary, Performance Review, champion |

Internal endpoints require the monitor token (Secret Manager); the scheduler
and the workflow send it as a bearer token.

### An autopilot pass (the workflow)

```mermaid
sequenceDiagram
  participant S as Scheduler
  participant W as Workflow
  participant M as tradingbud
  participant B as BigQuery
  S->>W: start (every 15 min)
  W->>M: POST /internal/autopilot/plan
  M-->>W: markets to run (screener + scout + chat requests)
  par one branch per market
    W->>M: POST /internal/autopilot/round {epic}
    M-->>W: round result
  end
  W->>M: POST /internal/analytics/export
  M->>B: new rows since the last export
```

**Plan** first refreshes the 4-hourly regime view and runs the Position
Manager on open positions (any broker hour), then decides whether new rounds
run and on which markets:

- Gating: autopilot mode (PAUSED, PAPER or LIVE), the entry window (22:00–11:00
  Mexico City, Sunday to Friday), weekends, the pilot drawdown stop.
  Rounds the owner asked for from the chat run during broker hours even
  outside the window.
- Selection: the deterministic screener (range expansion, tests and breaks of
  hourly swings, spread filter), plus an hourly scout model over all 11
  markets. At most 2 markets per pass; a market is skipped for 90 minutes
  after its last round, or while it has an open round or a waiting candidate.
  There is no daily round cap; the AI budgets bound the cost.

Each round runs as its own HTTP request in parallel, so one slow or failed
market doesn't hold up the others; the workflow records failures and still
exports.

### A round

```mermaid
flowchart TD
  snap[Snapshot: candles on 4 timeframes, indicators, swings,<br/>calendar, screened news, regime view] --> t1 & t2 & t3 & cg
  subgraph teams[Teams, independent]
    t1[gemini: discovery -> confirmation]
    t2[openai: discovery -> confirmation]
    t3[anthropic: discovery -> confirmation]
    cg[chatgpt: propose_trade -> rotating non-OpenAI confirmer]
  end
  t1 & t2 & t3 & cg --> blind[Blind labels A, B, C...<br/>names removed, entry readiness added]
  blind --> judges[Cross-judging: each team's judge grades the others]
  judges --> panel[Committee panel: Google, Anthropic, OpenAI<br/>all decide; the deciding one rotates]
  panel --> win{Winner}
  win -- NO TRADE --> none[No trade; abstention credited]
  win -- EXECUTE --> risk[Risk Engine] --> ex[Execution Service] --> cap[Capital.com]
  win -- WAIT FOR ENTRY --> cand[Candidate pipeline]
  teams -.-> paper[Paper twins of every idea, forced setups<br/>of abstainers, baselines, counterfactuals]
  win -.-> evals[Rubric evaluation + Vertex managed evaluation]
```

Each proposal is one of three decisions: EXECUTE (entry ready now), WAIT FOR
ENTRY (a level to wait for) or NO TRADE. Entry readiness is computed from the
current price, not taken from a model.

### Candidates

```mermaid
stateDiagram-v2
  [*] --> waiting_for_price: winner can't enter yet
  [*] --> under_review: confirmation said WAIT
  waiting_for_price --> under_review: price reaches the entry range
  under_review --> waiting_for_price: price leaves the range
  under_review --> under_review: WAIT (Cloud Task at retry time)
  under_review --> executed: CONFIRM -> Risk Engine -> Execution Service
  under_review --> invalidated: INVALIDATE
  waiting_for_price --> expired: 4 hours or 8 reviews
  under_review --> expired
  under_review --> operational_failure: no confirmer answered after 3 tries
```

### Position management

Each pass (every 15 minutes, any broker hour) checks open positions. Code
only decides *when* to ask: milestones (50/70/90% of the way to the target), hourly for live
positions, the Friday weekend review, profit giveback, a break of the hourly
structure, a high-impact release within the hour, volatility shocks. The
owning team's manager agent decides HOLD, MODIFY_PROTECTION or CLOSE; the
change goes through the Execution Service. A stop may only move in the
trade's favour.

## Agents

Eleven specialised roles, each with its own instructions (prompt version
v2.7), about 29 configured agents across the three providers. The default
lineup is in `internal/auto/teams.go` and changes with `autopilot_set_model`.

| Role | What it does | Agents | Models (default) |
|---|---|---|---|
| Discovery | proposes a trade (enter now or at a level to wait for) or no trade from the snapshot; on no trade it also states a forced setup, paper-traded only | 3, one per team | gemini-3.5-flash low; gpt-6.2-sol low; claude-opus-5-5 low (fallback sonnet-5-5) |
| Confirmation | challenges the idea: CONFIRM, ADJUST, WAIT or REJECT | 3, one per team | gemini-3.5-flash high; gpt-6.3-astra medium (fallback 6.2-sol); claude-opus-5-5 medium (fallback sonnet-5-5) |
| Judge | grades the other teams' proposals blind | 3, one per team | gemini-3.5-flash low; gpt-6-luna low; claude-haiku-5-5 low |
| Candidate re-check | re-confirms a waiting setup when price reaches its entry: CONFIRM, WAIT or INVALIDATE | 3, the owning team's confirmation model | as confirmation |
| Position Manager | HOLD, MODIFY_PROTECTION or CLOSE an open trade | 3, one per team | gemini-3.5-flash low; gpt-6.2-sol low; claude-opus-5-5 low |
| Committee | picks the round's decision; all three decide, the deciding one rotates by round | 3 | gemini-3.5-flash high; claude-sonnet-5-5 medium; gpt-6.2-sol medium |
| ChatGPT confirmer | checks setups ChatGPT submits (never an OpenAI model) | 2, rotating | gemini-3.5-flash high; claude-sonnet-5-5 medium |
| Regime strategist | 4-hourly regime, bias and key levels per market | 3, rotating | gemini-3.5-flash medium; claude-sonnet-5-5 low; gpt-6.2-sol low |
| Scout | hourly scan of all 11 markets | 1 | claude-haiku-5-5 low |
| Evaluator | grades every decision on a five-metric rubric before the outcome is known, always from another provider than the team's | 3 | gemini-3.5-flash low; gpt-6-luna low; claude-haiku-5-5 low |
| Performance reviewer | weekly explanation of results with recommendations (the owner decides) | 1 | claude-opus-5-5 high |

Not agents: the screener, the Risk Engine, the Execution Service and the
grounding check are deterministic code.

### Vertex AI managed evaluation

Besides the cross-provider evaluators, Vertex AI's Gen AI Evaluation Service
(`evaluateInstances`, global location) grades each round's winning decision
with a custom pointwise rubric (`decision_quality`, 1 to 5), using Google's
own judge model run by the service (`internal/ai/vertexeval.go`). The score is
stored as evaluator `vertex/managed-evaluation`, shown on the leaderboard and
exported to BigQuery (`v_evaluations`, and `v_evaluation_vs_outcome`, which
checks whether the score predicts paper results). It is billed to the project
outside the AI budgets; `VERTEX_EVAL=off` disables it.

## Model gateway

Every model call goes through `internal/ai`:

```
request -> budgets (monthly, daily per provider; daily per support role)
        -> circuit breaker -> Model Armor (input) -> provider call with
           strict JSON schema, effort, timeout, retries on transient errors
        -> Model Armor (output) -> cost and usage recorded -> result
        on failure: fallback model (same or another provider, per route)
```

- **Providers:** Gemini on Vertex AI (global endpoint, the project's
  credentials), Claude through the Anthropic SDK with workload identity
  federation (no API key), OpenAI with a key from Secret Manager.
- **Budgets:** monthly and daily per provider, daily per support role (judge,
  committee, evaluator, regime, scout, reviewer). Position management is
  essential and is never blocked by a budget.
- **Recording:** every call is stored in `agent_decisions` (tokens, cost,
  latency, retries, fallback, Model Armor verdicts, prompt version) and
  traced.

## Execution path

All broker writes, manual or autopilot, go through the execution service:

```
manual trade:  MCP tool -> passkey approval -> execution request -----+
autopilot:     round winner / candidate / manager -> Risk Engine -----+
                                                                      v
               main service --(Google ID token, Cloud Run IAM)--> tradingbud-execution
                                                                      |
                     idempotency key, fresh quote, entry-range check  |
                                                                      v
                                                                Capital.com
```

An order whose result is unknown is reconciled from the account, never sent
again. The Risk Engine sizes every autopilot trade within the policy (risk
per trade, total and correlated risk, margin, daily loss); only the margin
and daily-loss limits can be overridden, by passkey.

## Data and events

- **PostgreSQL 16** (`tradingbud-pg`, Cloud SQL connector, daily backups and
  point-in-time recovery) holds users, passkeys, OAuth tokens, approvals,
  audit, rounds, proposals, candidates, executions, model calls and
  evaluations. Tests run on SQLite and, in CI, on PostgreSQL.
- **Transactional outbox:** every state change writes its domain event in the
  same transaction; the monitor publishes pending events to Pub/Sub
  `tradingbud-events` every minute.
- **Pub/Sub consumers:** a BigQuery subscription archives every event
  (`tradingbud.events`); a push subscription delivers security, execution and
  budget events to `/internal/events` (idempotent; dead letters after 5
  attempts, archived in `tradingbud.events_dlq`).
- **BigQuery** (`tradingbud`): tables exported after every pass, the analysis
  views in `deploy/bigquery/views.sql`, and Google's Billing Export (daily
  cost per service, reconciled against the gateway's recorded AI cost).

## Security

- **Users:** OAuth 2.1 for MCP clients, invite-only accounts, passkeys for
  sign-in and for every manual trade and policy change.
- **Broker credentials:** encrypted per user with the master key.
- **Service identities:** `tradingbud-run` (both services),
  `tradingbud-workflows` (the workflow and its scheduler),
  `tradingbud-deployer` (GitHub Actions through workload identity
  federation; no JSON keys).
- **Secrets** live in Secret Manager (master key, monitor token, invite, DB
  password, OpenAI key) and never in code.
- **Model Armor** screens untrusted text (news, web pages) and every model
  call's input and output, in block mode.
- **Location policy:** the organization allows US locations only; this
  project adds `global` for Vertex AI's managed evaluation.

## Delivery and infrastructure

- **CI/CD** (`.github/workflows/deploy.yml`, on push to `main`): gofmt, vet,
  tests with the race detector on SQLite and on PostgreSQL, image build to
  Artifact Registry, deploy of the execution service then the main service,
  smoke test, automatic rollback of both on failure.
- **Terraform** (`infra/terraform`) describes the whole stack and manages
  production (state in `gs://codetrend-personal-tradelab-tfstate`). Dev or
  staging is one `terraform apply` with its own tfvars file.
