"""Start a Gemini supervised tuning job on Vertex AI (docs/llm-trader-experiment.md, arm 3).

    python scripts/start_sft.py --project codetrend-personal-tradelab \
        --bucket codetrend-personal-tradelab-codetrade-llm --version v1

Prints the job name; check status with --status <job name>.
"""

from __future__ import annotations

import argparse

from google import genai
from google.genai import types


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--project", required=True)
    ap.add_argument("--location", default="us-central1")
    ap.add_argument("--bucket")
    ap.add_argument("--version", default="v1")
    ap.add_argument("--base-model", default="gemini-3.5-flash")
    ap.add_argument("--epochs", type=int, default=3)
    ap.add_argument("--status", help="tuning job resource name to check instead of starting one")
    args = ap.parse_args()

    client = genai.Client(vertexai=True, project=args.project, location=args.location)
    if args.status:
        job = client.tunings.get(name=args.status)
        print(job.state, job.tuned_model.endpoint if job.tuned_model else "")
        if job.error:
            print(job.error)
        return

    prefix = f"gs://{args.bucket}/sft/{args.version}"
    job = client.tunings.tune(
        base_model=args.base_model,
        training_dataset=types.TuningDataset(gcs_uri=f"{prefix}/sft_train.jsonl"),
        config=types.CreateTuningJobConfig(
            tuned_model_display_name=f"tradingbud-trader-sft-{args.version}",
            epoch_count=args.epochs,
            validation_dataset=types.TuningValidationDataset(gcs_uri=f"{prefix}/sft_val.jsonl"),
        ),
    )
    print("started:", job.name)
    print("state:", job.state)


if __name__ == "__main__":
    main()
