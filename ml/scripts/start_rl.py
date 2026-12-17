"""Reinforcement tuning of Gemini on Vertex AI (docs/llm-trader-experiment.md).

The reward is the simulated R of each TAKE decision (llm_data.RL_REWARD_SNIPPET).
Size is capped explicitly; nothing runs at the API defaults.

    # 1. write the pilot dataset (upload it to GCS yourself)
    python scripts/start_rl.py build --prompts 320 --out data/llm/rl_pilot_train.jsonl
    # 2. check the reward function on Google's side (no training)
    python scripts/start_rl.py validate --project P
    # 3. start the capped job
    python scripts/start_rl.py start --project P --train-uri gs://.../rl_pilot_train.jsonl
    # 4. status
    python scripts/start_rl.py status --project P --job <job name>
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

import google.auth
import pandas as pd
from google.auth.transport.requests import AuthorizedSession

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "src"))
from tradingbud_ml import llm_data

ML = Path(__file__).resolve().parents[1]
API = "https://{loc}-aiplatform.googleapis.com/v1beta1/projects/{project}/locations/{loc}"

# Pilot caps: 1 epoch of 320 prompts at 16 per step = 20 steps x 4 samples = 1,280 answers.
PILOT = {"epochCount": "1", "batchSize": 16, "samplesPerPrompt": 4,
         "thinkingLevel": "HIGH", "maxOutputTokens": 2048, "adapterSize": "ADAPTER_SIZE_SIXTEEN"}


def session() -> AuthorizedSession:
    creds, _ = google.auth.default(scopes=["https://www.googleapis.com/auth/cloud-platform"])
    return AuthorizedSession(creds)


def reward_config() -> dict:
    return {"rewardName": "trade_r",
            "codeExecutionRewardScorer": {"pythonCodeSnippet": llm_data.RL_REWARD_SNIPPET}}


def build(n: int, out: Path, seed: int) -> None:
    c = pd.read_parquet(ML / "data/llm/candidates.parquet")
    train = c[c.split == "train"]
    per = n // train.instrument.nunique()
    pick = train.groupby("instrument", group_keys=False).sample(n=per, random_state=seed)
    pick = pick.sample(frac=1, random_state=seed)  # mix instruments within batches
    out.write_text("\n".join(llm_data.rl_line(r.prompt, r.r_x20) for r in pick.itertuples())
                   + "\n", encoding="utf-8")
    print(f"wrote {len(pick)} prompts to {out} (take-rate if perfect: "
          f"{(pick.r_x20 > 0).mean():.2f})")


def validate(project: str, loc: str) -> None:
    c = pd.read_parquet(ML / "data/llm/candidates.parquet").iloc[0]
    example = json.loads(llm_data.rl_line(c.prompt, 1.9))
    body = {"singleRewardConfig": reward_config(), "example": example,
            "sampleResponse": {"role": "model", "parts": [
                {"text": '{"decision": "TAKE", "confidence": 0.7, "reason": "test"}'}]}}
    r = session().post(API.format(loc=loc, project=project)
                       + "/tuningJobs:validateReinforcementTuningReward", json=body, timeout=120)
    print(r.status_code, r.text[:600])
    print("expected overallReward 0.95 for a TAKE with outcome 1.9R")


def start(project: str, loc: str, train_uri: str, base_model: str, name: str) -> None:
    body = {
        "tunedModelDisplayName": name,
        "baseModel": base_model,
        "reinforcementTuningSpec": {"trainingDatasetUri": train_uri,
                                    "hyperParameters": PILOT,
                                    "singleRewardConfig": reward_config()},
    }
    r = session().post(API.format(loc=loc, project=project) + "/tuningJobs", json=body,
                       timeout=120)
    print(r.status_code)
    out = r.json()
    print(out.get("name"), out.get("state"), out.get("error"))
    if r.status_code >= 300:
        print(json.dumps(out)[:1500])


def status(project: str, loc: str, job: str) -> None:
    r = session().get(f"https://{loc}-aiplatform.googleapis.com/v1beta1/{job}", timeout=60)
    out = r.json()
    print(out.get("state"), out.get("error"), out.get("tunedModel", {}).get("endpoint"))


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("action", choices=["build", "validate", "start", "status"])
    ap.add_argument("--project")
    ap.add_argument("--location", default="us-central1")
    ap.add_argument("--prompts", type=int, default=320)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--out", type=Path, default=ML / "data/llm/rl_pilot_train.jsonl")
    ap.add_argument("--train-uri")
    ap.add_argument("--base-model", default="gemini-3.5-flash")
    ap.add_argument("--name", default="tradingbud-trader-rl-pilot")
    ap.add_argument("--job")
    a = ap.parse_args()
    if a.action == "build":
        build(a.prompts, a.out, a.seed)
    elif a.action == "validate":
        validate(a.project, a.location)
    elif a.action == "start":
        start(a.project, a.location, a.train_uri, a.base_model, a.name)
    else:
        status(a.project, a.location, a.job)


if __name__ == "__main__":
    main()
