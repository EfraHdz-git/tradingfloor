# TradingBud

A trading assistant for Capital.com, used from Claude or ChatGPT through MCP.
The user makes every trading decision; TradingBud provides market data,
analysis tools, execution with passkey approval, alerts, and honest performance
tracking. Plan and decisions: [docs/mcp-plan.md](docs/mcp-plan.md).

> Research system and personal tool, not financial advice.

## Layout

```
cmd/tradingbud     the single binary: MCP server (and, from phase 2, the alert monitor)
internal/capital   Capital.com REST client
internal/mcpserver MCP tools
internal/store     SQLite (multi-user schema, invites, hash-chained audit log)
internal/httpserver, internal/logging
ml/                Python research: backtests, ML/LLM experiments (docs/training-protocol.md)
infra/terraform    Google Cloud foundation
```

## Run locally (Capital.com demo or live key in ml/.env, git-ignored)

```
go build -o tradingbud ./cmd/tradingbud
ENV_FILE=ml/.env ./tradingbud          # serves http://127.0.0.1:8080/mcp
go test ./...
```

Until OAuth + passkey sign-in is in place, the server only listens on
127.0.0.1 and refuses to run in the cloud.

## Research

`docs/training-protocol.md` records 15 pre-registered rounds of strategy
research (ML, LLM, technical setups on 11 markets, trend following, intraday);
`docs/research-*.md` summarize the literature and open-source projects.
