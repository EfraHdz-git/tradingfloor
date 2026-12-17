# CodeTrade MCP: trading from Claude or ChatGPT

**Model:** the user decides entries and exits; Claude or ChatGPT is the
interface; CodeTrade is an MCP server plus a small always-on worker. No UI.

## Why this design
- The strategy research (`training-protocol.md`) found no systematic edge that
  survives Capital.com's costs, apart from one thin daily strategy. The user will
  trade manually; the system's job is information, execution, safety and honest
  measurement.
- Exit management cannot create an edge (`research-cfd.md`, and TradeLab's monitor
  did worse than a plain bracket). Alerts inform; the user decides.
- Monitoring is deterministic: a chat session isn't running between messages, and
  an LLM checking every minute is slow, costly and can't be tested.

## Architecture

```
Claude / ChatGPT ──MCP (Streamable HTTP, OAuth 2.1)──▶ codetrade mcp ──▶ Capital.com REST/WebSocket
                                                          │
                                         Postgres (trades, alerts, audit)
                                                          │
                       codetrade worker (every 30–60 s) ──┴─▶ notifications (WhatsApp / ntfy)
```

Reused from Owlid (Go, `VisualCodeProjects/owlid`):
- MCP server with `github.com/modelcontextprotocol/go-sdk`, stateless Streamable
  HTTP at `/mcp`, Host-header check (`internal/hub/mcp.go`).
- OAuth 2.1 with passkey sign-in, dynamic client registration, rotating refresh
  tokens (`oauth.go`); this is what Claude and ChatGPT connectors require.
- Confirmation codes: 6 digits, 10 minutes, 5 attempts, hashed, bound to the exact
  action, rate-limited (`mcpDecideVia`, `sendCode`, `checkCode`); passkey link
  for high-risk actions.
- Notifications: WhatsApp Cloud API and ntfy push, text redaction
  (`internal/notify`).
- Credentials at rest: AES-256-GCM with a purpose-bound key (`secrets.go`);
  rate limiter (`server.go`); signed audit log (`internal/audit`).
- Server instructions and tool outputs mark external text (news) as untrusted
  data, never instructions.

## Tools

| Group | Tool | Notes |
|---|---|---|
| Market | `get_quote`, `get_candles(epic, resolution, lookback)` | 1m to daily; returns data the chat can chart |
| | `get_indicators`, `scan_setups(epic, timeframe)` | EMA 9/21/50, RSI, ATR, swings, levels; EMA21 bounce detector from the research code |
| Context | `get_gas_storage`, `get_weather_demand`, `get_economic_calendar`, `get_news` | EIA storage, Open-Meteo degree days, calendar; news marked untrusted |
| Account | `get_account`, `list_positions`, `get_position` | live P&L, margin |
| Trading | `preview_trade(epic, direction, size or risk)` | shows size, margin, cost, emergency stop; no order |
| | `place_trade(preview_id, code)` | executes only with the confirmation code sent to the phone |
| | `close_position(position_id, fraction, code)` | full or partial close, confirmed by code |
| | `halt_trading` | kill switch; no code needed (it only reduces risk) |
| Alerts | `set_alert(position_id, profit_pct or loss_pct or price)`, `list_alerts`, `cancel_alert` | the worker notifies the phone when one fires |
| Performance | `get_performance(period)`, `get_trade_history(from, to)` | wins/losses, P&L, by instrument and week; raw rows for charts |

Annotations: `readOnlyHint` on read tools; `destructiveHint` on `place_trade` and
`close_position`.

## Guardrails (in code, not in prompts)
- **Emergency stop at the broker on every trade** (recommended; awaiting the
  user's decision): wide (for example 2–3 ATR or a maximum loss in MXN), placed
  automatically. Normal exits stay manual through chat.
- Maximum size per trade, maximum open positions, maximum trades per day, daily
  loss limit (blocks new trades), kill switch.
- Every order needs a fresh preview and a confirmation code; idempotency keys;
  every action in the signed audit log.
- Demo account first.

## Phases
1. **Read-only.** Market, account and performance tools; hosted with OAuth;
   connected to Claude and ChatGPT; demo account.
2. **Trading and alerts.** Preview, place and close with code confirmation;
   emergency stop; limits; worker with profit/loss alerts and notifications.
3. **Context.** Gas storage, weather, calendar, news; weekly review on request.
4. **Live account** at minimum size once the demo runs cleanly.

## Open decisions
1. Emergency stop on every trade (recommended).
2. Confirmation and alert channel: WhatsApp (as Owlid) or ntfy push.
3. Hosting: Google Cloud Run (current CodeTrade plan) or alongside Owlid's server.
