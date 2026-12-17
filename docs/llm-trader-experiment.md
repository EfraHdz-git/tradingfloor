# Experiment: can a tuned Gemini trade?

Goal: test whether Gemini, tuned on our data and given the same information as the
ML, makes better trading decisions on data it has never seen. Judged on the same
signals, exits, costs and bar as every ML model (`training-protocol.md`).

## The trap: the model may already know the answers

Gemini was pre-trained on internet text up to its knowledge cutoff, including
market commentary and price history. Shown "US100, 14 March 2023", it may remember
what happened next. A test on any period before its cutoff is contaminated and
would look far better than reality.

Rules:
1. **Test only on data after the tuned model's knowledge cutoff.** Check the exact
   cutoff of the model version we tune. If it is before 2026, the test window is
   2026 (Jan to Dec, about 250 trading days).
2. **Anonymize the prompts.** No dates, no instrument names, no absolute prices:
   prices are expressed in ATR and percent from the current bar. That makes
   memorization much harder, even on older data.
3. Tune on 2018–2024, choose prompts and settings on 2025, test once on 2026.

## Arms (all judged on identical candidates)

| Arm | What it is |
|---|---|
| 0 | No filter: take every candidate |
| 1 | Best ML model from the rounds above |
| 2 | Base Gemini with a trader prompt and playbooks, no tuning |
| 3 | Gemini after supervised tuning on 2018–2024 decisions and outcomes |
| 4 | Arm 3 plus text context: EIA report summary, weather outlook (natural gas) |

Each candidate prompt contains the last 60 daily bars (OHLC in ATR units), the
indicator snapshot, the candidate direction and, for natural gas, the fundamentals
at that time. Output: JSON `{decision: TAKE|SKIP, confidence, reason}`, validated
against a schema.

## Training data for tuning (arm 3)

One example per historical candidate: prompt as above, answer = TAKE if the trade
made money under the chosen exit, SKIP otherwise, with a short reason generated
from the outcome. Roughly 5,000–15,000 examples per instrument.

## Cost (budget: USD 300 Google Cloud credit)

To fill in from the Vertex AI pricing page once the project exists: tuning is
priced per training token, inference per input/output token. Prompts are about
2,000 tokens, so a 15,000-example tuning run over 3 epochs is about 90 million
training tokens. Testing about 1,000 candidates on 2026 costs little. A budget
alert caps spend at USD 100 for this experiment.

## What would count as success

Arm 3 or 4 beats arms 0 and 1 on 2026 by the bar in `llm-charter.md` (≥ 0.10R
better per trade while keeping ≥ 70% of the winning trades), with ≥ 100 trades.
If it does, it goes to shadow trading like any model. If not, the LLM keeps its
other roles: reviewing trades, reading reports, explaining decisions.

## How Gemini learns on Vertex AI (researched 2026-12-15, verify in the console)

Vertex AI (renamed Gemini Enterprise Agent Platform in April 2026) tunes Gemini
from **examples**, not from reading books. Three methods:

| Method | Input | Role for us |
|---|---|---|
| Supervised fine-tuning | prompt → ideal answer pairs | Teach the format and the analysis style: candles in, structured decision out |
| Preference tuning | prompt + preferred and dispreferred answer | Prefer decisions that made money over ones that lost |
| **Reinforcement learning tuning** (Gemini 3.5 Flash, 3.1 Flash-Lite) | prompts + **our own reward function** | **The real "learn by trading" step.** The reward is the simulated R outcome of its decision |

Knowledge (strategies, how markets work, what EIA numbers mean) is better given
through **retrieval** (a searchable library the agent reads when deciding) than
baked in by tuning. Base Gemini already knows the general trading literature.

## Curriculum

1. **Library (retrieval, no tuning):** TradeLab's 28 playbooks; EIA's natural gas
   guides and weekly reports (US government, public domain); CFTC COT explanations
   (public domain); open-access research on trend following, momentum and
   seasonality; and **our own research docs, including what failed**.
   Copyrighted books and paid courses are not copied into the library or into
   training data.
2. **Skill (supervised tuning):** examples from 2018–2024 candidates. Each
   analysis is written from pre-trade information only, never from the outcome,
   so the model doesn't learn hindsight.
3. **Judgment (reinforcement tuning):** reward = R of the decision under the same
   simulator, spread and funding as the ML; small penalty for invalid output; a
   coverage rule so "skip everything" earns nothing.

## Knowledge cutoff (decides the test window)

Reported cutoffs: Gemini 3.5 Flash **January 2025**, 3.5 Flash-Lite **March 2026**
(check the model card before starting). With 3.5 Flash, February 2025 to December
2026 is clean test data (about 23 months), so tuning uses 2018–2024 only.

## Needs

Google Cloud project with Vertex AI enabled, and the exact list of Gemini
versions that support supervised tuning in our region, with their knowledge
cutoffs.

## Dataset (built 2026-12-15, `ml/scripts/build_llm_dataset.py`)

Daily-bar candidates, exit `x20`. Prompts average about 400 tokens and contain no
dates, years or absolute prices (checked by a test and by a scan of the file).

| Split | Use | NATURALGAS | US100 |
|---|---|---|---|
| train (2018–2024) | supervised and RL tuning | 1,378 | 1,238 |
| val (2025) | choose prompt, model and settings | 228 | 191 |
| test (2026) | scored once at the end | 227 | 133 |

Tuning size: about 1.1M tokens per epoch (3.3M for 3 epochs).

Baselines on val (2025): taking every candidate lost (-0.30R per trade, mostly
US100). The ML arm looks good on val (+0.28R) but its threshold was chosen on val,
so only its test result is a fair comparison.

## Runbook (once the Google Cloud project exists)

```
pip install -e .[llm]
gcloud auth application-default login
# arm 2: base model, no tuning
python scripts/eval_llm.py --arm gemini --split val --model gemini-3.5-flash \
    --project <project> --tag base
# arm 3: upload data/llm/sft_train.jsonl and sft_val.jsonl to GCS, start a
#        supervised tuning job in the console, then score the tuned endpoint:
python scripts/eval_llm.py --arm gemini --split val --model <endpoint> --tag sft1 ...
# arm 3b: reinforcement tuning with llm_data.reward over the train prompts
# final: every arm once on --split test
```

## Results: arm 2, base Gemini 3.5 Flash on val (2025), 2026-12-16

No tuning; system prompt only; temperature 0; anonymized prompts. 419 candidates,
0% invalid answers. One position at a time per instrument, exit `x20`.

| Arm | Trades | Win | PF | Exp. per trade | Total | Max DD | t-stat | P(mean ≤ 0) |
|---|---|---|---|---|---|---|---|---|
| Take everything | 69 | 27.5% | 0.61 | -0.297R | -20.5R | 32.6R | -1.96 | 0.98 |
| ML (threshold chosen on 2025) | 46 | 47.8% | 1.53 | +0.279R | +12.8R | 6.5R | +1.34 | 0.08 |
| **Base Gemini** | 46 | 47.8% | 1.45 | **+0.237R** | +10.9R | 5.3R | +1.16 | 0.12 |

By instrument, base Gemini: NATURALGAS +0.38R (PF 1.78), US100 +0.10R (PF 1.18).

Reading:
- Untuned Gemini nearly matched an ML filter whose threshold was optimized on
  this same year. Gemini saw 2025 for the first time.
- It avoided almost all of the 2025 US100 losses (-21.9R when taking everything).
- **Not yet statistically convincing:** 46 trades, about a 12% chance the true
  edge is zero or negative.
- Gemini and ML agree on only 56% of decisions, so they read the setups
  differently.
- It kept 49% of the winning setups, below the charter's 70% coverage guard.
  That guard was defined against the ML's winners; to be revisited with arm 3.

## Arm 3 run log

- 2026-12-16: supervised tuning job started on `gemini-3.5-flash`, 3 epochs, data
  `gs://codetrend-personal-tradelab-codetrade-llm/sft/v1/` (2,616 train, 419 val).
  Job: `projects/1056679835250/locations/us-central1/tuningJobs/979908067166519296`.
  A duplicate job in location `us` was started by mistake and cancelled while
  still pending.
- 2026-12-16: job succeeded after 32 minutes; endpoint
  `projects/1056679835250/locations/us/endpoints/3391104966293716992`.

## Results: arm 3 (supervised tuning v1) on val (2025): worse than base

| Arm | Trades | PF | Exp. per trade | Total | NATURALGAS | US100 |
|---|---|---|---|---|---|---|
| Base Gemini | 46 | 1.45 | +0.237R | +10.9R | +0.384R | +0.101R |
| SFT v1 | 48 | 1.17 | +0.102R | +4.9R | +0.216R | +0.006R |

Why (a design flaw in the v1 examples): the tuned model copied the template.
Confidence is always 0.6 and the "reason" is the generated evidence list, so its
own analysis was replaced by imitation. The labels (did this single trade make
money) are mostly noise, so imitation learns little that's real.

Lesson: don't teach decisions by imitating outcome labels with template text.
Learn from outcomes with **reinforcement tuning** from the base model (it keeps
its own reasoning and is only rewarded for decisions that paid), or by tuning on
the base model's own answers where its decision proved right.

## Decision-level comparison on val (2025), all TAKE decisions

Sequenced trades (one position at a time) leave only ~46 trades per arm, too few
to tell arms apart. Scoring every TAKE decision on the same 419 candidates gives
more power (paired bootstrap, 4,000 resamples):

| Arm | TAKEs | Mean R | 90% range |
|---|---|---|---|
| Take everything | 419 | -0.152 | -0.256 to -0.044 |
| ML | 216 | +0.000 | -0.151 to +0.155 |
| **Base Gemini** | 153 | **+0.137** | -0.043 to +0.326 |
| SFT v1 | 168 | -0.136 | -0.299 to +0.042 |

Probability the difference is zero or worse: base vs take-everything 0.00, base vs
SFT v1 0.00, base vs ML 0.09. **Base Gemini is the best selector on 2025 so far.**
Decision-level mean R is the primary comparison metric from here on.

## Reinforcement tuning: cost check before running (docs read 2026-12-16)

Defaults: 16 sampled answers per prompt, 32 prompts per step, thinking `HIGH`,
up to 500 steps. A default run on 2,616 prompts samples about 56,000 answers
(roughly 85M tokens). The docs say "training-phase" tokens are billed but don't
say whether sampled answers and thinking are; if they are, a default run could
cost several hundred dollars. Any RL run is therefore capped (samples per prompt,
steps, prompts) and preceded by a small pilot whose real cost is read from billing.

## RL pilot (2026-12-16)

- Reward: `llm_data.RL_REWARD_SNIPPET` (TAKE earns R/2 clipped to [-1, 1], SKIP 0,
  invalid -1). Validated on Vertex (`validateReinforcementTuningReward`):
  a TAKE with outcome 1.9R scored 0.95, as expected.
- Data: 320 training prompts (2018–2024, 160 per instrument, seed 7),
  `gs://codetrend-personal-tradelab-codetrade-llm/rl/pilot1/`.
- Caps: 20 steps × 16 prompts × 4 samples = 1,280 sampled answers; thinking
  `HIGH`; max output 2,048 tokens including thinking. (`thinkingBudget` is
  rejected for gemini-3.5-flash; only `thinkingLevel` works.)
- Job: `projects/1056679835250/locations/us-central1/tuningJobs/5401844766918836224`.
- Purpose: measure the real cost per sampled answer from billing, and check the
  reward moves in the right direction, before deciding on a full run.
- Job `…/5401844766918836224` failed at setup after 2 minutes: "step_count hyper
  parameter is not supported" (the field is in the API description but rejected).
  Restarted with the same cap expressed as `epochCount: 1` (320 prompts / 16 per
  step = 20 steps): job `projects/1056679835250/locations/us-central1/tuningJobs/6498471276183552000`.

## Base Gemini on train (2018–2024), 2026-12-16

2,616 prompts, 0% invalid. (Before the model's knowledge cutoff, but prompts are
anonymized.) All TAKE decisions vs taking everything:

| | n | Mean R | 90% range |
|---|---|---|---|
| Take everything | 2,616 | +0.011 | -0.035 to +0.058 |
| **Base Gemini TAKEs** | 1,035 | **+0.148** | +0.079 to +0.220 |
| Base Gemini SKIPs | 1,581 | -0.078 | -0.133 to -0.020 |

TAKE minus everything, by year: 2018 +0.42, 2019 +0.01, 2020 +0.21, 2021 +0.07,
2022 +0.25, 2023 -0.00, 2024 +0.05.

**Gemini picks longs well and shorts poorly:**

| Period, instrument | Long-only rule | Gemini's longs | Gemini's shorts |
|---|---|---|---|
| 2018–24 NATURALGAS | +0.137 | +0.276 | -0.227 |
| 2018–24 US100 | +0.230 | +0.333 | -0.054 |
| 2025 NATURALGAS | +0.206 | +0.528 | -0.208 |
| 2025 US100 | -0.157 | -0.037 | +0.166 |

On US100 2018–24 most of its edge is the long bias (+0.240 overall vs +0.230
long-only); its long picks still beat the long-only rule in all four cells.

**Candidate arm for the 2026 test (registered now, before seeing 2026):**
`base-long` = base Gemini's decisions on LONG candidates only, judged against the
long-only rule.

## SFT v2 (2026-12-16)

Rejection-sampling fine-tuning: base Gemini's own answers on train, kept only
where the decision proved right (TAKE and profit, or SKIP and loss): 1,484
examples (440 TAKE, 1,044 SKIP), its own reasons and confidences. Val file: 263
right answers from 2025 (loss monitoring only). About 0.7M tokens per epoch, 3
epochs. Job: `projects/1056679835250/locations/us-central1/tuningJobs/1207445401464995840`.

## Results: RL pilot on val (2025), 2026-12-16

Pilot finished in 62 minutes (checkpoints at steps 10 and 20; scored the final).
Endpoint `projects/1056679835250/locations/us/endpoints/7142603455893340160`.

| Arm (all TAKE decisions) | TAKEs | Mean R | 90% range | Longs | Shorts |
|---|---|---|---|---|---|
| Base Gemini | 153 | +0.137 | -0.050 to +0.325 | +0.245 (100) | -0.067 (53) |
| **RL pilot** | 93 | **+0.278** | **+0.047 to +0.526** | +0.400 (60) | +0.057 (33) |

Sequenced (one position at a time): 38 trades, win 52.6%, PF 1.75, +0.374R per
trade, +14.2R, max drawdown 4.2R (NATURALGAS +0.695R, US100 +0.141R).

- First arm whose 90% range sits entirely above zero on 2025.
- Better than base with probability ~0.89 (paired bootstrap); not conclusive.
- More selective: kept 34% of winning candidates (base 49%). The 70% coverage
  guard in the charter would fail; revisit whether that guard fits a filter that
  is meant to be choosy.
- Caveat: four arms have now been compared on 2025, so the best of them is
  slightly flattered. 2026 decides.

## Results: SFT v2 on val (2025), and the four arms side by side

SFT v2 job succeeded after 63 minutes; endpoint
`projects/1056679835250/locations/us/endpoints/125995236450107392`.

| Arm (all TAKE decisions, 2025) | TAKEs | Mean R | 90% range | Longs | Shorts |
|---|---|---|---|---|---|
| Base Gemini | 153 | +0.137 | -0.051 to +0.312 | +0.245 | -0.067 |
| SFT v1 (template targets) | 168 | -0.136 | -0.303 to +0.035 | -0.021 | -0.360 |
| SFT v2 (own right answers) | 172 | +0.067 | -0.103 to +0.247 | +0.163 | -0.241 |
| **RL pilot** | 93 | **+0.278** | **+0.038 to +0.536** | +0.400 | +0.057 |

SFT v2 is likely worse than base (P ≈ 0.84) and worse than the RL pilot (P ≈ 0.97).
Sequenced: 51 trades, PF 1.03, +0.017R per trade.

**Conclusion so far: supervised tuning hurt both times; reinforcement tuning
helped.** Imitating answers labelled by single-trade outcomes teaches noise, even
when the answers are the model's own. Rewarding decisions by their R lets the
model keep its reasoning and shifts only what it decides. Next steps build on RL.

## Actual cost (billing report, Dec 1–17, 2026)

| Product | Usage cost |
|---|---|
| Vertex AI Tuning (SFT v1, RL pilot, SFT v2, plus a cancelled and a failed job) | MX$2,454.51 |
| Agent Platform Model Garden (about 4,300 Gemini calls for scoring) | MX$696.26 |
| **Total** | **MX$3,150.77** (about US$175) |

My estimates were roughly 3–4× too low. I used the Gemini 2.0 Flash tuning price
($5 per million tokens); Gemini 3.5 Flash tuning, and reinforcement tuning with
sampled answers and thinking, cost far more. Scoring calls came to about MX$0.16
per call. The project budget (MX$2,000) is exceeded; spending is on the US$300
credit. **No further tuning without a confirmed per-job price.**

## Final test: 2026 (scored once, 2026-12-17)

360 candidates (Jan–Dec 2026), 0% invalid answers. Arms registered before 2026
was seen. Mean R of all TAKE decisions, with 90% bootstrap range:

| Arm | TAKEs | Mean R | 90% range | NATURALGAS | US100 | Sequenced |
|---|---|---|---|---|---|---|
| Take everything | 360 | +0.030 | -0.088 to +0.147 | -0.036 | +0.142 | 45 trades, PF 1.63, +14.3R |
| Long-only rule | 186 | +0.075 | -0.092 to +0.244 | +0.155 | -0.050 | 41 trades, PF 0.93, -1.9R |
| ML filter | 237 | +0.102 | -0.042 to +0.249 | +0.070 | +0.183 | 39 trades, PF 0.83, -4.3R |
| Base Gemini | 144 | +0.026 | -0.160 to +0.213 | -0.057 | +0.148 | 41 trades, PF 0.84, -4.4R |
| RL pilot | 73 | -0.002 | -0.264 to +0.264 | +0.236 | -0.343 | 32 trades, PF 0.89, -2.5R |
| Base Gemini, longs only | 78 | +0.009 | -0.243 to +0.263 | +0.203 | -0.218 | 29 trades, PF 0.63, -8.0R |

Probability the arm is no better than its baseline: base Gemini vs everything
0.52, RL pilot vs everything 0.59, RL pilot vs base 0.59, base longs-only vs the
long-only rule 0.71. These are coin flips.

**Verdict: no Gemini arm has an edge on 2026.** The advantage seen on 2018–2024
and 2025 did not carry over. Likely reasons: 2018–2024 is before the model's
knowledge cutoff, so regime knowledge may have helped despite anonymized
prompts; and 2025 was used to compare five arms, so the best of them there was
flattered. 2026 is small (360 candidates); a small edge can't be ruled out, but
none can be claimed.

Total experiment cost: about MX$3,300 (US$180), paid from the Google Cloud credit.
