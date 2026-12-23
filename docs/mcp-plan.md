# TradingFloor: trading from Claude or ChatGPT

**Model:** the user decides entries and exits; Claude or ChatGPT is the
interface; TradingFloor is one small MCP server on Google Cloud Run. No UI.

## Decisions (2026-12-17)

| Topic | Decision |
|---|---|
| Name | **TradingFloor** (renamed from CodeTrade to avoid confusion with the company CodeTrend) |
| Stops | **No automatic stop.** A `set_stop` / `remove_stop` tool lets the user add or remove a broker-side stop from chat when wanted. (Recommended against by Claude; the user's call.) |
| Users | Single user (the owner) |
| Hosting | One small container on **Cloud Run**: the MCP server and the alert monitor in the same process; `min-instances=1`, `max-instances=1`, CPU always allocated |
| Database | **SQLite**, replicated continuously to Cloud Storage with **Litestream** (Cloud Run's disk is wiped on restart; one instance means one writer) |
| Secrets | **Google Secret Manager** (Capital.com key, OAuth and signing keys), mounted as environment variables |
| Prompt protection | **Model Armor** screens untrusted text in tool results (news, external data) before it reaches the model; plus Owlid-style instructions that tool output is data, never instructions |
| Approvals | **Passkey**: `place_trade` and `close_position` return a link; the user approves on the phone with Face ID or fingerprint (WebAuthn); the next tool call executes. WhatsApp is not used (it lives on AWS). |
| Updates | To the assistant, as in Owlid: **MCP Events** (`trading.update`, signed webhooks; ChatGPT subscribes) and **Claude routines** (API trigger, set on `/claude`). ntfy dropped (2026-12-17) |
| Profit taking | **Automatic** (2026-12-17): a standing rule `set_auto_take_profit(pct)`, approved once with the passkey, places a take-profit at Capital.com on every open position at x% price move from entry; positions already past it are closed at market; every action and every closed position is reported as an update. The server acts, not the chat model: a model only runs when an event reaches it and could not close without a passkey |

## Why this design
- The strategy research (`training-protocol.md`) found no systematic edge that
  survives Capital.com's costs apart from one thin daily strategy. The user
  trades manually; TradingFloor provides information, execution, safety and honest
  measurement.
- Exit rules can't create an edge (`research-cfd.md`; TradeLab's monitor did
  worse than a plain bracket). Alerts inform; the user decides.
- Monitoring is deterministic: a chat session isn't running between messages,
  and an LLM checking every minute is slow, costly and can't be tested.

## Architecture

```
Claude / ChatGPT ──MCP (Streamable HTTP, OAuth 2.1 + passkey)──▶ TradingFloor (Cloud Run, 1 instance)
                                                                   ├─ MCP tools ──▶ Capital.com REST / WebSocket
                                                                   ├─ monitor (every 60 s) ──▶ MCP Events / Claude routine
                                                                   ├─ Model Armor (screens untrusted tool output)
                                                                   ├─ SQLite ──Litestream──▶ Cloud Storage
                                                                   └─ Secret Manager (keys)
Phone: passkey approval page (/approve/{id})
```

Reused from Owlid (Go, `VisualCodeProjects/owlid`):
- MCP server on `github.com/modelcontextprotocol/go-sdk`, stateless Streamable
  HTTP at `/mcp`, Host-header check (`internal/hub/mcp.go`).
- OAuth 2.1 with passkey sign-in, dynamic client registration, rotating refresh
  tokens (`oauth.go`): what Claude and ChatGPT connectors require.
- Passkey approvals with WebAuthn, the challenge bound to the exact action shown
  (`api.go` decide/begin and decide/finish, `ApprovalChallenge`).
- MCP Events and Claude routine delivery (`internal/events`, adapted from Owlid).
- Credentials at rest (AES-256-GCM, purpose-bound key), rate limiter, signed
  audit log.

## Tools

| Group | Tool | Notes |
|---|---|---|
| Market | `get_quote`, `get_candles(epic, resolution, lookback)` | 1m to daily; data the chat can chart |
| | `get_indicators(epic, resolution)`, `scan_setups(epic)` | EMA 9/21/50, RSI, ATR, trend, swing highs/lows; daily EMA bounces on the last closed UTC day, with a 1 ATR stop / 3 ATR target plan for the tested NG EMA21 bounce |
| Context | `get_gas_storage`, `get_weather_demand`, `get_economic_calendar`, `get_news` | no API keys: EIA weekly storage JSON, Open-Meteo (8 cities, degree days vs 10-year normal and last year), Forex Factory weekly feed, Google News RSS (personal use). Calendar titles and headlines are screened by Model Armor (template `tradingbud-untrusted`: prompt injection/jailbreak low-and-above, malicious URLs) and marked untrusted; fail closed (withheld) when screening fails or isn't configured |
| Account | `get_account`, `list_positions`, `get_position` | live P&L, margin |
| Trading | `place_trade(epic, direction, size, stop_level?, profit_level?)` | checks size, side, limits; shows margin and risk; returns a passkey approval link; executes once approved |
| | `close_position(deal_id)` | whole position; passkey approval |
| | `set_stop(deal_id, stop_level)`, `remove_stop(deal_id)` | optional broker-side stop, on request; take-profit kept; result read back |
| | `get_approval(approval_id)` | pending, executed (fill), failed (reason), denied, expired |
| | `halt_trading`, `resume_trading`, `get_limits`, `set_limits` | kill switch without approval (closing and adding stops still work); resume and limit changes need the passkey |
| Alerts | `set_alert(deal_id or epic, kind, threshold)`, `list_alerts`, `cancel_alert` | one-shot; profit_pct/loss_pct (price move vs entry), pnl_above/below, price_above/below; delivered as updates |
| Take-profit | `set_auto_take_profit(pct)`, `set_take_profit(deal_id, level or pct)`, `remove_take_profit(deal_id)` | passkey approval; positions the user decided are left alone by the rule |
| Performance | `get_performance(days)`, `get_trade_history(days, type)` | wins, losses, win rate, P&L, funding, by instrument; raw rows for charts |

Annotations: `readOnlyHint` on read tools; `destructiveHint` on `place_trade`,
`close_position`, `set_stop`, `remove_stop`.

## Guardrails (in code)
- Maximum size per trade, maximum open positions, maximum trades per day, daily
  loss limit (blocks new trades), kill switch.
- Every order needs a fresh preview and a passkey approval bound to that exact
  order; idempotency keys; every action in the signed audit log.
- Untrusted text never reaches the model unscreened.
- Demo account first.

## Cost estimate (to confirm in the console)
Cloud Run, 1 small always-on instance (about 0.25–0.5 vCPU, 256–512 MB), plus a
small Cloud Storage bucket, Secret Manager and Model Armor calls: on the order of
US$10–25 a month.

## Deployment notes (live since 2026-12-17)
- Cloud Run service `tradingbud`, us-central1, project `codetrend-personal-tradelab`,
  min = max = 1 instance, request-based billing; SQLite replicated to GCS by Litestream.
- The organization blocks `allUsers`, so public access uses
  `gcloud run services update tradingbud --no-invoker-iam-check`; OAuth protects `/mcp`.
- The location policy allows US regions only: secrets use user-managed replication in
  us-central1 (`tradingbud-master-key`, `tradingbud-bootstrap-invite`).
- Domain mapping `tradingbud.codetrend.com` (CNAME to ghs.googlehosted.com in Route 53)
  must be created by a verified domain owner (admin), not the service account.
- Alerts: Cloud Scheduler job `tradingbud-monitor` (every minute, UTC) POSTs
  `/internal/monitor` with a bearer token (secret `tradingbud-monitor-token`, env `MONITOR_TOKEN`).
- Updates: MCP Events on `/mcp` (`events/list|subscribe|unsubscribe`, callback verification, Standard Webhooks
  signatures, public https callbacks only) and Claude routines (token sealed in the database).
- The monitor also detects positions that closed (take-profit, stop, manual) and reports the realized P&L.
- Approvals: `/approve/{id}`; the passkey challenge is 16 random bytes + SHA-256(approval id, payload
  digest), the approval is claimed once, then executed; limits and the kill switch are checked again then.
- **CI/CD (2026-12-19):** GitHub Actions. Pull requests and other branches: `ci.yml` (gofmt, vet,
  `go test -race`, image build, ruff, pytest). Push to `main` (except docs-only changes) or a manual
  run: `deploy.yml` runs the same tests, release-please versioning, builds the image into Artifact
  Registry `us-central1-docker.pkg.dev/codetrend-personal-tradelab/tradingbud`, deploys it to Cloud
  Run (image only; env vars, secrets and scaling are kept), smoke-tests `/health` (the new version),
  `/readyz` and `/mcp` (401), and moves traffic back to the previous revision if the smoke test
  fails. Google access through Workload Identity Federation (pool `github`, provider `tradingbud`,
  restricted to `EfraHdz-git/tradingbud` on `refs/heads/main`) as `tradingbud-deployer` (Cloud Run
  developer, act-as `tradingbud-run`, Artifact Registry writer on the repo): no keys in GitHub.
- **Monitoring (2026-12-18):** structured logs from the app (`monitor pass` with `duration_ms` and
  `errors` every minute; `capital call` for failed or slow (>2 s) Capital.com calls; `event refused` /
  `event delivery gave up`; `approval failed`). Log-based metrics `tb_monitor_passes`, `tb_monitor_errors`,
  `tb_monitor_duration`, `tb_capital_failures`, `tb_event_failures`, `tb_approval_failures`. Uptime
  check on `/readyz` every 5 min from Oregon, Virginia and Iowa. Seven alert policies (down, monitor
  stopped, monitor errors, Capital.com errors, updates not delivered, approved action failed, 5xx) email
  efraim.hernandez@codetrend.com; about US$0.70/month at $0.10 per condition. Dashboard "TradingFloor".
  The owner's `system_status` tool reports the same counters since the last restart.
- Cloud Run reserves `/healthz`; use `/health` (liveness) and `/readyz` (database).
- Broker credentials are per user, entered on `/connect`, sealed with AES-256-GCM in
  the database; the chat never sees them.

## Phases
1. **Read-only:** market, account and performance tools; OAuth + passkey
   sign-in; deployed to Cloud Run; connected to Claude and ChatGPT. Done; runs on the
   live account (read-only).
2. **Trading and alerts:** place, close and stops with passkey approval; limits and
   kill switch; the monitor, automatic take-profit and updates to ChatGPT/Claude. Done 2026-12-17; first live test on
   the open NATURALGAS short.
3. **Context:** gas storage, weather, calendar, news (with Model Armor). Done 2026-12-17.
4. **Live account** at minimum size once the demo runs cleanly.
