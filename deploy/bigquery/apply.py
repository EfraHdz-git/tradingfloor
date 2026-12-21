"""Apply deploy/bigquery/views.sql to the tradingbud dataset.

Uses the gcloud login of whoever runs it (gcloud auth print-access-token) and
the BigQuery REST API; each statement runs as one query job. Idempotent.

    python deploy/bigquery/apply.py [--project codetrend-personal-tradelab]
"""

import argparse
import json
import pathlib
import shutil
import subprocess
import sys
import urllib.request


def token() -> str:
    gcloud = shutil.which("gcloud") or shutil.which("gcloud.cmd")
    if not gcloud:
        sys.exit("gcloud not found on PATH")
    return subprocess.run([gcloud, "auth", "print-access-token"], check=True, capture_output=True,
                          text=True).stdout.strip()


def run(project: str, tok: str, sql: str) -> None:
    body = json.dumps({"query": sql, "useLegacySql": False, "location": "us-central1"}).encode()
    req = urllib.request.Request(
        f"https://bigquery.googleapis.com/bigquery/v2/projects/{project}/queries", data=body,
        headers={"Authorization": f"Bearer {tok}", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req) as r:
            json.load(r)
    except urllib.error.HTTPError as e:
        raise SystemExit(f"failed: {sql[:80]}...\n{e.read().decode()[:500]}") from e


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--project", default="codetrend-personal-tradelab")
    args = ap.parse_args()
    text = (pathlib.Path(__file__).parent / "views.sql").read_text(encoding="utf-8")
    lines = [ln for ln in text.splitlines() if not ln.strip().startswith("--")]
    statements = [s.strip() for s in "\n".join(lines).split(";") if s.strip()]
    tok = token()
    for s in statements:
        run(args.project, tok, s)
        print("ok:", s.split("\n")[0][:90])


if __name__ == "__main__":
    main()
