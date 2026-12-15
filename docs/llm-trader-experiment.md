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

## Needs

Google Cloud project with Vertex AI enabled, and the exact list of Gemini
versions that support supervised tuning in our region, with their knowledge
cutoffs.
