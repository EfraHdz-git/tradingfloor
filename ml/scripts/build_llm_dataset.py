"""Build the Gemini tuning and evaluation sets (docs/llm-trader-experiment.md).

Candidates are the daily-bar events from rounds 2 and 3 (NATURALGAS, US100),
judged under exit x20 (stop 1 ATR, target 2 ATR, 15 bars).

Outputs in ml/data/llm/ (git-ignored):
  sft_train.jsonl, sft_val.jsonl   Vertex AI supervised-tuning format (2018-2024, 2025)
  candidates.parquet               every candidate with prompt, split and outcome,
                                   used for evaluation and the RL reward

    python scripts/build_llm_dataset.py
"""

from __future__ import annotations

import json
import sys
import warnings
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import train_round2
import train_round3

from tradingbud_ml import dataset, dataset_tf, fundamentals, llm_data

ML = Path(__file__).resolve().parents[1]
OUT = ML / "data/llm"
EXIT = "x20"
SEASON = {12: "winter", 1: "winter", 2: "winter", 3: "spring", 4: "spring", 5: "spring",
          6: "summer", 7: "summer", 8: "summer", 9: "autumn", 10: "autumn", 11: "autumn"}


def split_of(year: int) -> str:
    return "train" if year <= 2024 else "val" if year == 2025 else "test"


def build(instrument: str, events: pd.DataFrame, candles: pd.DataFrame, fund_table) -> list[dict]:
    h1 = candles[(candles.epic == instrument) & (candles.resolution == "HOUR")]
    h1 = h1.sort_values("ts").drop_duplicates("ts").reset_index(drop=True)
    bars = dataset_tf.resample(h1, "D")
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        ind = dataset.indicators(bars, instrument)
    arr = {c: bars[c].to_numpy(np.float64) for c in ("open", "high", "low", "close")}
    fund = None
    if fund_table is not None:
        fund = fundamentals.join(bars.closes_at, fund_table)
    rows = []
    for ev in events.itertuples():
        i = int(ev.bar)
        r = getattr(ev, f"r_{EXIT}")
        if i < 30 or not np.isfinite(r):
            continue
        f = None
        if fund is not None:
            f = fund.iloc[i].to_dict()
            f["season"] = SEASON[pd.Timestamp(bars.ts[i]).month]
        prompt = llm_data.build_prompt(instrument, ev.event, int(ev.dir), arr, i, ind, f)
        rows.append({
            "instrument": instrument, "ts": ev.ts, "bar": i, "event": ev.event, "dir": int(ev.dir),
            "split": split_of(pd.Timestamp(ev.ts).year), "prompt": prompt,
            "evidence": llm_data.evidence(int(ev.dir), ind, i, f),
            f"r_{EXIT}": r, f"bars_{EXIT}": getattr(ev, f"bars_{EXIT}"),
        })
    return rows


def sft_line(row: dict) -> str:
    return json.dumps({
        "systemInstruction": {"role": "system", "parts": [{"text": llm_data.SYSTEM}]},
        "contents": [
            {"role": "user", "parts": [{"text": row["prompt"]}]},
            {"role": "model", "parts": [{"text": llm_data.target(row, row[f"r_{EXIT}"])}]},
        ],
    })


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    candles = pd.read_parquet(ML / "data/candles.parquet")
    fund_table = fundamentals.load(ML / "data/external")
    ng = train_round3.events(dataset.features_at, "events")
    us = train_round2.load("US100", "D", candles)
    rows = build("NATURALGAS", ng, candles, fund_table) + build("US100", us, candles, None)
    df = pd.DataFrame(rows)
    df = df[df.ts >= "2018-01-01"].reset_index(drop=True)
    df.to_parquet(OUT / "candidates.parquet", index=False)

    for split in ("train", "val"):
        part = df[df.split == split]
        (OUT / f"sft_{split}.jsonl").write_text(
            "\n".join(sft_line(r) for r in part.to_dict("records")) + "\n", encoding="utf-8")

    system_tokens = len(llm_data.SYSTEM) / 4
    df["approx_tokens"] = df.prompt.str.len() / 4 + system_tokens + 40
    summary = df.groupby(["split", "instrument"]).agg(
        candidates=("prompt", "size"), take_rate=(f"r_{EXIT}", lambda s: round((s > 0).mean(), 3)),
        avg_tokens=("approx_tokens", lambda s: int(s.mean())))
    print(summary.to_string())
    train_tokens = df[df.split == "train"].approx_tokens.sum()
    print(f"\nTraining tokens per epoch ~{train_tokens / 1e6:.2f}M "
          f"(3 epochs ~{3 * train_tokens / 1e6:.2f}M)")
    print("\nExample prompt:\n" + df.prompt.iloc[len(df) // 2])


if __name__ == "__main__":
    main()
