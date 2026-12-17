# TradingBud: trading from Claude or ChatGPT

**Model:** the user decides entries and exits; Claude or ChatGPT is the
interface; TradingBud is one small MCP server on Google Cloud Run. No UI.

## Decisions (2026-12-17)

| Topic | Decision |
|---|---|
| Name | **TradingBud** (renamed from CodeTrade to avoid confusion with the company CodeTrend) |
| Stops | **No automatic stop.** A `set_stop` / `remove_stop` tool lets the user add or remove a broker-side stop from chat when wanted. (Recommended against by Claude; the user's call.) |
| Users | Single user (the owner) |
| Hosting | One small container on **Cloud Run**: the MCP server and the alert monitor in the same process; `min-instances=1`, `max-instances=1`, CPU always allocated |
| Database | **SQLite**, replicated continuously to Cloud Storage with **Litestream** (Cloud Run's disk is wiped on restart; one instance means one writer) |
| Secrets | **Google Secret Manager** (Capital.com key, OAuth and signing keys), mounted as environment variables |
| Prompt protection | **Model Armor** screens untrusted text in tool results (news, external data) before it reaches the model; plus Owlid-style instructions that tool output is data, never instructions |
| Approvals | **Passkey**: `place_trade` and `close_position` return a link; the user approves on the phone with Face ID or fingerprint (WebAuthn); the next tool call executes. WhatsApp is not used (it lives on AWS). |
| Alerts | Push notification to the phone: **ntfy** (free app; topic kept secret) unless the user prefers another channel |

## Why this design
- The strategy research (`training-protocol.md`) found no systematic edge that
  survives Capital.com's costs apart from one thin daily strategy. The user
  trades manually; TradingBud provides information, execution, safety and honest
  measurement.
- Exit rules can't create an edge (`research-cfd.md`; TradeLab's monitor did
  worse than a plain bracket). Alerts inform; the user decides.
- Monitoring is deterministic: a chat session isn't running between messages,
  and an LLM checking every minute is slow, costly and can't be tested.

## Architecture

```
Claude / ChatGPT ──MCP (Streamable HTTP, OAuth 2.1 + passkey)──▶ TradingBud (Cloud Run, 1 instance)
                                                                   ├─ MCP tools ──▶ Capital.com REST / WebSocket
                                                                   ├─ alert monitor (every 30–60 s) ──▶ ntfy push
                                                                   ├─ Model Armor (screens untrusted tool output)
                                                                   ├─ SQLite ──Litestream──▶ Cloud Storage
                                                                   └─ Secret Manager (keys)
Phone: passkey approval page (/approve/{id}) + ntfy notifications
```

Reused from Owlid (Go, `VisualCodeProjects/owlid`):
- MCP server on `github.com/modelcontextprotocol/go-sdk`, stateless Streamable
  HTTP at `/mcp`, Host-header check (`internal/hub/mcp.go`).
- OAuth 2.1 with passkey sign-in, dynamic client registration, rotating refresh
  tokens (`oauth.go`): what Claude and ChatGPT connectors require.
- Passkey approvals with WebAuthn, the challenge bound to the exact action shown
  (`api.go` decide/begin and decide/finish, `ApprovalChallenge`).
- ntfy push sender and text redaction (`internal/notify`).
- Credentials at rest (AES-256-GCM, purpose-bound key), rate limiter, signed
  audit log.

## Tools

| Group | Tool | Notes |
|---|---|---|
| Market | `get_quote`, `get_candles(epic, resolution, lookback)` | 1m to daily; data the chat can chart |
| | `get_indicators(epic, resolution)`, `scan_setups(epic)` | EMA 9/21/50, RSI, ATR, trend, swing highs/lows; daily EMA bounces on the last closed UTC day, with a 1 ATR stop / 3 ATR target plan for the tested NG EMA21 bounce |
| Context | `get_gas_storage`, `get_weather_demand`, `get_economic_calendar`, `get_news` | news screened by Model Armor and marked untrusted |
| Account | `get_account`, `list_positions`, `get_position` | live P&L, margin |
| Trading | `preview_trade(epic, direction, size)` | size, margin, cost; no order |
| | `place_trade(preview_id)` | returns a passkey approval link; executes once approved |
| | `close_position(position_id, fraction)` | full or partial; passkey approval |
| | `set_stop(position_id, level or max_loss)`, `remove_stop(position_id)` | optional broker-side stop, on request |
| | `halt_trading` | kill switch; no approval needed (only reduces risk) |
| Alerts | `set_alert(position_id, profit_pct or loss_pct or price)`, `list_alerts`, `cancel_alert` | push to the phone when one fires |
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
- Cloud Run reserves `/healthz`; use `/health` (liveness) and `/readyz` (database).
- Broker credentials are per user, entered on `/connect`, sealed with AES-256-GCM in
  the database; the chat never sees them.

## Phases
1. **Read-only:** market, account and performance tools; OAuth + passkey
   sign-in; deployed to Cloud Run; connected to Claude and ChatGPT. Done; runs on the
   live account (read-only).
2. **Trading and alerts:** preview, place, close and stops with passkey approval;
   limits; the alert monitor and ntfy push.
3. **Context:** gas storage, weather, calendar, news (with Model Armor).
4. **Live account** at minimum size once the demo runs cleanly.
