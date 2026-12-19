# Training protocol (fixed before any results were seen, 2026-12-15)

Searching many models and settings will eventually find one that looks good by
luck. This protocol limits that: the search space, the test and the bar are
fixed here, every configuration's result is reported, and the final holdout is
used once.

## Data

- Hourly closed candles, 2018-01 to 2026-12, from the TradeLab database copy.
- Instruments: **US100** and **NATURALGAS** (US500 kept as a third experiment).
- Candidates are the events TradeLab's rules detect (EMA bounces, BOS, range
  breakout, sweep-reclaim, momentum expansion, session impulse, RSI reversal, EMA
  crossover). Features come from the same causal code (`tl_features.py`).
- Entry is the **next bar's open** after the signal bar closes. Spread is charged
  on every trade.

## Outcomes (labels)

Each event is simulated under three exits, fixed in advance (R = stop distance):

| Exit | Stop | Target | Max hold |
|---|---|---|---|
| `b10` | 1.0 ATR | 1.0 ATR | 12 bars |
| `b15` | 1.0 ATR | 1.5 ATR | 24 bars |
| `b20` | 1.0 ATR | 2.0 ATR | 48 bars |

Label = the trade made money under that exit (R > 0). When stop and target fall
in the same bar, the stop counts first.

## Models (fixed settings, no tuning)

Logistic regression, random forest, histogram gradient boosting, XGBoost.
Search space: 2 instruments × 3 exits × 4 models = 24 configurations, plus a
no-ML baseline per exit.

## Test: walk-forward 2021–2025

For each test year Y: train on years before Y-1, pick the threshold on year Y-1
(the threshold that maximises expectancy with at least 30 trades), then trade
year Y untouched. One position at a time. The five test years are combined.

## "Solid" (all must hold, on the combined 2021–2025 out-of-sample trades)

1. At least 150 trades
2. Profit factor ≥ 1.3
3. Expectancy ≥ +0.10R per trade
4. Positive in at least 4 of the 5 years
5. Better expectancy than the no-ML baseline on the same exit

## Then

- Finalists are scored **once** on 2026 (Jan to Dec). 2026 was used to judge
  TradeLab's old models, but no new model or setting is chosen with it.
- A model passing everything goes to paper trading (shadow) before real money.
- Later runs on Vertex AI (AutoML Tabular, sequence models) are judged by this
  same protocol and the same bar.

## Results, run 1 (2026-12-15): nothing passed

All 24 configurations failed the bar. Full tables: `ml/data/walkforward/results_*.csv`.

- **US100:** best was XGBoost with the `b20` exit: 1,431 trades, PF 1.07, +0.044R per
  trade, positive in all 5 years. Consistent, but far below the bar (PF 1.3, +0.10R).
  Every other configuration was near zero or negative.
- **NATURALGAS:** negative everywhere (PF 0.60 to 0.87).

Why: **before costs, the hourly events have almost no edge** (all events, gross:
-0.02R to +0.02R per trade). The ML filters improve on taking every event, but
they can't create an edge that isn't there. Costs then decide the result:

| | Spread cost per trade (median) |
|---|---|
| US100, 1 ATR(H1) stop | 0.04R |
| NATURALGAS, 1 ATR(H1) stop | **0.26R** (assumed spread 0.006; to verify) |

Conclusion: changing the algorithm (deep learning, AutoML) is not the lever.
The lever is the **trade structure**: a timeframe and stop size where an edge
exists before costs and the spread is a small fraction of the risk.

## Round 2 protocol (fixed before results, 2026-12-15)

Same walk-forward test, models and "solid" bar as round 1, with these changes:

- **Timeframes:** 4-hour (H4) and daily (D) bars, built from the hourly history
  (UTC buckets; an H4 bucket needs ≥ 3 hourly bars, a daily bucket ≥ 12).
  Events and features are computed on those bars with the same causal code.
- **Entry:** the first hourly open after the signal bar closes.
- **Exits** (in ATR of the signal timeframe), simulated bar by bar on the hourly
  candles inside each H4 or daily bar:

  | Exit | Stop | Target | Max hold H4 | Max hold D |
  |---|---|---|---|---|
  | `x15` | 1 ATR | 1.5 ATR | 18 bars (3 days) | 10 bars |
  | `x20` | 1 ATR | 2 ATR | 30 bars (5 days) | 15 bars |
  | `x30` | 1 ATR | 3 ATR | 48 bars (8 days) | 30 bars |

- **Costs:** spread as before, plus **overnight funding of 0.02% of notional per
  day held** (assumed; charged in both directions).
- **Instruments and direction:** US100 both directions and long-only; NATURALGAS
  both directions; US500 both directions and long-only (third candidate).
- **Minimum trades:** 150 for H4, **100 for daily** (daily bars give far fewer
  signals; each one risks a larger move). Threshold selection needs 30 (H4) or
  15 (D) validation trades.
- Search space: (US100 2 + NG 1 + US500 2) × 2 timeframes × 3 exits × 4 models =
  120 configurations. Because so many are tried, a pass also has to hold on the
  2026 holdout before it counts.

## Results, round 2 (2026-12-15): one pass, failed the holdout

120 configurations. Full table: `ml/data/walkforward/round2_results.csv`.

- **One pass on 2021–2025:** US500, H4, long-only, `x30`, random forest: 164 trades,
  PF 1.39, +0.273R, 5 of 5 years positive, max drawdown 10.7R.
- **2026 holdout (scored once):** 74 trades, PF 0.86, **-0.115R**, worse than the no-ML
  baseline (-0.048R). With 120 configurations tried, a lucky pass was expected; the
  holdout caught it. **Rejected.**

What round 2 did show (patterns, not proof):

- Longer timeframes are better: the no-ML baselines on daily bars are near or
  above zero after costs, while H1 and H4 are clearly negative.
- Natural gas on daily bars is positive with no ML at all (PF 1.07 to 1.10).
- Long-only on indices is better than both directions. That may just be the
  indices' upward drift, which buy-and-hold captures more cheaply, so any
  long-only strategy must be compared with buy-and-hold.
- Daily strategies produce only 20–30 trades a year per instrument. The ML
  filters cut that further, below the 100-trade minimum.

Conclusion after two rounds: ML filters on top of TradeLab's technical events give
small, unstable gains. More searching over the same features would only find
more luck. A real improvement needs **information the price features don't
have**.

## Round 3 protocol (fixed before results, 2026-12-15)

Question: do natural gas fundamentals add an edge that price features don't have?

- **Instrument and timeframe:** NATURALGAS, daily bars, both directions. Same
  exits (`x15`, `x20`, `x30` daily), costs, models, walk-forward 2021–2025 and bar
  as round 2 (100 trades minimum on daily).
- **New features** (`fundamentals.py`, each joined only once it was public):
  storage vs 5-year average, weekly change vs 5-year average (1 and 4 weeks),
  year-on-year storage, heating/cooling degree days (7 days) and their anomaly vs
  normal (7 and 30 days), seasonal sine/cosine.
- **Variants:**
  - `A` events + technical features only (control; repeats round 2)
  - `B` events + technical + fundamentals
  - `C` **a decision every day**: long and short are both candidates on every
    daily bar, with a compact feature set (returns, RSI, ADX, EMA distance,
    Bollinger position) plus fundamentals. Fundamentals don't need a chart
    pattern to matter, and this gives enough trades.
- Search space: 3 variants × 3 exits × 4 models = 36 configurations. Any pass
  must also hold on the 2026 holdout.
- Data caveats: storage values are EIA's revised figures, not the first print;
  weather is realized, not the forecasts traders saw at the time.

## Results, round 3 (2026-12-15): nothing passed

36 configurations. Full table: `ml/data/walkforward/round3_results.csv`.

- **Fundamentals didn't help consistently.** Adding them improved some
  configurations and hurt others (best: XGBoost `x15`, PF 1.37, +0.19R, but only
  3 of 5 years positive). The same models without fundamentals did about as well
  (best: logistic regression `x15`, PF 1.27, 4 of 5 years).
- **A decision every day (variant C) was worse** than the event-based variants.
- The no-ML baselines on daily natural gas stay slightly positive (+0.03R to +0.13R)
  but not stable year to year.

## Summary after three rounds (192 configurations, 2026-12-15)

No ML model built on TradeLab's events, at any timeframe, with or without natural
gas fundamentals, has shown a stable edge after costs. The best results come and
go between years, which is what noise looks like. Each new round adds more tries,
which makes a lucky pass more likely, not less. Further rounds need a genuinely
new information source or a different kind of strategy, not new settings.

## Round 4 protocol: wider stops (fixed before results, 2026-12-17)

Question (from the user): do US100 and NATURALGAS setups work once trades get room
to develop? The exit analysis showed 68% of H1 stop-outs within 4 hours.

- Candidates: every TradeLab event 2018–2026 (all types pooled), and the EMA
  9/21/50 bounces on their own. No ML: this tests the setups and exits only.
- Stop: **1.5, 2 or 3 ATR** of the signal timeframe (H1, H4, D). Target: **1R or
  2R** (R = stop distance). Max hold = 24 (H1), 12 (H4) or 8 (D) bars × stop in ATR
  × target in R.
- Simulated hour by hour from the next hourly open; stop first on same-bar ties.
- Costs: spread plus overnight funding (0.02% of notional per day) on every
  timeframe.
- Grid: 2 instruments × 3 timeframes × 3 stops × 2 targets = 36 configurations,
  each for all events and for EMA bounces (72 rows), all reported.
- **Pass:** net ≥ +0.10R per trade on 2018–2025, positive in ≥ 6 of 8 years, at
  least 100 trades; then it must also be positive on 2026 (scored once).

## Round 5 protocol: exit management (fixed before results, 2026-12-17)

Strategy: NATURALGAS daily EMA21 bounces (both directions), the one setup with a
baseline edge (+0.17R, 7 of 8 years with stop 1 ATR / target 3 ATR). Entry at the
first hourly open after the daily bar closes; simulated hour by hour.

Exits (R = initial stop distance; stop of **1 ATR or 2 ATR**, daily ATR):

| Exit | Rule |
|---|---|
| `fixed` | stop -1R, target +3R |
| `breakeven` | as fixed; once price has reached +1R, the stop moves to entry (from the next hour) |
| `partial` | half closes at +1.5R, the other half at -1R or +3R; the stop is not moved |
| `trail` | stop -1R; once price has reached +1R, the stop trails 1 ATR behind the best price (from the next hour); no fixed target |

Max hold 30 daily bars (1 ATR stop) or 60 (2 ATR stop). Within an hour the stop is
checked before any target. Costs: spread plus funding by days held.
8 configurations. Pass: net ≥ +0.10R per trade on 2018–2025 and positive in ≥ 6
of 8 years, then positive on 2026 (scored once).

## Results, round 4 (wider stops), 2026-12-17: nothing passed

72 rows in `ml/data/walkforward/round4_results.csv`. Wider stops cut costs per
trade (NATURALGAS H1: 0.29R at 1 ATR → 0.11R at 3 ATR), but the setups still have
almost no edge before costs (gross -0.02R to +0.07R on H1/H4), so net stays
negative on every H1 and H4 row, both instruments. Only NATURALGAS daily with a 2R
target is slightly positive (+0.02R to +0.05R), below the +0.10R bar. On US100
daily, longer holds raise funding (up to 0.15R per trade).

## Results, round 5 (exit management, NATURALGAS daily EMA21 bounces), 2026-12-17

| Stop | Exit | Net 2018–25 | Win | Years + | Net 2026 (n) | Pass |
|---|---|---|---|---|---|---|
| 1 ATR | **fixed 1:3** | **+0.166R** | 32% | **7/8** | **+0.195R (32)** | **yes** |
| 1 ATR | breakeven | +0.174R | 24% | 5/8 | +0.106R | no (years) |
| 1 ATR | partial | +0.066R | 42% | 5/8 | +0.054R | no |
| 1 ATR | trail | +0.147R | 52% | 5/8 | -0.116R | no |
| 2 ATR | fixed 1:3 | +0.248R | 40% | 7/8 | -0.027R (28) | no (2026) |
| 2 ATR | breakeven | +0.106R | 26% | 5/8 | -0.096R | no |
| 2 ATR | partial | +0.168R | 47% | 7/8 | -0.024R | no (2026) |
| 2 ATR | trail | +0.048R | 52% | 5/8 | -0.193R | no |

The plain fixed exit (stop 1 ATR, target 3 ATR) is the only configuration that
passes both tests. Managing the exit raised the win rate but cut the big winners
this strategy lives on, and made years less consistent. A 2 ATR stop looked
better on 2018–25 but lost on 2026 (28 trades).

Caveat: this strategy was found by scanning about 180 strategy/timeframe/exit
combinations. Its 2026 result (+0.195R on 32 trades) is in line but statistically
weak on its own. Expected yield is modest: about 30 trades and about +5R a year.

## Round 6 protocol: strategy per instrument (fixed before results, 2026-12-17)

Goal: find, for each instrument, a rule-based strategy with an edge after costs.
No ML. Everything below is fixed before the run; every row is reported.

- **Instruments (11):** US100, US500, NATURALGAS, OIL_CRUDE, GOLD, SILVER, COPPER,
  EURUSD, GBPUSD, USDJPY, AUDUSD. Hourly history 2018–2026.
- **Costs:** spread in price points from Capital.com (screenshot 2026-12-17):
  US100 1.8, US500 0.4, NATURALGAS 0.005, OIL_CRUDE 0.04, GOLD 0.50, SILVER 0.05,
  EURUSD 0.00007, GBPUSD 0.00013, USDJPY 0.012, AUDUSD 0.00006; COPPER 0.006
  (estimate, to be confirmed). Funding 0.02% of notional per day (NATURALGAS
  0.011%, as shown by Capital.com).
- **Timeframes:** H4 and D (H1 already failed on costs).
- **Strategies (13):** TradeLab's 10 event types (EMA9/21/50 bounce, BOS breakout,
  range breakout, sweep-reclaim, momentum expansion, session impulse, RSI
  reversal, EMA crossover) plus three trader-style BOS versions:
  - `BOS_TREND`: break of structure in the direction of the trend (close above
    EMA50 and EMA50 rising for longs; mirror for shorts).
  - `BOS_RETEST`: after a break, enter when price returns within 0.25 ATR of the
    broken level within 5 bars and closes back beyond it.
  - `BOS_SWING`: enter on the break; stop just beyond the last opposite swing
    (0.1 ATR buffer), skipped if that stop is under 0.5 or over 3 ATR away.
- **Exits:** stop 1 ATR / target 2R; stop 1 ATR / target 3R; stop 2 ATR / target
  2R. `BOS_SWING` uses its structural stop with targets 2R and 3R. Max hold: 30
  (H4) or 20 (D) bars × stop in ATR × target in R / 2.
- **Simulation:** hour by hour from the first hourly open after the signal bar;
  stop first on same-hour ties; one position at a time per configuration.
- **Selection (all must hold):**
  1. Discovery 2018–2022: net ≥ +0.10R per trade, t-stat ≥ 2.5, ≥ 60 trades,
     positive in ≥ 4 of 5 years.
  2. Confirmation 2023–2025: net > +0.05R per trade, positive in ≥ 2 of 3 years.
  3. Finalists scored once on 2026.
- About 850 configurations are tested, so a few lucky discovery passes are
  expected; the confirmation and 2026 steps exist to remove them. Commodity
  finalists must also pass the futures-roll check before any live use.

## Results, round 6 (strategy per instrument), 2026-12-17: nothing passed

803 configurations (11 instruments × 13 strategies × H4/D × exits).
`ml/data/walkforward/round6_results.csv` has every row.

- Discovery (2018–22): 89 configurations reached +0.10R per trade, but only one
  also reached t ≥ 2.5, and it had 47 trades. **None passed.**
- Only 4 of 803 configurations reached t ≥ 2 in discovery. With no edge anywhere,
  chance alone would give about 18. The results look like no edge plus costs.
- The best discovery results mostly reversed in 2023–25 (silver daily EMA50
  bounce +0.56R → -0.10R; US500 H4 range breakout +0.25R → -0.03R).
- Consistent in both periods but below the bar (hypotheses only, not passes):
  US500 H4 EMA crossover 1:3 (+0.23R, then +0.18R in 3 of 3 years); NATURALGAS
  daily BOS-with-trend 1:2 (+0.27R, then +0.25R); GBPUSD H4 RSI reversal 1:3
  (+0.25R, then +0.19R).
- The NATURALGAS EMA21 bounce has too few trades in 2018–22 (about 52) to qualify
  under these rules; it stays a paper-trading candidate only.

Conclusion: TradeLab's technical setups, on any of 11 markets, do not show an edge
that survives this test. This matches the literature (`research-papers.md`):
single-market technical rules rarely survive data-snooping corrections; the
documented edges are diversified trend following and carry.

## Round 7 protocol: diversified trend following (fixed before results, 2026-12-17)

The best-documented edge in the literature (time-series momentum, trend following),
run as a portfolio across all 11 instruments on daily bars built from hourly data.

- **Signal variants (3, all long/short):**
  - `tsmom12`: sign of the 252-day return.
  - `tsmom_multi`: average of the signs of the 21-, 63- and 252-day returns
    (values -1, -1/3, +1/3, +1).
  - `ema50_200`: +1 if EMA50 > EMA200, else -1.
- **Sizing (volatility targeting):** each instrument's position = signal × (10% /
  number of instruments^0.5) / its annualized 60-day volatility, capped at 3× its
  notional-to-equity; aims at about 10% portfolio volatility. Positions rebalanced
  weekly (every 5 trading days); signals use only closes up to the rebalance day.
- **Costs:** half the spread on every change in position (in price units, per
  instrument, as in round 6), plus overnight funding 0.02% of held notional per
  day (NATURALGAS 0.011%).
- **Periods:** 2019–2025 (2018 is warm-up for the 252-day signal) and 2026 scored
  once.
- **Pass (per variant):** net Sharpe ≥ 0.4 on 2019–2025, maximum drawdown ≤ 25%,
  positive in ≥ 4 of 7 years, and positive net return in 2026.
- **Caveat:** commodity CFD prices include Capital.com's daily futures-roll price
  adjustment, which is offset by cash in a real account. Commodity contributions
  are provisional until the roll check is done.

## Round 8 protocol: MFE regression (fixed before results, 2026-12-17)

Question: can a model that predicts how far a setup will run (maximum favourable
excursion, MFE) improve on fixed exits?

- **Candidates:** all TradeLab events on H4 and daily bars for the 11 instruments,
  one model per timeframe, pooled across instruments (MFE in ATR is comparable).
- **Label:** MFE in ATR before the price touches a 1 ATR stop, within 48 (H4) or
  30 (D) bars.
- **Model:** histogram gradient-boosting regressor on the round-1 features plus
  the instrument. Walk-forward: train on years < Y-1, validate on Y-1, test Y, for
  Y = 2021..2025; 2026 scored once.
- **Rule:** take a candidate if predicted MFE ≥ q (q chosen on the validation year
  from the 50th, 60th, 70th, 80th and 90th percentiles of predictions); target =
  the largest of 1, 1.5, 2, 2.5, 3 or 4 ATR that is ≤ 0.8 × predicted MFE; stop
  1 ATR. One position at a time per instrument. Same costs as round 6.
- **Baseline:** every candidate with a fixed 1 ATR stop / 2 ATR target.
- **Pass:** pooled net ≥ +0.10R per trade on 2021–25, better than the baseline,
  positive in ≥ 4 of 5 years, and positive on 2026.

## Results, round 7 (trend following), 2026-12-17: fails as registered, because of funding

As registered (funding 0.02%/day): all three variants lose (-7% to -14% a year,
max drawdown 47–70%). Breaking the result down (2019–2025):

| Variant | Price only | + spread | + funding 0.01%/day | + funding 0.02%/day |
|---|---|---|---|---|
| `tsmom12` | **+11.3%/yr, Sharpe 0.78** | +10.9%, 0.76 | +1.1%, 0.15 | -7.5%, -0.44 |
| `tsmom_multi` | +6.2%, 0.54 | +5.6%, 0.49 | -0.9%, 0.00 | -6.8%, -0.49 |
| `ema50_200` | +3.8%, 0.32 | +3.6%, 0.31 | -5.5%, -0.30 | -13.6%, -0.89 |

- **The trend edge is there in prices**, in line with the literature: Sharpe 0.78
  for the 12-month signal before costs. Price-only contributions (multi-horizon):
  gold +17.5%, US100 +11.6%, US500 +11.2%, natural gas +10.2%, USDJPY +6.2%;
  AUDUSD, EURUSD, copper and GBPUSD slightly negative.
- **Spread barely matters** (weekly rebalancing).
- **Overnight funding decides everything.** Holding CFDs for weeks or months at
  0.01–0.02% of notional per day (about 4–7% a year) consumes the whole edge.
  Trend following is normally run with futures, where no broker financing fee is
  charged on top.
- Commodity contributions are provisional until the futures-roll check.
- Decision input needed: Capital.com's actual overnight funding per instrument and
  direction (long and short), which can be lower, or a credit, for some.

## Results, round 8 (MFE regression), 2026-12-17: fails

| Timeframe | Model, 2021–25 | Years + | Baseline 1:2, 2021–25 | 2026 model | Prediction vs actual MFE (correlation) |
|---|---|---|---|---|---|
| Daily (20,174 candidates) | -0.041R on 760 trades | 1/5 | -0.096R on 2,235 | -0.277R | -0.04 to 0.08 |
| H4 (128,029 candidates) | -0.070R on 4,767 trades | 0/5 | -0.083R on 13,541 | +0.014R | 0.00 to 0.04 |

The model cannot predict how far a setup will run: predicted and actual MFE are
uncorrelated in every year. Being more selective cut losses slightly versus taking
everything, but never reached a profit.

## Summary after eight rounds (2026-12-17)

| Approach | Verdict |
|---|---|
| TradeLab's ML filters (replayed on 2026) | No edge |
| New ML filters, H1/H4/D, 3 instruments (rounds 1–3) | No edge |
| Gemini, base, SFT and RL-tuned | No edge on 2026 |
| Wider stops, managed exits (rounds 4–5) | No improvement |
| 13 technical strategies × 11 instruments (round 6) | No edge |
| MFE regression (round 8) | No edge |
| **NATURALGAS daily EMA21 bounce, 1 ATR / 3 ATR, fixed exit** | **Candidate**: +0.35R per trade, ~11 trades a year, 8 of 9 years positive (one position at a time) |
| **Diversified trend following, 11 instruments** | **Edge on price** (Sharpe 0.78), but CFD overnight funding eats it; depends on real funding rates |

### Round 7 re-run with Capital.com's real funding (2026-12-17)

Funding per instrument and direction from Capital.com's instrument pages
(copper still the 0.02% placeholder); GBPUSD spread corrected to 1.4 pips.
These are today's rates applied to the whole history, an approximation (rates were
lower in 2019–2021). 2026 was already seen in the first run, so it's no longer a
clean holdout for this strategy.

| Variant | Return/yr 2019–25 | Sharpe | Max drawdown | Years + | 2026 |
|---|---|---|---|---|---|
| `tsmom12` | +3.0% | 0.27 | -31% | 4/7 | -15.9% |
| `tsmom_multi` | +0.3% | 0.09 | -31% | 3/7 | +1.5% |
| `ema50_200` | -4.0% | -0.20 | -48% | 3/7 | -9.0% |

**Fails on Capital.com CFDs.** The price edge (Sharpe 0.78) is mostly consumed by
funding on long positions in indices and metals (0.016–0.023% a day, about 6–8% a
year of notional) during their bull markets. Trend following remains viable in
principle with exchange-traded futures, outside Capital.com.

## Exploratory: trend following with CME micro futures (Tradovate), 2026-12-17

Not pre-registered (variant chosen after round 7; 2026 already seen). Whole
contracts, commissions about $1 per side, one tick slippage per side, roll costs,
carry estimated as the midpoint of Capital.com's long/short funding (removes the
broker markup). Prices are the Capital.com series, so index and metal futures
carry is approximated.

Without currency futures (MES, MNQ, MGC, MCL, MHG), 2019–2025:

| Account | Vol target | Markets held | Return/yr | Sharpe | Max DD | 2026 |
|---|---|---|---|---|---|---|
| $10k | 10% / 20% | 0 / 0.6 | — / -1.0% | — / 0.00 | — / -33% | — / -31% |
| $25k | 10% / 20% | 1.8 / 4.0 | +2.4% / +11.5% | 0.26 / 0.54 | -33% / -37% | -9% / -25% |
| $50k | 10% / 20% | 4.1 / 4.9 | +7.4% / +8.9% | 0.60 / 0.45 | -19% / -42% | -13% / -19% |

With currency micros (M6E, M6B, M6A) added: $50k at 10%: +7.9%/yr, Sharpe 0.60,
max DD -20%, 6 of 7 years positive, 2026 -19%.

Reading: below about $25k the portfolio can hardly hold positions; at $50k it
resembles published trend-following results (Sharpe about 0.6, drawdowns about
20%), but every configuration lost in 2026. Needs real futures prices before any
money; best run first as a free paper portfolio.

## Round 9 protocol: cost-aware trend following on CFDs (fixed before results, 2026-12-17)

Idea: funding is a cost per unit of notional, so its drag on a trend position is
funding ÷ volatility ("drag": the Sharpe lost by holding that position for a
year). It differs by market and direction (Capital.com rates, 2026-12-17): about
0.07–0.09 for natural gas and oil, below zero for several shorts and for long
USDJPY, 0.35–0.44 for long US500, EURUSD, gold and US100. Trend positions earn
about 0.2–0.4 Sharpe per market before costs, so expensive directions should be
avoided or reduced. This uses only costs known in advance, not past performance.

- Drag is computed at each rebalance: the direction's yearly funding ÷ that
  market's 60-day annualized volatility (causal).
- Variants (3):
  - `tsmom12_filter`: 12-month trend sign; hold only if drag ≤ 0.20, else flat.
  - `tsmom12_haircut`: 12-month trend sign × max(0, 1 − drag / 0.40), capped at 1.
  - `multi_filter`: multi-horizon signal (21/63/252 days) with the 0.20 filter.
- Same universe (11), sizing (10% / √11 per market), weekly rebalance, spreads and
  real funding as the round 7 re-run (copper still 0.02% placeholder).
- Pass: net Sharpe ≥ 0.4, max drawdown ≤ 25%, positive in ≥ 4 of 7 years
  (2019–2025). 2026 is reported but was seen in round 7, so it is not a clean
  holdout; the proof for any pass is paper trading.
- Caveats: today's funding rates applied to all years; commodity prices include
  Capital.com's futures-roll adjustment (roll check pending, and it matters more
  here because natural gas and oil are the cheap markets).

## Results, round 9 (cost-aware trend on CFDs), 2026-12-17: fails

| Variant | Return/yr 2019–25 | Sharpe | Max DD | Years + |
|---|---|---|---|---|
| `tsmom12_filter` | +1.4% | 0.19 | -28% | 4/7 |
| `tsmom12_haircut` | +0.5% | 0.10 | -28% | 3/7 |
| `multi_filter` | -0.5% | -0.02 | -24% | 3/7 |

Why: in 2019–2025 the trend profits came mainly from **long gold and long equity
index trends**, the positions CFD funding taxes most (drag 0.35–0.44). Avoiding
them avoids the cost but also the profit; gold went from +13.5% to -4.4% because
only the (losing) short side was kept. The cheap positions (natural gas, oil, FX)
don't carry enough trend edge on their own; USDJPY's gain is largely its funding
credit.

Conclusion: this is structural. Index and gold trend returns can't be captured
on CFDs without paying about 6–8% a year of notional. Ways around it are outside
CFDs: futures (needs about $50k with micros), or unleveraged ETFs held in cash at
a stock broker (no financing; long or cash only).

## Round 10 protocol: intraday momentum (fixed before results, 2026-12-17)

Evidence: Gao, Han, Li & Zhou (2018); Baltussen, Da, Lammers & Martens (2021): the
return from the previous close to shortly before today's close predicts the last
part of the session (see `research-cfd.md`). Trades open and close the same day,
before Capital.com's funding time, so no overnight funding is charged.

- Hourly bars, converted to New York time (handles daylight saving). Session
  "close" per instrument (hourly approximation of the futures close):
  US100, US500, EURUSD, GBPUSD, USDJPY, AUDUSD: 16:00 ET; OIL_CRUDE,
  NATURALGAS: 14:00 ET (pit close 14:30); GOLD, SILVER, COPPER: 13:00 ET (13:30).
- Signal: return from the previous day's close to the start of the last hour
  (close − 1h). Trade the last hour (close − 1h → close) in the signal's
  direction; flat otherwise.
- Variants (2): `all` (trade every day) and `strong` (trade only when |signal|
  exceeds its trailing 250-day median absolute signal, causal).
- Costs: one full spread per round trip (round 6 spreads; GBPUSD 1.4 pips).
- Per instrument and pooled (equal weight per instrument per day):
  mean net return per trade in basis points, t-stat, hit rate, years positive.
- Pass (per instrument or pooled): 2018–2025 net t-stat ≥ 2.5 and positive in ≥ 5
  of 8 years; then positive on 2026 (scored once). 22 instrument rows plus 2
  pooled rows are reported.

## Round 11 protocol: natural gas on EIA storage days (fixed before results)

- 15-minute NATURALGAS candles (2018–2026), New York time.
- Report days: Thursdays (the usual 10:30 ET release; holiday shifts ignored, a
  known source of noise).
- Signal: return from 10:30 to 11:00 ET. Trade 11:00 → 14:30 ET in the signal's
  direction (`momentum`); the fade is its mirror image, so one test covers both.
- Control: the same rule on non-report weekdays (Mon–Wed, Fri) to see whether the
  effect is specific to report days.
- Cost: spread 0.005 per round trip.
- Pass: 2018–2025 net t-stat ≥ 2.0 (one hypothesis), positive in ≥ 5 of 8 years,
  and stronger than the control; then positive on 2026 (scored once).

## Results, rounds 10 and 11 (2026-12-17): nothing passed

**Intraday momentum (hourly approximation, last hour of the session):**
- The effect shows up **before costs only in the US indices**: US100 +3.2 bps per
  day, US500 +2.1 bps, in line with the literature's sign but smaller (the papers
  trade the last 30 minutes).
- After spread: US100 +1.7 bps (t 1.5, 4 of 8 years positive), US500 +1.1 bps
  (t 1.1, 5 of 8). Below the bar (t ≥ 2.5); both negative in 2026 (about -2.4 bps).
- Every other instrument is negative after spread. For silver and copper the
  spread (about 11 bps) is larger than the typical last-hour move.
- Pooled: -6.0 bps per day (t -19), dominated by commodity spreads.

**Natural gas on EIA storage Thursdays (15-minute):** -4.8 bps per trade (t -0.5,
2 of 8 years positive). Not better than the control days (-15.1 bps). No
continuation or fade edge after the 10:30 release in this form.

Open thread (not a pass): the US-index intraday effect is positive before costs.
A faithful test of the published version (signal at 15:30 ET, trade the last 30
minutes) needs 5- or 15-minute US100/US500 data from the Capital.com API.

## Round 12 protocol: intraday momentum, published version (fixed before results, 2026-12-17)

Data: Capital.com 15-minute candles (mid prices), US100 and US500, available from
2024-01-01 (the API returns nothing earlier).

- New York time. Signal: return from the previous day's 16:00 ET close (close of
  the 15:45 bar) to 15:30 ET (open of the 15:30 bar). Trade 15:30 → 16:00 ET (the
  15:30 and 15:45 bars) in the signal's direction, as in Gao et al. and
  Baltussen et al.
- Cost: one spread per round trip (US100 1.8, US500 0.4 points). Closed before
  Capital.com's funding time, so no funding.
- Pass (per instrument): 2024–2025 net t-stat ≥ 2.0 and both years positive; then
  positive net in 2026 (partly seen through round 10's hourly version, so a
  secondary check).
- Also reported, not used to decide: the same with 5-minute data if available,
  and a "strong signal" variant as in round 10.

## Results, round 12 (published intraday momentum, 15-minute), 2026-12-17: fails

Timestamps validated (9:30 ET is the most volatile 15-minute slot, as expected).

| Instrument | Period | Days | Before spread | After spread | t | By year |
|---|---|---|---|---|---|---|
| US100 | 2024–25 | 514 | -2.6 bps | -3.5 bps | -2.8 | 2024 -3.0, 2025 -4.0 |
| US100 | 2026 | 248 | -1.3 | -1.9 | -1.2 | |
| US500 | 2024–25 | 510 | -1.8 | -2.5 | -2.4 | 2024 -2.6, 2025 -2.3 |
| US500 | 2026 | 248 | -2.6 | -3.2 | -2.7 | |

The "strong signal" variant is also negative. In 2024–2026 the last 30 minutes
on US indices tended to **reverse** the day's move rather than continue it.
The hourly test (round 10) found a small positive effect over 2018–2025, so the
effect has faded or flipped in recent years. Not a strategy.

## Round 13 protocol: open and close of the New York session (fixed before results, 2026-12-17)

Data: Capital.com 15-minute candles, US100 and US500, 2024–2026. New York time.

| Rule | Signal | Trade |
|---|---|---|
| `gap15` | sign of the overnight gap (16:00 close → 9:30 open) | 9:30 → 9:45 |
| `orb15` | sign of the first 15-minute candle (9:30–9:45) | enter at the 9:45 open; stop at the other end of the first candle; exit at the stop or at 16:00 |
| `last15` | sign of the day's move (9:30 open → 15:45 open) | 15:45 → 16:00 |

Each rule in two directions, `with` (follow the signal) and `fade` (opposite):
6 rules × 2 instruments = 12 tests.

- Costs: spread per round trip, **doubled** for trades entered at 9:30 or 9:45
  (spreads widen at the open): US100 3.6 / 1.8, US500 0.8 / 0.4 points.
- Pass (per test): 2024–2025 net t-stat ≥ 2.5 (strict, for 12 tests), positive
  in both years, then positive net in 2026 (not seen for these windows).

## Results, round 13 (NY open and close), 2026-12-17: nothing passed

12 tests, `ml/data/walkforward/round13_results.csv`.

- `gap15` (first 15 minutes, with or against the overnight gap): -1.2 to -2.0 bps
  net per day on both indices. Gross ≈ 0.
- `last15` (last 15 minutes, with or against the day): -1.7 to +0.3 bps; the fade
  is slightly positive in 2025 and 2026 but not significant (t ≤ 0.4).
- `orb15` (opening-range breakout, stop at the other end of the first candle,
  exit at 16:00):
  - **US100, with the first candle: +6.4 bps net per day (2024 +4.1, 2025 +8.8,
    t 1.86), but -4.8 bps in 2026.** Fails the t ≥ 2.5 and 2026 checks.
  - US500: about -1.4 bps either way.

The US100 opening-range breakout is the only open-related result with a positive
sign in more than one year, in line with Zarattini & Aziz, who used 5-minute
candles. Not a pass.

## Round 14 protocol: 5-minute opening-range breakout, published version (fixed before results, 2026-12-17)

Following Zarattini & Aziz (opening-range breakout on Nasdaq ETFs/stocks).
Data: Capital.com 5-minute candles, US100 and US500, 2024-01 to 2026-12.

- First candle 9:30–9:35 ET. Direction = sign(close − open); skip if equal.
- Enter at the open of the 9:35 candle in that direction.
- Stop at the other end of the first candle (its low for longs, high for
  shorts); R = distance from entry to stop. Skip if the entry is already beyond
  the stop.
- Exit at the stop, at a 10R target, or at the close of the 15:55 candle
  (16:00 ET), whichever comes first. Within a candle the stop is checked first;
  a gap through the stop fills at the candle's open.
- Cost: twice the normal spread per round trip (spreads widen at the open):
  US100 3.6 points, US500 0.8 points. No funding (closed the same day).
- Measured in R per trade (each trade risks 1R) and in basis points.
- Pass (per instrument): 2024–2025 net t-stat ≥ 2.0 (one published hypothesis,
  two instruments), positive in both years, then positive net in 2026.

## Results, round 14 (5-minute opening-range breakout), 2026-12-17: fails

| Instrument | Period | Trades | Net per trade | t | Win | By year (R) |
|---|---|---|---|---|---|---|
| US100 | 2024–25 | 514 | +0.027R (+0.6 bps) | 0.24 | 24% | 2024 -0.045, 2025 +0.099 |
| US100 | 2026 | 249 | -0.054R | -0.41 | 27% | |
| US500 | 2024–25 | 512 | -0.208R (-1.7 bps) | -1.97 | 18% | 2024 -0.261, 2025 -0.156 |
| US500 | 2026 | 249 | +0.026R | 0.16 | 22% | |

The published opening-range breakout does not show an edge on Capital.com's
US100/US500 CFDs in 2024–2026. The 5-minute opening range is narrow (about 10–20
bps), so the doubled opening spread costs about 0.1R per trade, and the
gross result is near zero anyway.

## Where the search stands (14 rounds, 2026-12-17)

Every family of retail strategy we could test on this data has failed the
pre-registered tests: ML and LLM filters, exit management, 13 technical setups
on 11 markets, trend following (CFD, cost-aware, micro futures), the 1-minute
monitor, intraday momentum (hourly, 15-minute), natural gas on report days, and
New York open/close rules including the published opening-range breakout. The
only survivor is the NATURALGAS daily EMA21 bounce (about 11 trades a year).

## Round 15 protocol: NATURALGAS EMA21 bounce across timeframes (fixed before results, 2026-12-17)

Same rule as the daily candidate; only the timeframe changes.

- Timeframes: 5m, 15m, 30m, 1h, 4h, 8h, daily. Bars built in UTC buckets from
  the finest data available: 5-minute (Capital.com API, 2024–2026) for 5m;
  15-minute (2018–2026) for 15m and 30m; hourly (2018–2026) for 1h, 4h, 8h, daily.
- Signal: TradeLab's EMA21_BOUNCE detector on that timeframe's bars.
- Trade: enter at the first open after the signal bar closes; stop 1 ATR, target
  3 ATR (ATR of that timeframe); maximum hold 30 bars of that timeframe; stop first
  on same-bar ties; walked on the finer data; one position at a time.
- Costs: spread 0.005 per trade; funding 0.011% of notional per day held.
- Pass (per timeframe): net ≥ +0.10R per trade and t ≥ 2.0 before 2026, positive
  in at least 75% of full years (6 of 8; 2 of 2 for 5m), then positive in 2026.
  The daily row reproduces the known candidate (a consistency check, not a new
  test).

## Results, round 15 (NATURALGAS EMA21 bounce across timeframes), 2026-12-17

(A filter bug, which excluded every EMA bounce, was found and fixed before any
result was read.)

| TF | Trades/yr | Gross | Cost | Net per trade | t | Years + | 2026 |
|---|---|---|---|---|---|---|---|
| 5m | 3,820 | +0.108R | 1.045R | -0.937R | -43.9 | 0/2 | -0.882R |
| 15m | 1,295 | +0.084R | 0.573R | -0.489R | -28.7 | 0/8 | -0.535R |
| 30m | 566 | +0.103R | 0.369R | -0.266R | -10.3 | 1/8 | -0.286R |
| 1h | 302 | +0.120R | 0.247R | -0.127R | -3.5 | 2/8 | -0.014R |
| 4h | 71 | -0.022R | 0.130R | -0.152R | -2.1 | 1/8 | -0.226R |
| 8h | 38 | -0.028R | 0.091R | -0.119R | -1.2 | 2/8 | -0.261R |
| D | 11 | +0.309R | 0.069R | **+0.241R** | 1.22 | 7/8 | +0.740R (11) |

- On short timeframes the bounce has a small edge before costs (about +0.1R), but
  the spread is a large share of 1 ATR: on 5-minute bars natural gas's ATR is
  about 0.19% of price, roughly the size of the 0.005 spread, so costs are about
  1R per trade.
- 4h and 8h have no edge even before costs.
- Daily is the only timeframe where the edge clears costs, but with 88 trades
  in 2018–2025 its t-stat is 1.22: consistent (7 of 8 years, and 2026 +0.74R on
  11 trades) yet statistically thin. Formally it fails the t ≥ 2.0 bar of this
  round.

## Round 16 protocol: trendline breaks, support/resistance bounces, and break of structure again (fixed before results, 2026-12-18)

The user's two ideas, in both meanings of "trend break". Same data, costs, simulation,
exits and selection as round 6 (`scripts/strategy_scan.py`), so results compare directly.

- **Swings:** 5-bar fractal highs and lows (2 bars each side), usable only from 2 bars
  after the pivot (no look-ahead).
- **Trendline break (reversal), `TL_BREAK`:** the last 3 confirmed swing highs within
  120 bars, each lower than the one before; line through the first and third; the
  middle one within 0.2 ATR of the line; first to third at least 15 bars apart. Long
  when a bar closes more than 0.25 ATR above the line, the first such close after the
  third pivot (one signal per line). Mirror (rising swing lows, close below) for shorts.
- **Trendline retest, `TL_RETEST`:** after a `TL_BREAK`, within 10 bars, a bar trades
  back within 0.25 ATR of the line and closes beyond it in the break direction.
- **Support/resistance bounce, `SR2` and `SR3`:** levels are clusters of confirmed
  swing lows (support) or highs (resistance) in the last 120 bars within 0.25 ATR of
  each other; `SR2` needs 2 or more touches, `SR3` 3 or more; level = their mean.
  Long when the previous close is above support, the bar's low comes within 0.25 ATR
  of the level (and not more than 0.5 ATR below it), and it closes above the level in
  the upper half of its range. Mirror at resistance. One signal per level per 5 bars.
- **Break of structure with the trend (continuation):** round 6's `BOS_TREND`,
  `BOS_RETEST` and `BOS_SWING`, rerun unchanged for a side-by-side view (round 6 had
  NATURALGAS daily `BOS_TREND` 1:2 at +0.27R / +0.25R, below the bar).
- **Exits:** ATR exits (stop 1 ATR / 2R, 1 ATR / 3R, 2 ATR / 2R) for every strategy, and
  a structural stop (`_SW` versions: beyond the last opposite swing for trendline
  signals, beyond the level for S/R, 0.1 ATR buffer, only if 0.5 to 3 ATR away) with
  targets 2R and 3R.
- **Markets and timeframes:** the 11 instruments, H4 and D, 2018 to 2026.
- **Selection:** unchanged from round 6 (discovery 2018-22: at least +0.10R per trade,
  t at least 2.5, 60+ trades, 4 of 5 years positive; confirmation 2023-25: above
  +0.05R, 2 of 3 years positive; finalists scored once on 2026). About 600
  configurations, so a few lucky discovery passes are expected.

## Results, round 16 (trendlines, S/R bounces, break of structure), 2026-12-18: nothing passed

616 configurations; `ml/data/walkforward/round16_results.csv` has every row
(`scripts/structure_scan.py`).

- **No discovery passes.** The best t-stat was 1.91 (US500 H4 `SR3` 1:3, +0.27R on
  173 trades in 2018-22), which reversed to -0.09R in 2023-25 and -0.45R in 2026.
  With no edge, chance alone would give several configurations above t 2.
- **Support/resistance bounces are a clear no:** hundreds of trades per market,
  -0.11R to -0.26R per trade on average after costs, in both periods.
- **Break of structure with the trend is a clear no.** The one hypothesis from round 6,
  NATURALGAS daily `BOS_TREND` 1:2 (+0.27R in 2018-22, +0.25R in 2023-25), lost
  -0.59R per trade on 13 trades in 2026: it does not survive unseen data.
- **Trendline breaks are inconclusive, not negative.** The rule (three aligned swings
  within 0.2 ATR) fired rarely: a median of 8 trades in 2018-25 per market on daily
  bars and 39 on H4, too few to judge. A broader trendline definition would have to be
  a new, pre-registered round.

## Round 17 protocol: shadow AI trader, forward test on live prices (fixed before any decision, 2026-12-18)

The user's question: can an AI that reads the chart and context like a discretionary
trader, at a chosen hour, enter and take quick profits on its own? Two trades that
went well in chat are not evidence; this tests it forward, where the model cannot
know the outcome, with no money at risk.

- **Agent:** Gemini 3.5 Flash on Vertex AI, temperature default, one call per market
  per run. Context: live bid/offer and spread; 15-minute, hourly, 4-hour and daily
  candles; EMA 9/21/50, RSI, ATR (hourly and daily); last swing high/low; the user's
  open positions there; for NATURALGAS the EIA storage report and weather demand;
  high-impact releases in the next 24 h for the market's currencies; up to 6 news
  headlines screened by Model Armor (marked untrusted). Output: BUY, SELL or NONE,
  stop and target prices, maximum hold (15 to 240 minutes), confidence, reasoning.
- **Schedule:** weekdays 08:45, 11:00 and 13:30 Mexico City time.
- **Markets:** NATURALGAS, OIL_CRUDE, GOLD, US100, EURUSD. At most one open agent trade
  per market; a market that is not tradeable is skipped.
- **Simulated execution:** entry at the live offer (BUY) or bid (SELL) when the decision
  returns; tracked every minute with 1-minute candles (mid ± current half-spread),
  stop checked before target within a minute, closed at the live price when the
  maximum hold ends. Overnight funding is charged if a trade crosses 22:00 UTC.
  Result in R = profit per unit / initial stop distance (spread included).
- **Control:** every agent trade gets a twin at the same moment with a random direction
  and the same stop and target distances. Agent minus control isolates the reasoning
  from the stop/target structure.
- **Pass rule (all must hold, judged once at 100 agent trades):** mean at least +0.10R
  per trade after costs; at least 55% of the agent's per-market means positive or a
  positive total in at least 3 of 5 markets; and a bootstrap probability of at least
  90% that the agent's mean beats the control's. Otherwise it fails; no re-tuning of the
  prompt on the same trades. A fail is reported as plainly as a pass.
- **Cost guard:** measured per decision from the API's token counts; stopped if it
  would exceed MX$600 a month.

### Round 17 log
- 2026-12-18: built and deployed (`internal/shadow`); Cloud Scheduler jobs
  `tradingbud-shadow-0845`, `-1100`, `-1330` (weekdays, America/Mexico_City, no retries).
  A manual run at 23:46 UTC found every market closed for the weekend: nothing recorded,
  no model cost. The first scheduled run is Monday 2026-12-21 08:45 Mexico City time.
- Results: `shadow_scorecard` tool (owner); every decision with its reasoning is in the
  `shadow_trades` table.

## Round 18 protocol: AI trader backtest after the model's knowledge cutoff (fixed before results, 2026-12-18)

Same question as round 17, answered faster on history the model cannot know.

- **Model and instructions:** Gemini 3.5 Flash, the round 17 system prompt unchanged.
  Reported knowledge cutoff: January 2025.
- **Decisions:** every weekday from 2025-02-03 to 2026-12-11 at 17:00 UTC (11:00 Mexico
  City), for NATURALGAS, OIL_CRUDE, GOLD, US100 and EURUSD, when an hourly bar opens at
  that time. About 2,400 decisions.
- **Context at each moment (only data available then):** the last 30 daily and 30
  4-hour bars and 72 hourly bars (built from hourly mid candles), the last 32 15-minute
  bars, EMA 9/21/50, RSI14, ATR14 and last swings per timeframe, bid/offer from the
  research spread; for NATURALGAS the latest EIA storage report released before that
  moment. No news, calendar or weather forecasts (not available point-in-time); the
  prompt says they are unavailable.
- **Execution:** entry at the 17:00 open plus or minus half the spread; exits on
  15-minute bars (bid for longs, offer for shorts), stop first when a bar touches
  both, closed at the bar close when the maximum hold ends; overnight funding when
  crossing 22:00 UTC. Same random-direction twin as round 17.
- **Pilot:** the first 50 decisions (random sample, seed 18) run online to measure
  cost per decision; the rest run in Vertex AI batch mode at half price. Stop if the
  projected total would exceed the remaining Google Cloud credit.
- **Pass rule:** the round 17 rule on all decisions: mean at least +0.10R per trade
  after costs, positive in at least 3 of 5 markets, and at least 90% bootstrap
  probability of beating the random control. Also reported per year (2025, 2026).

## Results, round 18 (AI trader backtest, Feb 2025 to Dec 2026), 2026-12-19: fails

2,187 decisions (5 markets, weekdays 11:00 Mexico City), all valid. Run online at full
price because Vertex AI batch does not support Gemini 3.5 Flash in us-central1 and the
org policy blocks the global location: model cost US$61.20 (pilot US$1.40 + US$59.80),
from the Google Cloud credit. Script `ml/scripts/llm_backtest.py`; data in
`ml/data/llm_backtest/`.

| | Trades | Mean R | Win | Total |
|---|---|---|---|---|
| **Gemini** | 1,663 (76% of decisions) | **-0.079** | 43.6% | -130.8R |
| Random-direction twin | 1,663 | -0.056 | | |

- **Gemini is worse than a coin flip with the same stops and targets** (-0.023R per trade;
  probability it is better: 0.20). The pass rule needed +0.10R and 0.90.
- Negative in every market (EURUSD -0.05, GOLD -0.07, US100 -0.03, NATURALGAS -0.12,
  OIL_CRUDE -0.12) and in both years (2025 -0.074, 2026 -0.084).
- It traded 76% of the time despite being told most moments have no edge; 59% of trades
  ended at the time limit, 31% at the stop, 10% at the target (median hold 2 hours).
- Its confidence carried no information (0.6-0.7 on 94% of trades); buys and sells both lost.
- Limits: chart and storage only (no news, calendar or weather forecasts), one decision
  time a day. Round 17 (live, with news) remains the test of the full-context version.

**Reading:** an LLM reading charts like a discretionary trader, with quick targets, loses
to the spread and does no better than random direction. This matches rounds 1-16: short
holds on Capital.com CFDs are dominated by costs, and the model adds no directional edge.
