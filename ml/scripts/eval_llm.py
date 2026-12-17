"""Score the experiment arms on identical candidates (docs/llm-trader-experiment.md).

    python scripts/eval_llm.py --arm all --split val
    python scripts/eval_llm.py --arm ml --split val
    python scripts/eval_llm.py --arm gemini --model gemini-3.5-flash --split val \
        --project <gcp-project>
    python scripts/eval_llm.py --arm gemini --model <tuned endpoint resource name> ...

Run --split test only once per arm, after every choice is final.
Gemini answers are cached in data/llm/responses_<tag>.parquet, so a repeated run
costs nothing.
"""

from __future__ import annotations

import argparse
import sys
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path

import numpy as np
import pandas as pd

sys.path.insert(0, str(Path(__file__).resolve().parent))
import train_walkforward as tw

from tradingbud_ml import dataset, llm_data
from tradingbud_ml.evaluation import trading_metrics

ML = Path(__file__).resolve().parents[1]
LLM = ML / "data/llm"
EXIT = "x20"
KEY = ["instrument", "bar", "event", "dir"]
EVENT_FILES = {"NATURALGAS": "events_NATURALGAS_D_events.parquet", "US100": "events_US100_D.parquet"}


def ml_decisions(cands: pd.DataFrame, split: str) -> pd.Series:
    """Arm 1: random forest on the technical features, trained <=2024, threshold on 2025."""
    tw.MIN_VAL_TRADES = 15
    out = []
    for instrument, fname in EVENT_FILES.items():
        ev = pd.read_parquet(ML / "data" / fname)
        feats = dataset.feature_columns(ev)
        ev[feats] = ev[feats].astype(np.float64)
        ev = ev[ev[f"r_{EXIT}"].notna()]
        train, val = ev[ev.year <= 2024].copy(), ev[ev.year == 2025].copy()
        model = tw.MODELS["rf"]()
        model.fit(train[feats].to_numpy(), (train[f"r_{EXIT}"] > 0).astype(int))
        val["score"] = model.predict_proba(val[feats].to_numpy())[:, 1]
        thr = tw.pick_threshold(val, EXIT)
        c = cands[cands.instrument == instrument].merge(
            ev[["bar", "event", "dir", *feats]], on=["bar", "event", "dir"], how="left")
        score = model.predict_proba(c[feats].to_numpy())[:, 1]
        out.append(pd.Series(np.where(score > thr, "TAKE", "SKIP"),
                             index=cands.index[cands.instrument == instrument]))
    return pd.concat(out).reindex(cands.index)


def gemini_decisions(cands: pd.DataFrame, model: str, project: str, location: str,
                     tag: str, workers: int = 8) -> pd.Series:
    from google import genai
    from google.genai import types

    cache_path = LLM / f"responses_{tag}.parquet"
    cache = pd.read_parquet(cache_path) if cache_path.exists() else pd.DataFrame(
        columns=[*KEY, "response"])
    done = set(map(tuple, cache[KEY].to_numpy()))
    client = genai.Client(vertexai=True, project=project, location=location)
    config = types.GenerateContentConfig(system_instruction=llm_data.SYSTEM, temperature=0.0,
                                         response_mime_type="application/json")
    new = []
    todo = [r for r in cands.to_dict("records") if tuple(r[k] for k in KEY) not in done]

    def flush():
        nonlocal cache, new
        if new:
            cache = pd.concat([cache, pd.DataFrame(new)], ignore_index=True)
            cache.to_parquet(cache_path, index=False)
            new = []

    def ask(r: dict) -> dict:
        for attempt in range(8):
            try:
                resp = client.models.generate_content(model=model, contents=r["prompt"],
                                                      config=config)
                return {**{k: r[k] for k in KEY}, "response": resp.text or ""}
            except Exception as e:  # rate limits and transient errors: back off, retry
                if attempt == 7:
                    raise
                print(f"retry {attempt + 1}: {str(e)[:160]}", flush=True)
                time.sleep(min(2 ** attempt * 3, 30))
        raise RuntimeError("unreachable")

    # Workers only call the API; the main thread owns `new` and the cache file.
    try:
        with ThreadPoolExecutor(max_workers=workers) as pool:
            futures = [pool.submit(ask, r) for r in todo]
            try:
                for n, fut in enumerate(as_completed(futures), 1):
                    new.append(fut.result())
                    if n % 20 == 0 or n == len(todo):
                        flush()
                        print(f"{n}/{len(todo)} answered", flush=True)
            except BaseException:
                for f in futures:  # stop queued calls instead of paying for discarded answers
                    f.cancel()
                raise
    finally:
        flush()  # keep every paid answer, even when the run stops early
    merged = cands[KEY].merge(cache, on=KEY, how="left")
    parsed = merged.response.fillna("").map(llm_data.parse)
    invalid = parsed.isna().mean()
    print(f"invalid responses: {invalid:.1%}")
    return pd.Series([p["decision"] if p else "SKIP" for p in parsed], index=cands.index)


def score(cands: pd.DataFrame, decision: pd.Series) -> pd.DataFrame:
    rows = []
    c = cands.assign(score=(decision == "TAKE").astype(float))
    for instrument, g in [*c.groupby("instrument"), ("ALL", c)]:
        if instrument == "ALL":
            r = np.concatenate([tw.sequence(x, EXIT, 0.5) for _, x in c.groupby("instrument")])
        else:
            r = tw.sequence(g, EXIT, 0.5)
        m = trading_metrics(r)
        winners = g[g[f"r_{EXIT}"] > 0]
        kept = (winners.score > 0.5).mean() if len(winners) else float("nan")
        rows.append({"instrument": instrument, "taken": int((g.score > 0.5).sum()),
                     "trades": m.trades, "win%": round(100 * m.win_rate, 1),
                     "pf": round(m.profit_factor, 2), "exp_r": round(m.expectancy_r, 3),
                     "total_r": round(m.total_r, 1), "max_dd_r": round(m.max_drawdown_r, 1),
                     "winners_kept%": round(100 * kept, 1)})
    return pd.DataFrame(rows)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--arm", choices=["all", "ml", "gemini"], required=True)
    ap.add_argument("--split", choices=["train", "val", "test"], required=True)
    ap.add_argument("--workers", type=int, default=8)
    ap.add_argument("--model", default="gemini-3.5-flash")
    ap.add_argument("--project")
    ap.add_argument("--location", default="global")  # Gemini 3.x serves from global
    ap.add_argument("--tag", help="cache name for this model, e.g. base or sft1")
    args = ap.parse_args()

    cands = pd.read_parquet(LLM / "candidates.parquet")
    cands = cands[cands.split == args.split].reset_index(drop=True)
    if args.arm == "all":
        decision = pd.Series("TAKE", index=cands.index)
    elif args.arm == "ml":
        decision = ml_decisions(cands, args.split)
    else:
        if not args.project:
            ap.error("--project is required for --arm gemini")
        decision = gemini_decisions(cands, args.model, args.project, args.location,
                                    args.tag or args.model.split("/")[-1], args.workers)
    print(f"\n{args.arm} on {args.split} ({len(cands)} candidates, exit {EXIT}):")
    print(score(cands, decision).to_string(index=False))


if __name__ == "__main__":
    main()
