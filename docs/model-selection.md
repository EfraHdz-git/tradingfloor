# Model selection: which TradeLab model TradingFloor starts from

Source: local copy of the TradeLab production database (backup of 2026-12-14),
and the model metadata in TradeLab `ml-service/models_metadata/`.

## Held-out test scores (from training, data up to 2025)

| Instrument | Model | AUC train | AUC validate | AUC test |
|---|---|---|---|---|
| US500 | QUINI | 0.687 | 0.710 | **0.693** |
| OIL_CRUDE | LOI | 0.683 | 0.687 | 0.660 |
| US100 | USOII | 0.727 | 0.679 | 0.658 |
| EURUSD | RUS | 0.700 | 0.669 | 0.643 |
| GBPUSD | LIBRA | 0.714 | 0.669 | 0.640 |
| NATURALGAS | GASBERT | 0.704 | 0.637 | 0.610 |
| SILVER | SILVIO | 0.826 | 0.608 | 0.609 |
| COPPER | COOP | 0.694 | 0.632 | 0.603 |
| GOLD | GOI | 0.692 | 0.642 | 0.593 |
| AUDUSD | DUS | 0.638 | 0.603 | 0.581 |
| USDJPY | YENI | 0.767 | 0.596 | 0.568 |

SILVER and USDJPY are overfit (large train/test gap).

## Live results (March to December 2026, closed trades)

| Model | Trades | Win rate | Profit factor | P&L (USD) |
|---|---|---|---|---|
| USOII (US100) | 88 | 70% | **2.59** | +1,670 |
| LOI (OIL_CRUDE) | 13 | 77% | 4.40 | +119 (too few trades) |
| H1_MFE_ML_v1 (NATURALGAS) | 251 | 52% | 1.47 | +2,962 |
| YENI (USDJPY) | 63 | 60% | 1.45 | +152 |
| QUINI (US500) | 78 | 67% | 1.39 | +1,104 |
| SILVIO (SILVER) | 53 | 58% | 1.12 | +115 |
| RUS (EURUSD) | 141 | 55% | 1.00 | -7 |
| DUS (AUDUSD) | 183 | 52% | 0.98 | -27 |
| GOI (GOLD) | 151 | 50% | 0.70 | -1,356 |
| LIBRA (GBPUSD) | 169 | 49% | 0.68 | -681 |
| GASBERT (NATURALGAS) | 11 | 18% | 0.01 | -1,207 |

Monthly P&L for the leaders:
- **USOII:** +756, +202, +785, -155, +26, +53. Positive in 5 of 6 active months.
- **QUINI:** -26, +1,467, -515, +60, +119. One month carries the result.
- **H1_MFE_ML_v1:** +3,822 in March, then -576, +343, +169, -779, -16. Its total comes from one month.

## Size-independent view (price move in ATRs)

Position sizes changed a lot (natural gas went from 4,000 in March to about 40 by
October), so the same trades were re-measured as price move ÷ ATR at entry:

| Model | Trades | Dollar profit factor | ATR profit factor | Avg per trade |
|---|---|---|---|---|
| USOII (US100) | 79 | 2.59 | 3.65 | +0.45 ATR |
| QUINI (US500) | 70 | 1.39 | 3.31 | +0.32 ATR |
| GOI (GOLD) | 128 | 0.70 | 1.44 | +0.10 ATR |
| H1_MFE_ML_v1 (NATURALGAS) | 251 | 1.47 | 1.09 | +0.03 ATR |

Natural gas MFE's dollar result is almost entirely one March trade at size 4,000
(+1,936). Per trade it is close to breakeven. Note: all trading pauses were for
infrastructure reasons, not performance.

Several models (AUDUSD, GOLD) are positive per trade in ATRs but negative in
dollars. Possible causes: costs, scale-in adding size to losing trades, or bad
recorded data (EURUSD and GBPUSD `entry_atr` values are clearly wrong). This must
be explained before TradingFloor decides whether to use scale-ins at all.

## Decision (2026-12-15)

**Start with US100 (USOII) and US500 (QUINI).** They are the only models that are
good on all three measures: unseen-data AUC, dollars and ATR. Gold is out for now.
Natural gas MFE joins only if it passes the 2026 replay. The LLM gets the MFE
prediction as a tool, not its own instrument.

## Evidence plan: what counts, and how much

| Source | Size | Use |
|---|---|---|
| **2026 replay** (unseen: models trained 2018–2025) | Every 2026 hourly bar, fixed 1R sizing, spread included | **Main evidence** for choosing the champion |
| Live trades, 2026 | ~40–55 independent decisions per model | Checks that the replay is honest: on live days it must reproduce the real entries and roughly the real results |
| Training test sets | ~5,000 events per model | Ranking quality (AUC) only; already in metadata |
| Stored backtests (`backtest_runs`) | 9 runs, all US100 **rule** strategies, none of the ML models; the 2018–2025 run overlaps the training period | **Not used for selection.** Kept as LLM context: on US100, every long rule strategy made money in 2025–26 and every short one lost (EMA21 rejection short -76.6k, EMA50 -56.2k, EMA9 -31.7k) |

## Caveats before committing

1. **Small samples.** 88 and 78 entries, but scale-ins mean only about 55 and 40
   independent decisions. The live record suggests a direction; it doesn't prove
   anything.
2. **P&L is in dollars and position sizes changed over time.** The comparison has to
   be redone in R (multiples of risk taken).
3. **No trades from June to September 2026.** The live record has a gap.
4. **Many trades closed at the broker:** 31 of 88 (USOII) and 35 of 78 (QUINI) exits
   are `external_closure_recovered`. TradingFloor's monitor must reconcile these
   properly, and the export has to establish what they really were.
5. **2026 is unseen data for these models** (trained through 2025). That gives a free,
   honest out-of-sample test: score every 2026 hourly bar with the model, simulate
   with the same exits, and compare with a fresh walk-forward retrain on Vertex AI.
   The winner of that test becomes the champion.

## 2026 replay results (2026-12-15)

`ml/scripts/replay_2026.py` runs TradeLab's production inference code unchanged
on every closed 2026 hourly bar (Jan 2 to Dec 11), with the production models and
one position at a time. R = stop distance, spread charged (US100 1.8 pts,
US500 0.6 pts, assumed), and when stop and target fall in the same bar the stop
counts first.

**Exit "label"** (the outcome the models were trained to predict):

| | Trades | Win | PF | Exp. per trade | Total |
|---|---|---|---|---|---|
| US100, no ML | 1,015 | 84% | 0.61 | -0.058R | -58.5R |
| US100, ML at 0.50 | 611 | 86% | 0.59 | -0.057R | -34.7R |
| US500, no ML | 1,035 | 61% | 0.85 | -0.023R | -24.2R |
| US500, ML at 0.55 | 499 | 68% | 0.86 | -0.023R | -11.7R |

The training label rewards touching +0.23 ATR (US100) before a 0.75% stop
(about 2 ATR). The models learned to predict that well (high win rate), but
those trades lose money: small wins, large losses.

**Exit "bracket"** (stop 1 ATR, target 1.5 ATR, 24 bars max):

| Threshold | US100 trades | US100 PF | US100 exp. | US500 trades | US500 PF | US500 exp. |
|---|---|---|---|---|---|---|
| no ML | 620 | 1.05 | +0.030R | 721 | 0.86 | -0.092R |
| 0.50 | 442 | 1.07 | +0.044R | 576 | 0.88 | -0.080R |
| 0.55 | 368 | 0.98 | -0.009R | 490 | 0.79 | -0.142R |
| 0.60 | 250 | 1.25 | +0.137R | 324 | 0.86 | -0.090R |
| 0.65 | 152 | 1.08 | +0.045R | 170 | 0.72 | -0.191R |

- **US500 fails:** negative at every threshold, in every quarter, in both directions.
- **US100 is marginal.** Results jump around between thresholds (0.55 negative,
  0.60 best, 0.65 weak), which looks like noise, not a dependable edge. Picking
  0.60 after seeing these results would be overfitting. At 0.60: Q1 +16.7R,
  Q2 +17.8R, Q3 -13.0R, Q4 +12.6R; longs +18.7R, shorts -7.6R.

## Why live and replay differ

Only about a third of the live entries match the replay. TradeLab's
`MarketDataService` saves the forming bar, and the prediction service reads the
newest 200 bars, so at hh:02 **the live model scored a candle about 2 minutes
old**, not the closed bar it was trained on. The stored candles were later
completed by the upsert, so the replay sees different bars than live did. The
live P&L therefore comes from a noisier version of the strategy plus TradeLab's
dynamic-stop exits, which this replay does not model (live R settings are only
on the server).

Data gaps: US100 has almost no hourly bars from June to August 2026, and US500
is thin in July and August.

## Conclusion

Neither model is a solid champion as-is. Retrain a new US100 model (US500 as a
second experiment) with:

1. **A profit-based label** that matches the real exit (for example +1.5 ATR
   before -1 ATR within 24 bars), or a target that is the R outcome itself.
2. **Closed candles only**, in training and in live.
3. Walk-forward validation on 2018–2025. 2026 has now been examined, so it can't
   serve as a clean final test anymore: final proof is forward paper trading.

The event-detection rules stay: on US100 they carry a small edge on their own
(PF 1.05 with no ML at all).

## Did TradeLab's 1-minute monitor make the money? (2026-12-17)

Test: TradeLab's 1,190 live entries (Mar–Dec 2026, all models), the monitor's
actual exits versus simple exits applied to the same entries, measured in hourly
ATR before spread. 591 trades closed at the broker ("recovered") had the exit
price stored as the entry price; their real results were rebuilt from recorded
P&L (currency factor per instrument from normal trades: about 17–18 for USD
instruments, 0.11 for USDJPY, as expected for MXN). 5 trades with corrupt exit
prices were dropped.

| Exit on the same entries | Mean per trade | Win rate |
|---|---|---|
| Monitor (actual) | -0.005 ATR | 32% |
| Hold 4 h | +0.037 | 53% |
| Hold 24 h | -0.103 | 49% |
| Fixed 1 ATR stop / 1.5 ATR target (hourly, stop first) | +0.113 | 45% |

- The monitor did **worse** than a plain fixed bracket on the same entries
  (-0.118 ATR per trade; probability it was better: about 0). It was better
  than holding 24 hours (+0.10 ATR, not statistically clear).
- Locking +0.13R as soon as a trade reached +0.23R, and the -0.5R emergency stop,
  cut winners short more than they saved losers.
- TradeLab's dollar profits came from position sizing (for example natural gas at
  4,000 units in March), not from an edge in management.
- Implication: an LLM monitor is not a promising source of edge either; trade
  management should stay simple and deterministic (broker-side stop and target).
