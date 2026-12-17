# Research: CFD strategies, trade management, bots (web research, 2026-12-17)

Compiled from web searches (abstracts and summaries). Verify before relying on a
single number.

## Core finding: exits cannot create an edge on their own

- Kaminski & Lo, "When do stop-loss rules stop losses?", J. Financial Markets
  (2014), https://dspace.mit.edu/handle/1721.1/114876: under a random walk,
  stop-loss rules always lower expected return. With momentum they can help;
  with mean reversion they hurt.
- Lo & Remorov, "Stop-loss strategies with serial correlation, regime switching,
  and transaction costs", J. Financial Markets (2017),
  https://dspace.mit.edu/handle/1721.1/107017: tight stops underperform because
  of costs unless serial correlation is high. A stop executed a day late beat an
  immediate one because prices revert after the trigger. This warns directly
  against a -0.5R emergency stop and a profit lock at +0.2R.
- Han, Zhou & Zhu, "Taming Momentum Crashes" (stock momentum, 1926–2013): a stop
  on top of an entry that already rides momentum doubled the Sharpe ratio.
- Clare, Seaton, Smith & Thomas, J. Asset Management (2013): short-term signals
  and stops on the S&P 500 lost to overtrading.
- Osler, "Stop-loss orders and price cascades in currency markets", NY Fed
  https://www.newyorkfed.org/research/staff_reports/sr150: stops cluster beyond
  round numbers and trigger short runs; take-profits push prices back.

Consistent with our own test on TradeLab's live entries: the monitor did worse
than a plain fixed bracket on the same entries (`model-selection.md`).

## Intraday behaviour with evidence

- **Market intraday momentum**: Gao, Han, Li & Zhou, JFE (2018),
  https://www3.nd.edu/~zda/intramom.pdf: the first half-hour return predicts the
  last half-hour (SPY, 1993–2013). Baltussen, Da, Lammers & Martens, JFE (2021),
  https://pure.eur.nl/en/publications/hedging-demand-and-market-intraday-momentum/:
  the same in more than 60 futures across equities, bonds, commodities and FX
  (1974–2020), Sharpe 0.87–1.73 per asset class; attributed to gamma hedging by
  options and leveraged-ETF market makers. Trades close the same day, so there is
  no overnight funding.
- **Crude oil on EIA report days**: Wen, Indriawan, Lien & Xu, Energy Journal
  (2023), https://ideas.repec.org/a/sae/enejou/v44y2023i5p149-172.html: the half
  hour after the 10:30 ET release predicts the session's last half hour.
- **Natural gas storage reports**: a 1% storage surprise moves price about 1%;
  some studies find fast reversal, so drift versus fade is unsettled.
- **Intraday breakout with a VWAP trailing stop** (Zarattini, Aziz & Barbon,
  Swiss Finance Institute RP 24-97, 2024,
  https://ideas.repec.org/p/chf/rpseri/rp2497.html): 19.6% a year, Sharpe 1.33
  after costs on SPY 2007–2024. A trailing stop working because the entry rides
  intraday momentum; a single, partly practitioner paper.
- **Overnight drift** (NY Fed): has averaged about zero since 2021. Drop it.
- **Time-of-day volatility** (Andersen & Bollerslev, 1997): scale stops to the
  volatility of that hour.

## Bots, signals, copy trading

- ESMA (2018): 74–89% of retail CFD accounts lose money.
- Apesteguia, Oechssler & Weidenholzer, "Copy Trading", Management Science
  (2020): copying leads to excessive risk-taking.
- No peer-reviewed evidence found that Myfxbook, Darwinex or MQL5 signal providers
  persist; no credible long public record of a retail CFD bot was found.

## Other retail CFD strategies

- FX carry: real premium with crash risk (Brunnermeier, Nagel & Pedersen, 2008);
  little likely survives Capital.com's swap markup.
- Intraday reversals in index futures (Grant, Wolf & Yu, 2005): documented;
  survival after costs unverified. RSI(2) dip-buying: folklore.
- News straddles and generic volatility breakouts: no credible evidence.

## LLMs for live trade management

- No paper evaluates LLMs for exit decisions. FINSABER
  (https://arxiv.org/abs/2505.07078): LLM edges fade; risk control weak in bear
  markets. LiveTradeBench (https://arxiv.org/abs/2511.03628): benchmark scores
  don't predict live trading. A 1-minute LLM monitor means about 1,440 calls per
  position per day with seconds of latency each; deterministic rules are cheaper,
  faster and testable.

## Testable hypotheses (strongest evidence first)

1. Intraday momentum on US100, US500, gold, crude and FX, closed the same day
   (no overnight funding).
2. Crude oil (Wednesday) and natural gas (Thursday) on EIA report days; natural
   gas has 15-minute data 2018–2026.
3. Intraday breakout with a VWAP trailing stop on US500/US100 (hourly bars may be
   too coarse).
4. Monitor rules on random entries, on real versus shuffled bars, to measure
   whether short-horizon momentum exists at all.
