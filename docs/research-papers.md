# Research: what the literature says (web research, 2026-12-17)

Compiled from web searches of papers' abstracts and summary pages, not full
readings. Citations were found in that search; verify details before relying on
any single number.

## Bottom line for TradingFloor

Our results match the literature:
- ML filters on technical setups usually lose their edge after costs and out of
  sample.
- LLM backtests are contaminated by look-ahead unless tested after the model's
  knowledge cutoff.
- The best-replicated edges on our instruments are slow and diversified: trend
  following (time-series momentum) and carry, across many markets at once.
  Single-instrument pattern rules are not where the evidence is.

Our natural gas EMA21 result rests on about 11 trades a year after many
variants were tried. It is a candidate, not a finding, until it passes a deflated
Sharpe or probability-of-backtest-overfitting (PBO) check.

## 1. ML for return prediction

Well replicated:
- Gu, Kelly & Xiu (2020): trees and neural nets beat linear models through
  nonlinear interactions. The strongest signals are simple ones: momentum,
  liquidity, volatility.
- Avramov, Cheng & Metzker (2023): ML profits shrink sharply after realistic
  trading costs (high turnover, extreme positions).
- Hou, Xue & Zhang (2020): of 452 equity anomalies, 65% fail |t| > 1.96 and 82%
  fail a multiple-testing hurdle of 2.78.

Method (consensus):
- Harvey, Liu & Zhu (2016): a new factor needs t > 3.0, not 2.0.
- Bailey, Borwein, López de Prado & Zhu (2015): probability of backtest
  overfitting via combinatorially symmetric cross-validation.
- Bailey & López de Prado (2014): the deflated Sharpe ratio, which corrects for
  the number of trials and non-normal returns.
- Lesson: count every variant tried and deflate the winners against that count.

Labels and validation (López de Prado, *Advances in Financial Machine Learning*,
2018):
- Triple-barrier labels (target, stop, time-out) match how strategies trade.
- Meta-labeling: a model only decides whether, and how much, to take a primary
  rule's signal. That is our rules-plus-gate design.
- Purged and embargoed cross-validation for overlapping labels.

Weak spot: most ML evidence is on the cross-section of stocks (thousands of
names, monthly). There is little rigorous out-of-sample evidence for ML timing
of one futures or CFD market on hourly or daily bars.

## 2. Trend, intraday, carry and retail traders

Well replicated:
- Moskowitz, Ooi & Pedersen (2012): time-series momentum in all 58 liquid futures
  tested; returns persist for 1–12 months, then partly reverse.
- Hurst, Ooi & Pedersen (2017): trend following profitable back to 1880,
  positive in 8 of the 10 largest crises.
- Koijen, Moskowitz, Pedersen & Vrugt (2018): carry predicts returns across asset
  classes, including commodities and FX.

Counterpoint: Huang, Li, Wang & Zhou (2020) find weak predictability for
individual assets. Trend works as a diversified portfolio, not as a timing
signal on one market.

Limited or single-paper:
- Gao, Han, Li & Zhou (2018): the S&P 500's first half hour predicts its last
  half hour (1993–2013).
- Zarattini & Aziz: opening-range breakout on US "stocks in play"
  (practitioner working papers; single stocks, so not transferable to index
  CFDs).
- Lou, Polk & Skouras (2019): momentum profits accrue overnight (stocks).

Retail traders:
- Chague, De-Losso & Giovannetti: 97% of Brazilian futures day traders who kept
  going for more than 300 days lost money; no learning over time.
- Barber, Lee, Liu & Odean (2014): most Taiwanese day traders lose; a small
  minority is persistently skilled.
- ESMA (2018): 74–89% of retail CFD accounts lose money.

## 3. Technical analysis

- Sullivan, Timmermann & White (1999): the best of thousands of technical rules
  over about 100 years of the Dow loses its edge after correcting for data
  snooping, and fails in later data.
- Park & Irwin (2007): of 95 studies, 56 positive, but profits concentrate in FX
  and futures before the early 1990s, and most studies have snooping or cost
  problems.
- Neely, Weller & Ulrich (2009): FX moving-average profits were real in the
  1970s–80s and gone by the early 1990s.
- Lo, Mamaysky & Wang (2000): some chart patterns carry information, which is not
  the same as profit after costs.
- No rigorous snooping-corrected evidence was found for EMA bounces, break of
  structure or RSI reversals.

## 4. LLMs for trading

- Lopez-Lira & Tang: LLM headline scores predict next-day stock returns (one
  influential paper; subject to the look-ahead issue below).
- Look-ahead contamination is the main problem:
  - Gao, Jiang & Yan: LLM forecasting power is amplified where leakage is likely
    and disappears after the training cutoff.
  - Benhenda, "Look-Ahead-Bench" (2026): significant look-ahead bias in standard
    LLMs.
  - He, Lv, Manela & Wu: models trained only on text available at each date.
- FINSABER: over two decades and 100+ symbols, the advantages of LLM timing
  strategies reported earlier largely disappear.
- This is consistent with our Gemini result on 2026.

## 5. Commodities, gold, FX

- Theory of storage (Gorton, Hayashi & Rouwenhorst, 2013): commodity risk
  premia depend on inventories, visible in the futures basis.
- Basis-momentum (Boons & Porras Prado, 2019): momentum in the first minus the
  second contract beats basis and plain momentum.
- Natural gas (Prokopczuk, Wese Simen & Wichmann, 2021): over half of the annual
  natural gas futures return comes on EIA storage-report days. To check: how
  much of our EMA21 strategy's P&L falls on those days.
- Gold (Erb & Harvey, 2013): an unreliable hedge; weak, regime-dependent drivers.
- FX: carry and trend are the documented edges; simple technical rules have
  decayed.

## Ten most useful references

1. Bailey, Borwein, López de Prado, Zhu (2015), "The Probability of Backtest
   Overfitting". https://papers.ssrn.com/abstract=2326253
2. Bailey & López de Prado (2014), "The Deflated Sharpe Ratio".
   https://papers.ssrn.com/abstract=2460551
3. Harvey, Liu & Zhu (2016), "...and the Cross-Section of Expected Returns".
   https://www.nber.org/papers/w20592
4. Avramov, Cheng & Metzker (2023), "Machine Learning vs. Economic Restrictions".
   https://papers.ssrn.com/abstract=3450322
5. Gu, Kelly & Xiu (2020), "Empirical Asset Pricing via Machine Learning".
   https://www.nber.org/papers/w25398
6. Hurst, Ooi & Pedersen (2017), "A Century of Evidence on Trend-Following
   Investing".
   https://www.aqr.com/insights/research/journal-article/a-century-of-evidence-on-trend-following-investing
   With Moskowitz, Ooi & Pedersen (2012), "Time Series Momentum",
   https://papers.ssrn.com/abstract=2089463, and the critique by Huang, Li, Wang
   & Zhou (2020), https://profiles.wustl.edu/en/publications/time-series-momentum-is-it-there/
7. Koijen, Moskowitz, Pedersen & Vrugt (2018), "Carry".
   https://www.nber.org/papers/w19325
8. Sullivan, Timmermann & White (1999), "Data-Snooping, Technical Trading Rule
   Performance, and the Bootstrap". https://ideas.repec.org/p/fmg/fmgdps/dp303.html
   With Park & Irwin (2007),
   https://ideas.repec.org/a/bla/jecsur/v21y2007i4p786-826.html, and Neely,
   Weller & Ulrich (2009),
   https://files.stlouisfed.org/files/htdocs/wp/2006/2006-046.pdf
9. Prokopczuk, Wese Simen & Wichmann (2021), "The Natural Gas Announcement Day
   Puzzle". https://ideas.repec.org/a/sae/enejou/v42y2021i2p91-112.html
   With Boons & Porras Prado (2019), "Basis-Momentum",
   https://ideas.repec.org/a/bla/jfinan/v74y2019i1p239-279.html, and Gorton,
   Hayashi & Rouwenhorst, https://nber.org/papers/w13249
10. LLM look-ahead bias: Gao, Jiang & Yan, https://arxiv.org/abs/2512.23847;
    Benhenda (2026), https://arxiv.org/abs/2601.13770; FINSABER,
    https://arxiv.org/abs/2505.07078

Other sources: Gao, Han, Li & Zhou (2018),
https://ideas.repec.org/a/eee/jfinec/v129y2018i2p394-414.html; Chague, De-Losso &
Giovannetti, https://ideas.repec.org/p/fgv/eesptd/525.html; Barber, Lee, Liu &
Odean (2014), https://ideas.repec.org/a/eee/finmar/v18y2014icp1-24.html; ESMA
(2018), https://esma.europa.eu/press-news/esma-news/esma-agrees-prohibit-binary-options-and-restrict-CFDS-protect-retail-investors;
Hou, Xue & Zhang (2020), https://www.nber.org/papers/w23394; Lo, Mamaysky & Wang
(2000), https://www.nber.org/papers/w7613; Lou, Polk & Skouras (2019),
https://personal.lse.ac.uk/polk/research/TugOfWar.pdf; Zarattini & Aziz,
https://papers.ssrn.com/abstract=4416622; Lopez-Lira & Tang,
https://arxiv.org/abs/2304.07619; He, Lv, Manela & Wu,
https://arxiv.org/abs/2502.21206; Erb & Harvey (2013),
https://www.nber.org/papers/w18706; López de Prado (2018),
https://www.oreilly.com/library/view/advances-in-financial/9781119482086/c03.xhtml
