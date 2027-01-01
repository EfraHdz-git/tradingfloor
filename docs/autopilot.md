# Autopilot (TradingFloor V2)

How the system is built and orchestrated (services, schedules, workflow,
data, security) is in [architecture.md](architecture.md).

Competing AI teams trade a small Capital.com account on their own, inside a
risk budget that only the owner can change. The principle is to give the
agents freedom over trading decisions but no freedom to redefine their own
risk budget.

## Separation of duties

| Part | Owns | Code |
|---|---|---|
| AI agents | market judgement: direction, entry range, stop, target, hold, later stop moves and exits | `internal/auto/teams.go`, `season.go`, `manager.go` |
| Risk Engine | financial limits; sizes trades (shrinks size, never tightens the stop) | `internal/auto/risk.go` |
| Execution Service | the only autopilot code that writes to the broker | `internal/auto/execution.go` |
| Owner | policy, sizes, mode, overrides, by passkey | `autopilot_*` MCP tools |

## Risk policy (defaults, changed only by passkey)

| Limit | Default |
|---|---|
| Risk per trade, loss at the stop | 10% of balance (raised from 2% on 2026-12-21 so the owner's sizes apply) |
| Daily loss, realized plus open | 5% (passkey override) |
| Margin in use after a trade | 50% of equity, using the account's real leverage (passkey override) |
| Total open risk at stops | 20% |
| Same-direction risk in a correlated group (US indices; gold and silver; USD pairs) | 12% |
| Pilot drawdown from the LIVE start | 20%: pauses the autopilot |
| Minimum reward/risk | 1.0; spread at most 25% of the stop distance |
| Stop loss and target | mandatory on every trade |
| Instrument sizes (ceiling per market) | NATURALGAS 300, OIL_CRUDE 30, GOLD 1, SILVER 50, COPPER 400, US100 0.2, US500 0.6, EURUSD 5000, GBPUSD 4000, USDJPY 5000, AUDUSD 8000 |
| Entry window | 22:00–11:00 Mexico City, Sunday to Friday; positions are managed at any broker hour |
| Hedging | must be on in the account, checked before every live trade |
| Weekends | no new trades from Friday 11:00 Mexico City to Sunday 22:00. Holding over the weekend is the manager agent's decision (Friday review below) |

Trades within the policy never ask. A trade blocked only by the margin or
daily-loss limit asks for the passkey (5-minute expiry). On approval it is
re-checked with only those limits waived.

## A round

1. **Trigger.** A deterministic screener runs every 15 minutes in the window.
   Rounds requested from the chat (`request_market_scan`, `propose_trade`)
   run at the next pass during broker hours even outside the entry window:
   the owner asked for them (decided 2026-12-21).
   It looks for range expansion and for tests or breaks of hourly swings,
   with a spread filter. A cheap scout model scans all 11 markets once an
   hour. The owner can also ask for a round from the chat. Limits: 2 rounds
   per pass and a 90-minute cooldown per market; no daily round cap.
2. **Teams think independently** on one identical snapshot (candles on four
   timeframes, indicators, swings, calendar, screened news). Discovery
   proposes, then Confirmation confirms, adjusts or rejects.
3. **Blind judging.** Proposals are relabeled A, B, C in random order and
   provider and model names are removed. Each team's judge grades the other
   teams' proposals on groundedness, logic, risk discipline and consistency.
4. **The committee** picks one answer, a trade or a NO TRADE, or none. A
   chosen abstention means no trade and credits that team; correct
   abstentions are also credited on the leaderboard as the loss they avoided
   (minus the average R of the trades the others took). A committee per
   provider (Google, Anthropic, OpenAI) decides every round independently;
   which one's decision counts rotates by round and the others are shadow
   committees, so committees can be compared on identical rounds. On a tie,
   the historical champion's proposal wins. ChatGPT's setups are confirmed
   by a rotating non-OpenAI model, and the regime view rotates providers.
5. **Paper twins.** Every trading proposal is paper-traded at the live
   bid/offer (spread and overnight funding included), the winner's too.
   Live minus paper for the same decision measures execution separately from
   decision quality.
6. **Live** (LIVE mode only): winner → Risk Engine → Execution Service.
   Execution uses an idempotency key, a fresh quote and an entry-range check.
   An unconfirmed order is reconciled from the account, never resent.

## Position Manager

Code only decides when to ask: at 50%, 70% and 90% of the way to the target,
on event triggers, and (live positions and their paper twins only) at most hourly (8 reviews besides the milestones, 6 reviews per
pass). The owning team's manager agent answers HOLD, MOVE_STOP or CLOSE. A
stop may only move in the trade's favour and must keep the broker's minimum
distance. The winner's live position and its paper twin get the same
decision. R is always measured against the initial stop.

## Seasons and the champion

The champion of a round (the committee's pick) and the historical champion
are different. Each round starts fresh. The historical champion is the
leaderboard leader and only breaks committee ties.

- **Rule (fixed before the first trade):** season 1's seed champion was
  drawn at random and announced. Once any team has 30 closed paper trades,
  the champion is the team whose ideas made the most money (paper, at the
  size the system would have traded) among teams with 30 or more
  closed trades (by money since 2026-12-22, the owner's decision; total R
  before). Since 2026-12-26 (the owner's decision) the champion must also be
  making money: a team whose ideas are losing is never champion, and until a
  team qualifies there is none (ties then stay with the committee's pick).
  The seed is only used for the "follow the champion" comparison while there
  is no champion.
- **Season length and the season end (the owner's decision, 2026-12-26):** a
  season lasts 200 rounds (500 until 2026-12-28; the owner can also end a
  season early from the dashboard). At the limit no new rounds start, so no new live
  trades; open trades are still managed by their teams. The evaluation then
  runs by itself, one step per pass: the Performance Review over the whole
  season, then the Season Planner (the reviewer's model), which studies the
  per-role results, counterfactuals, committee comparisons and costs and
  proposes the next lineup, mixed teams allowed. Invalid parts of the plan
  (unknown models, unconfigured providers) are left out. The next season
  starts only when the owner approves, with the passkey, the proposed lineup
  or the current one (`autopilot_new_season`). Teams that leave the lineup
  keep managing the trades they still have open (`retired_teams`).
  Standings (scorecard and leaderboard) count the current season only.
- **Rule-only trading (the owner's decision of 2026-12-29, switched on with
  the passkey, lineup structure 3):** the AI teams stop; the screener rule's
  idea is every round's pick and trades live at the owner's size for the
  market (the risk-per-trade limit is 0: sizes are never reduced); the daily
  loss limit only stops new trades once today's realized loss reaches it (no
  resizing, no passkey requests). The trade guardian (`shadow_manager` route,
  role `rule_manager`, dashboard card "Trade guardian (paper)") watches a
  paper copy of every rule trade, never the live one. It is asked only when
  its copy has used 75% of its time limit, or the price is within 25% of the
  stop distance from the stop: one call per trigger per trade. It sees the
  hourly and 4-hour trend and structure and answers HOLD, EXTEND_TIME (adds
  the original hold again, once), WIDEN_STOP (to just beyond the nearest
  swing, at most 0.5 hourly ATR further than the current stop, once; it
  never tightens) or CLOSE (only when the setup is clearly broken). Its calls
  are scored against the untouched trade by kind (closed early, widened the
  stop, extended the time, moved the stop, moved the target, left alone) and
  it can be considered for live trades only after 30+ settled pairs with
  positive value.
- **Rule exit variants (paper, no AI):** every screener-rule paper trade
  opens copies (kind `exit_variant`, team `baseline-rule`, detail
  `{"variant": ...}`) with the same entry and other exits: `stop_1_5atr`
  (stop 1.5 hourly ATR, target 2.25 ATR), `stop_2atr` (stop 2 ATR, target
  3 ATR), `stop_beyond_swing` (stop at the nearest hourly swing low for a
  buy, high for a sell, plus 0.1 ATR, target 1.5× that distance; skipped
  when the swing is on the wrong side or more than 3 ATR away) and `hold_8h`
  (the rule's levels, 8-hour hold). They are never live, managed or judged,
  and are compared on the Leaderboard's Paper tab ("Rule exit variants").
- **Excursions:** every paper trade records its maximum favourable and
  adverse excursion in R (detail `mfe_r` / `mae_r`, against the initial
  stop), exported to BigQuery with the proposal's detail.
- **Your interventions:** for each closed live screener-rule round, the
  value of the owner's intervention is the live R minus the rule's own paper
  trade R for the round. A round counts when the live exit differs from the
  paper one (results more than 0.3R apart or close times more than 5 minutes
  apart) or the owner used the time-limit buttons. The dashboard's Live tab
  shows the rounds, the total value, helped and hurt counts and the most
  recent ones. ChatGPT's entry orders
  and the owner's manual trades go on as before. The switch also removes the
  entry window: new trades at any broker trading hour.
  The rule opens at most one live trade per market and direction per market trading day (it resets at the daily close, 22:00 UTC, since 2026-12-30; the paper strategies follow the same day)
  (policy `one_rule_trade_per_market_per_day`, on by default since
  2026-12-29): on paper, re-entering the same move soon after a close lost
  money, most of all after a win (-0.55R per trade within an hour). The other
  direction is allowed, and the rule's paper trades go on, to measure it.
  Each rule trade names its setup (breakout above or below the hourly swing,
  bounce off the swing high or low, range expansion). Bounce off the swing low
  and range expansion are paper-only (policy `rule_paper_only_setups`, the
  owner's decision of 2026-12-29: on paper they won 32% and 35% of the time,
  -7.9R and -6.5R, while the other three setups made money); they keep being
  recorded.
- **The rule-strategy league (paper only, the owner's decision of
  2026-12-29):** seven classic, free strategies check every market at every
  screener scan, independent of the screener's picks, and paper-trade their
  signals (team `strat-<name>`, kind `strategy`; at most one trade per
  strategy, market and direction per day; same trade shape as the screener
  rule: entry within a 15-minute ATR, stop 1 hourly ATR, target 1.5 hourly
  ATR, 4-hour hold). No AI calls, no broker orders, no manager; their records
  are not season rounds and stay out of the rounds list. Scored in R on the
  Paper tabs, so the next season can compare them with the screener rule.
  - Trend pullback: hourly close and EMA20 above EMA50, the last 15-minute bar
    dips to the hourly EMA20 and closes back above it: buy (mirror: sell).
  - Donchian 20-hour breakout: the hourly close breaks the previous 20 bars'
    high (buy) or low (sell).
  - RSI extremes: hourly RSI(14) under 25 buy, over 75 sell.
  - Opening-range breakout: within 4 hours of the London (07:00 UTC) or New
    York (13:30 UTC) open, a 15-minute close beyond the first hour's range.
  - Connors RSI(2): above the 200-hour average, below the 5-hour average and
    RSI(2) under 10: buy (mirror: sell).
  - NR7 breakout: the last hourly bar is the narrowest of 7, all 7 above
    (below) the EMA20, and the price breaks its high (low).
  - Bollinger squeeze breakout: the hourly Bollinger(20,2) width hit its
    50-bar low in the last 3 bars and the close is outside a band.
- **Judging the judge:** over settled rounds, the committee's picks are
  compared with a random pick (no trade included), with always following the
  champion, and with the best single team.

## Cost control

- Per-provider monthly caps (Google $70, OpenAI $20, Anthropic $60) and daily caps ($3.50, $1, $3); support roles have daily caps too (committee $1.50, evaluator $0.60). A team whose provider is at
  its cap sits out.
- Prices for every model are in `internal/ai`; an unpriced model is refused.
- Every model call is recorded in `agent_decisions` with tokens, cost,
  latency and the prompt version.
- There is no daily round cap: rounds run all through the entry window, and the per-provider budgets bound the cost.

## Strategy league additions (2026-12-30)

Hourly, paper only, the league's common trade shape: **9 EMA bounce** (EMA9 above a rising EMA21 trend, the bar dips to the EMA9 and closes above), **50 EMA bounce** (EMA50 above EMA200 and rising), **break of structure** (a higher low, then the first close above the last swing high; mirror), **EMA 20/50 cross** and **Supertrend(10, 3) flip** (trend following).

### Tori Trades trend lines (4h, paper)

From the owner's checklist (Tori Trades, swing trading), made mechanical in `internal/auto/tori.go`, and reworked after the owner shared Tori's own charts (lines over months to years, any slope, either side of the price):
- 4-hour candles are built from Capital.com's hourly candles the way TradingView draws Capital.com's charts: from each session's open after a trading gap (the daily break, about 23:00 UTC, or the weekend), the session's last bar possibly short (`sessionBars`). Capital's own `HOUR_4` candles start at midnight UTC and don't match.
- History: about two years of 4-hour candles per market, read once in pages (`CandlesRange`), then only the latest 60 bars are merged when a bar closes. The line search (`toriFind`) reruns only when a new bar has closed (a few milliseconds per market).
- Lines through the major swings (the extreme of 12 bars each side): A+ means 3+ taps (minor swings within 0.3 ATR, 6+ candles apart and an eighth of the line's length apart), longer than 21 days, under 45 degrees on a 3-month 16:10 chart, no 4-hour close beyond it (wicks may poke 0.5 ATR). The same line through slightly different swings counts once.
- Watched: the two nearest holding lines above and below the price, if they're on the 3-month chart's view (its range plus as much again each way). Lines broken in the last 30 days are kept for the chart.
- Levels (Tori's yellow lines): major swings clustered within 1.5 ATR, touched twice or more; the nearest three above and below, at least 2 ATR apart.
- Entry: the first 4-hour close past a line (above a line over the price buys, below a line under it sells). Stop: the nearest holding line on the other side where the 4th candle after the break would touch it (0.3 to 5 ATR away), else beyond the 10-bar swing. Target: the first level giving at least 2R (2R if none). One trade per line, at most 30 days.
- Markets: commodities only, as Tori trades (the owner's decision of 2026-12-31): gold, silver, crude oil, natural gas, copper and `PLATINUM` (read only for this strategy). One open paper trade per market and direction per timeframe. A 15-minute version runs alongside (team `strat-tori_trendline_15m`): the same candle counts, time rules divided by 16 (history 45 days).
- The **Trend lines** page (`/app/trendlines`; `GET /api/app/tori`, `GET /api/app/tori/{epic}?tf=&live=1&since=`) draws the chart zoomed out to the lines' span (candles merged to fit), the lines, taps, recent breaks, levels and the last price. It is live: Capital.com's price stream (WebSocket, one connection opened while a chart is watching, only the watched markets subscribed, ping every 2 minutes, a new session if Capital revokes it) pushes quotes through `GET /api/app/tori/{epic}/ticks` (server-sent events, at most 4 a second) and the forming candle moves with them. Every 20 seconds the chart also reads the newest candles (the server refreshes them at most every 10 seconds), and the lines every minute; without the stream that refresh alone runs. The stream doesn't use the REST request limit the trading shares.

## Trading schedule (Settings page)
- **Default sizes** (`POST /api/app/sizes`, `{"sizes": {"GOLD": 1}}`): the size per market (above 0), checked against Capital.com's minimum, maximum and size step, then saved with the passkey (`autopilot_sizes`). The rule trades them exactly; ChatGPT's orders default to them.

- **Paper only** (`POST /api/app/trading/paper`): instant, no passkey. Real orders stop; the rounds, the rule, the strategies and Tori's trend lines keep trading on paper; open real trades keep their stops.
- **Pause trading now** (`POST /api/app/trading/pause`): instant, no passkey. Open trades keep their stops; no new trades start.
- **Resume** (`POST /api/app/trading/resume`, mode LIVE or PAPER): passkey (`autopilot_resume`).
- **Trading hours** (`POST /api/app/trading/schedule`): start and end entered in the browser's time zone and stored with it (`Timezone`, `EntryWindowStart`, `EntryWindowEnd`); passkey (`autopilot_schedule`). The window is checked in that zone, so daylight saving and the server's clock never shift it. Overnight windows (start after end) work. Empty start and end mean all broker hours. Broker hours and the 22:00 to 23:00 UTC maintenance break always apply. The page shows the UTC equivalent for reference.

## Visibility

- **ChatGPT entry orders (season 2, decided 2026-12-29):** `place_entry_order`
  (same as `propose_trade`) is the alert that places the trade. Checked every
  minute until its expiry, it goes out at ChatGPT's own size, stop and target
  when its condition is met: trigger `price` (the price inside
  entry_min..entry_max) or `candle_close` (a completed 5m/15m/1h candle that
  closed above/below `trigger_level` after the order was placed, and the
  price still inside the entry range). `set_alert` only notifies.
- **ChatGPT:** `autopilot_dashboard`, `autopilot_leaderboard` and
  `autopilot_rounds`, plus updates for rounds, manager actions, closes,
  approvals and the Sunday champion review.
- **Public `/scoreboard`:** results in R only (no balance, sizes, money or
  reasoning text). Rounds appear once settled and at least a day old.

## Lineup (default; change with `autopilot_set_model`)

| Team | Discovery | Confirmation | Judge | Manager |
|---|---|---|---|---|
| gemini | gemini-3.5-flash low | gemini-3.5-flash high | gemini-3.5-flash low | gemini-3.5-flash low |
| openai | gpt-6.2-sol low | gpt-6.3-astra medium | gpt-6-luna low | gpt-6.2-sol low |
| anthropic | claude-opus-5-5 low (fallback sonnet-5-5) | claude-opus-5-5 medium (fallback sonnet-5-5) | claude-haiku-5-5 low | claude-opus-5-5 low |

The committee panel is gemini-3.5-flash (high), claude-sonnet-5-5 (medium)
and gpt-6.2-sol (medium); the deciding one rotates by round. ChatGPT's setups
are confirmed by gemini-3.5-flash or claude-sonnet-5-5 (rotating), the scout
is claude-haiku-5-5 (low) and the Performance Review Agent claude-opus-5-5
(high).

## Evaluation (spec §12, §20)

| Question | Evidence |
|---|---|
| Does a team beat no AI? | Non-AI baselines trade every round: the screener rule's own direction and a coin flip (1 ATR(1h) stop, 1.5 ATR target, 4 h hold). |
| Can a team that abstains trade at all? | When discovery says NONE it still states the setup it would take if it had to (forced setup). It is paper-traded only, never judged, never live. Skill = the forced setups' R; selectivity = the team's own trades' average R minus the forced setups' (positive: it stays out of the worse trades). Leaderboard `forced_*` fields, view `v_forced_setups`. |
| Does waiting help? | When confirmation answers WAIT (valid idea, entry not ready), the round also paper-trades an "enter now" copy: the idea entered at once at the market with its own stop and target (none when the price is already past either). Paper only, never judged, never live (kind `enter_now`, decided 2026-12-27). A wait's value = the team trade's R (0 if it never entered) minus the copy's R; per-role results `waits`, `wait_pairs_settled`, `wait_value_r`, also counted in the confirmer's value on the leaderboard. |
| Does AI improve a profitable rule? | The simple rule competes blind in every round (judges and all three committees grade it like a team's idea), paper only until 100 closed trades and an owner decision. Its idea also runs as an AI-checked version (a rotating team's confirmer confirms, adjusts, holds or rejects it) and an AI-managed copy (that team's manager manages it), all with the same fills and costs. Leaderboard `rule_study`; scorecard cards "Rule + AI check" and "Rule + AI manager". |
| Was confirmation right? | When confirmation rejects or changes a discovery idea, the original idea is paper-traded as a counterfactual; value = final R minus the original's R, plus the correct-rejection rate. |
| Does the Position Manager add value? | Every team trade has an unmanaged twin (original stop and target, never touched); value = managed R minus the twin's R. |
| Do judges and the committee know quality? | Correlation of judge grades, committee scores and stated confidence with paper R; committee vs a random pick and vs following the champion. |
| Do agents invent data? | A deterministic grounding check (price claims vs the snapshot) and cross-provider rubric evaluation of every decision (groundedness, instruction following, decision correctness, risk compliance, no hallucination), graded before outcomes are known. |
| Which model per role? | Per role x model x effort: calls, schema pass rate, errors, cost, latency p50/p95/p99, reasoning tokens, and the role's outcome measure. |
| Why? | The weekly Performance Review Agent explains results from all of the above and recommends actions (the owner decides). |

Google's bill arrives through the Billing Export (standard usage cost, into
`tradingbud`): `v_cloud_cost_daily` is the daily cost per service after
credits, and `v_ai_cost_reconciliation` compares the gateway's recorded
Google model cost with what Vertex AI billed (a large gap means a price in
`internal/ai` is wrong).

Everything is in BigQuery (dataset `tradingbud`, exported after every pass;
views in `deploy/bigquery/views.sql`, applied with `deploy/bigquery/apply.py`).
Vertex AI's managed Gen AI Evaluation Service also grades each round's
winning decision (evaluator `vertex/managed-evaluation`, metric
`decision_quality`, 1 to 5), next to the cross-provider rubric. It runs in
the global location, which the project's location policy allows as an
exception to the organization's US-only list. `VERTEX_EVAL=off` disables it.

## Candidate pipeline (spec §7)

Proposals are one of three decisions: EXECUTE (entry ready now), WAIT FOR
ENTRY (a conditional setup at a level the trader names) or NO TRADE. Judges
and the committee see each proposal's entry readiness, computed from the
current price, and grade a conditional setup on the setup and its level, not
on whether price has reached it yet (prompt v2.6). A conditional winner
becomes a candidate below.

A round winner that can't enter yet (price outside its entry range, or its
confirmation said WAIT) becomes a candidate: `waiting_for_price` ->
`under_review` (fresh CONFIRM / WAIT / INVALIDATE by the owning team's
confirmation agent) -> Risk Engine -> Execution Service. Candidates expire
after 4 hours or 8 reviews; every state change is kept in the candidate's
history. The autopilot's own candidates enter only inside the entry window:
when it closes (11:00 Mexico City, and the Friday cut-off) the waiting ones
are cancelled, and their paper trades with them. ChatGPT's setups and rounds
the owner asked for from the chat keep the owner's exception: they may enter
during broker hours until their own expiry. ChatGPT's `propose_trade` enters as the `chatgpt` contender of the
next round and follows the same path; it is never executed directly.
Paper trades wait for their entry range the same way.

## Gateway (spec §6, §11, §13–15)

- Strict JSON-schema output on every provider, effort per role, timeouts.
- Retries on transient errors; per-provider circuit breaker (5 failures ->
  2 minutes' rest); fallback models within the same provider.
- Model Armor (`tradingbud-gateway-v1`) screens every call's untrusted
  input and its output, in block mode; a match or unavailable screening
  stops the call. Every verdict is stored and exported.
- Monthly and daily budgets per provider, plus daily caps per support role
  (judge, committee, evaluator, regime, scout, reviewer) so support work
  can't use up a provider's budget before the decisions; exhaustion never
  stops position management. ChatGPT's setups fall back to the next
  non-OpenAI confirmer on an operational failure, are requeued (up to 3
  tries) when none answers, and then end as `operational_failure`, never
  as a lost competition.
- Every call records tokens (incl. cached and reasoning), cost, latency,
  screening latency and cost, retries, fallback, schema and security
  verdicts, and links to its round; spans go to Cloud Trace (OTLP).

## Position Manager triggers (spec §10)

Milestones (50/70/90% of the original target), hourly, the Friday-close
weekend review, profit giveback, a break of the hourly structure behind the
trade, a high-impact release within the hour and volatility shocks. The
manager answers HOLD, MODIFY_PROTECTION (stop only in the trade's favour;
take-profit may move or extend) or CLOSE. Partial close is not offered:
Capital.com's API closes whole positions.

## Infrastructure (spec §3, §8, §17)

| Piece | What it does |
|---|---|
| Cloud SQL PostgreSQL 16 (`tradingbud-pg`) | the transactional store (moved from SQLite on 2026-12-21; daily backups, point-in-time recovery) |
| `tradingbud-execution` (Cloud Run, private) | the only component that writes to Capital.com: manual approved trades, monitor rules and the autopilot all send it execution requests |
| Transactional outbox -> Pub/Sub `tradingbud-events` | domain events (§17) written with the state change, published every minute |
| BigQuery subscriptions | every event archived in `tradingbud.events`; dead letters in `tradingbud.events_dlq` |
| Push subscription -> `/internal/events` | idempotent consumer (security violations, unconfirmed executions, budget thresholds); dead-letter topic after 5 attempts |
| Cloud Tasks `tradingbud-reviews` | a WAIT schedules the candidate's next review at that time |
| Cloud Workflows `tradingbud-autopilot` | every 15 minutes: plan, one round per picked market in parallel, analytics export |
| Cloud Trace (OTLP) | spans for passes, rounds, teams, model calls, Model Armor, risk, execution |
| Terraform (`infra/terraform`) | the whole stack, parameterized by environment (prod only exists today) |

## Status against the spec

Built: sections 3-20 of the V2 spec, with these exceptions:

- Historical replay: out of scope by decision.
- Partial close: Capital.com's API closes whole positions.
- Environments: production only, by decision; Terraform creates dev or
  staging when needed.
