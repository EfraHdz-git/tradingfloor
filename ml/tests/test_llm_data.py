import re

import numpy as np

from tests.test_dataset import synthetic_candles
from tradingbud_ml import dataset, dataset_tf, llm_data


def _prompt():
    bars = dataset_tf.resample(synthetic_candles(n=3000), "D")
    ind = dataset.indicators(bars, "US100")
    arr = {c: bars[c].to_numpy(np.float64) for c in ("open", "high", "low", "close")}
    return llm_data.build_prompt("US100", "BOS_BREAKOUT", 1, arr, 100, ind, None), arr


def test_prompt_is_anonymized():
    prompt, arr = _prompt()
    assert not re.search(r"\b(19|20)\d\d\b", prompt), "prompt contains a year"
    assert not re.search(r"\b(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)", prompt)
    price = f"{arr['close'][100]:.0f}"
    assert price not in prompt, "prompt contains an absolute price"


def test_parse_rejects_invalid_output():
    assert llm_data.parse('{"decision": "BUY", "confidence": 0.5, "reason": "x"}') is None
    assert llm_data.parse('{"decision": "TAKE", "confidence": 1.7, "reason": "x"}') is None
    assert llm_data.parse("not json") is None
    assert llm_data.parse('ok {"decision": "SKIP", "confidence": 0.2, "reason": "x"}')


def test_reward():
    take = '{"decision": "TAKE", "confidence": 0.7, "reason": "trend"}'
    skip = '{"decision": "SKIP", "confidence": 0.7, "reason": "chop"}'
    assert llm_data.reward(take, 1.9) == 1.9
    assert llm_data.reward(take, -1.04) == -1.04
    assert llm_data.reward(take, 9.0) == 3.0           # clipped
    assert llm_data.reward(skip, 1.9) == 0.0
    assert llm_data.reward("garbage", 1.9) == -0.5     # invalid is never an action


def test_target_never_mentions_outcome():
    t = llm_data.target({"evidence": "with the EMA trend; ADX 30"}, outcome_r=1.9)
    assert '"TAKE"' in t and "1.9" not in t


def _rl_evaluate():
    ns = {}
    exec(llm_data.RL_REWARD_SNIPPET, ns)  # noqa: S102 - our own constant, run as Vertex runs it
    return ns["evaluate"]


def test_rl_reward_snippet():
    evaluate = _rl_evaluate()
    ex = {"references": {"outcome_r": "1.9"}}
    take = {"parts": [{"text": "thinking...", "thought": True},
                      {"text": '{"decision": "TAKE", "confidence": 0.7, "reason": "x"}'}]}
    skip = {"parts": [{"text": '{"decision": "SKIP", "confidence": 0.7, "reason": "x"}'}]}
    assert evaluate(ex, take) == 0.95
    assert evaluate({"references": {"outcome_r": "-1.1"}}, take) == -0.55
    assert evaluate(ex, skip) == 0.0
    assert evaluate(ex, {"parts": [{"text": "no json"}]}) == -1.0
    assert evaluate({"references": {"outcome_r": "9"}}, take) == 1.0


def test_rl_line_carries_outcome_not_in_prompt():
    import json
    line = json.loads(llm_data.rl_line("prompt text", -1.0412))
    assert line["references"] == {"outcome_r": "-1.0412"}
    assert "-1.04" not in line["contents"][0]["parts"][0]["text"]
