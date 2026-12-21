# Autopilot (TradingBud V2)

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
| Weekends | no new trades from Friday 11:00 Mexico City to Sunday 22:00; every position's time limit ends by Friday 18:50 UTC, so nothing is held over the weekend |

Trades within the policy never ask. A trade blocked only by the margin or
daily-loss limit asks for the passkey (5-minute expiry). On approval it is
re-checked with only those limits waived.

## A round

1. **Trigger.** A deterministic screener runs every 15 minutes in the window.
   It looks for range expansion and for tests or breaks of hourly swings,
   with a spread filter. A cheap scout model scans all 11 markets once an
   hour. The owner can also ask for a round from the chat. Limits: 2 rounds
   per pass, 10 per day, and a 90-minute cooldown per market.
2. **Teams think independently** on one identical snapshot (candles on four
   timeframes, indicators, swings, calendar, screened news). Discovery
   proposes, then Confirmation confirms, adjusts or rejects.
3. **Blind judging.** Proposals are relabeled A, B, C in random order and
   provider and model names are removed. Each team's judge grades the other
   teams' proposals on groundedness, logic, risk discipline and consistency.
4. **The committee** picks one proposal or none. On a tie, the historical
   champion's proposal wins.
5. **Paper twins.** Every trading proposal is paper-traded at the live
   bid/offer (spread and overnight funding included), the winner's too.
   Live minus paper for the same decision measures execution separately from
   decision quality.
6. **Live** (LIVE mode only): winner → Risk Engine → Execution Service.
   Execution uses an idempotency key, a fresh quote and an entry-range check.
   An unconfirmed order is reconciled from the account, never resent.

## Position Manager

Code only decides when to ask: at 50%, 70% and 90% of the way to the target,
and otherwise at most hourly (8 reviews besides the milestones, 6 reviews per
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
  the champion is the team with the most total R among teams with 30 or more
  closed trades.
- **Judging the judge:** over settled rounds, the committee's picks are
  compared with a random pick (no trade included), with always following the
  champion, and with the best single team.

## Cost control

- Per-provider monthly caps (default $10 each). A team whose provider is at
  its cap sits out.
- Prices for every model are in `internal/ai`; an unpriced model is refused.
- Every model call is recorded in `agent_decisions` with tokens, cost,
  latency and the prompt version.
- The expected total is about $12–15 a month at the round caps.

## Visibility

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
| anthropic | claude-opus-5-5 low | claude-opus-5-5 medium | claude-haiku-5-5 low | claude-opus-5-5 low |

The committee is gemini-3.5-flash at high effort and the scout is
claude-haiku-5-5 at low effort.
