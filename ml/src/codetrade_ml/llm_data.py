"""Prompts, tuning targets and the reward function for the Gemini trader
experiment (docs/llm-trader-experiment.md).

Prompts are compact and anonymized: no dates, no years, no absolute prices.
Prices are shown in ATR units relative to the last close, so the model can't
recognize a historical period it may have read about in pre-training.
"""

from __future__ import annotations

import json
import math

SYSTEM = (
    "You are a disciplined swing trader. You receive one trade candidate detected by a rules "
    "engine on daily bars, with recent price action, indicators and, for natural gas, "
    "fundamentals. If taken, the trade enters at the next open with a stop 1 ATR away and a "
    "target 2 ATR away, closed after 15 bars at the latest. Spread and overnight funding are "
    "charged. Take the trade only if you expect it to make money after costs; skipping costs "
    "nothing. Reply with JSON only: "
    '{"decision": "TAKE" or "SKIP", "confidence": 0.0-1.0, "reason": "<= 25 words"}'
)

INSTRUMENT_LABEL = {"NATURALGAS": "natural gas (energy commodity)",
                    "US100": "Nasdaq 100 (equity index)"}
CONTEXT_BARS = 30


def _f(x: float, nd: int = 1) -> str:
    return "na" if x is None or (isinstance(x, float) and not math.isfinite(x)) else f"{x:.{nd}f}"


def build_prompt(instrument: str, event: str, direction: int, bars: dict, i: int,
                 ind: dict, fund: dict | None) -> str:
    """bars: arrays open/high/low/close for the signal timeframe; i: signal bar index."""
    c0, a = bars["close"][i], ind["atr"][i]
    lines = [f"Instrument: {INSTRUMENT_LABEL[instrument]}",
             f"Candidate: {event} {'LONG' if direction == 1 else 'SHORT'}",
             (f"Last {CONTEXT_BARS} daily bars, oldest first, as (open high low close) in ATR "
              "from the last close:")]
    rows = []
    for k in range(max(0, i - CONTEXT_BARS + 1), i + 1):
        rows.append(" ".join(_f((bars[c][k] - c0) / a) for c in ("open", "high", "low", "close")))
    lines.append("; ".join(rows))
    cl = bars["close"]
    lines.append(
        "Indicators: "
        f"RSI {_f(ind['rsi'][i], 0)}, ADX {_f(ind['adx'][i], 0)}, "
        f"DI+ minus DI- {_f(ind['pdi'][i] - ind['mdi'][i], 0)}, "
        f"close vs EMA9/21/50 in ATR {_f((c0 - ind['e9'][i]) / a)}/"
        f"{_f((c0 - ind['e21'][i]) / a)}/{_f((c0 - ind['e50'][i]) / a)}, "
        f"return 5/20 bars in ATR {_f((c0 - cl[i - 5]) / a)}/{_f((c0 - cl[i - 20]) / a)}, "
        f"ATR {_f(100 * a / c0, 2)}% of price")
    if fund:
        lines.append(
            "Fundamentals: "
            f"storage vs 5y avg {_f(100 * fund['stor_vs_5y_pct'])}%, "
            f"last weekly change vs 5y {_f(fund['stor_change_vs_5y'], 0)} Bcf, "
            f"4-week change vs 5y {_f(fund['stor_change_4w_vs_5y'], 0)} Bcf, "
            f"degree days 7d anomaly {_f(fund['dd_7d_anom'], 0)}, 30d anomaly "
            f"{_f(fund['dd_30d_anom'], 0)}, season {fund['season']}")
    return "\n".join(lines)


def target(prompt_features: dict, outcome_r: float) -> str:
    """Supervised target: TAKE if the trade made money. The reason only restates
    pre-trade evidence, never the outcome, so the model can't learn hindsight."""
    decision = "TAKE" if outcome_r > 0 else "SKIP"
    return json.dumps({"decision": decision, "confidence": 0.6,
                       "reason": prompt_features.get("evidence", "")[:200]})


def parse(text: str) -> dict | None:
    """Extract and validate the model's JSON. Invalid output returns None."""
    try:
        start, end = text.index("{"), text.rindex("}") + 1
        out = json.loads(text[start:end])
    except (ValueError, json.JSONDecodeError):
        return None
    if out.get("decision") not in ("TAKE", "SKIP"):
        return None
    conf = out.get("confidence")
    if not isinstance(conf, (int, float)) or not 0 <= conf <= 1:
        return None
    return out


def reward(text: str, outcome_r: float) -> float:
    """Reinforcement-tuning reward: the trade's simulated R if taken, 0 if skipped,
    -0.5 for output that doesn't validate (never treated as an action)."""
    out = parse(text)
    if out is None:
        return -0.5
    if out["decision"] == "SKIP":
        return 0.0
    return float(max(-1.5, min(outcome_r, 3.0)))


def evidence(direction: int, ind: dict, i: int, fund: dict | None) -> str:
    """Short factual summary of pre-trade evidence, used as the tuning 'reason'."""
    a, c0 = ind["atr"][i], ind["e50"][i]
    trend = (ind["e9"][i] - c0) / a if a > 0 else 0.0
    side = "with" if trend * direction > 0 else "against"
    parts = [f"{side} the EMA trend", f"ADX {ind['adx'][i]:.0f}", f"RSI {ind['rsi'][i]:.0f}"]
    if fund and math.isfinite(fund.get("stor_vs_5y_pct", float("nan"))):
        surplus = fund["stor_vs_5y_pct"] > 0
        parts.append("storage surplus (bearish)" if surplus else "storage deficit (bullish)")
    return "; ".join(parts)


# Reward for Vertex AI reinforcement tuning (code-execution scorer). It runs on
# Google's side with the standard library only, so it is kept as source text.
# Scale [-1, 1]: a taken trade earns R/2 (a full loss is about -0.55, a target hit
# about +0.95), a skip earns 0, invalid output -1 so it is never worth it.
RL_REWARD_SNIPPET = '''
import json


def evaluate(example, response):
    parts = response.get("parts", []) or []
    text = "".join(p.get("text", "") for p in parts if not p.get("thought"))
    try:
        out = json.loads(text[text.index("{"): text.rindex("}") + 1])
    except ValueError:
        return -1.0
    decision = out.get("decision")
    conf = out.get("confidence")
    if decision not in ("TAKE", "SKIP") or not isinstance(conf, (int, float)) or not 0 <= conf <= 1:
        return -1.0
    if decision == "SKIP":
        return 0.0
    r = float(example.get("references", {}).get("outcome_r", "0"))
    return max(-1.0, min(1.0, r / 2.0))
'''


def rl_line(prompt: str, outcome_r: float) -> str:
    """One reinforcement-tuning JSONL line; the outcome travels in `references`."""
    return json.dumps({
        "systemInstruction": {"role": "system", "parts": [{"text": SYSTEM}]},
        "contents": [{"role": "user", "parts": [{"text": prompt}]}],
        "references": {"outcome_r": f"{outcome_r:.4f}"},
    })
