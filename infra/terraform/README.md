# TradingFloor infrastructure (Terraform)

One state per environment, in a GCS bucket:

```
terraform init -backend-config="bucket=codetrend-personal-tradelab-tfstate" -backend-config="prefix=tradingbud/<env>"
terraform plan  -var-file=envs/<env>.tfvars
terraform apply -var-file=envs/<env>.tfvars
```

`env = "prod"` keeps the original resource names (`tradingbud`, `tradingbud-pg`,
dataset `tradingbud`); any other environment suffixes them
(`tradingbud-staging`, `tradingbud-staging-pg`, dataset `tradingbud_staging`).
Exactly one environment per project sets `manage_foundation = true` (APIs,
image registry, GitHub keyless deploys).

## What an environment contains

| File | Resources |
|---|---|
| `stack.tf` | runtime and workflow service accounts and roles; secrets (monitor token and DB password generated; master key and bootstrap invite added by hand); Cloud SQL PostgreSQL 16 with backups and point-in-time recovery; BigQuery dataset and event tables; Pub/Sub topic, BigQuery archive, push subscription with dead letters; Cloud Tasks queue; Model Armor template |
| `services.tf` | the main service and the private execution service (one image); the autopilot Cloud Workflow; the scheduler jobs (workflow every 15 min, monitor and candidates every minute, weekly summary) |
| `main.tf` | project foundation and GitHub Workload Identity Federation |

Monitoring (log metrics, uptime check, alert policies, dashboard) is set up
by `deploy/monitoring.py`. The BigQuery views come from
`deploy/bigquery/views.sql` (`deploy/bigquery/apply.py`).

## A new environment (dev, staging)

1. Copy `envs/staging.tfvars.example` to `envs/staging.tfvars` and fill it in.
2. `terraform apply -var-file=envs/staging.tfvars`.
3. Add the secret values by hand: `<name>-master-key` (generate one with the
   binary's sealer, e.g. run it locally once) and `<name>-bootstrap-invite`.
4. Deploy an image (`gcloud run deploy <name> --image …` and
   `<name>-execution`), connect a Capital.com demo account at
   `<public_url>/connect`, and point the BigQuery views at the dataset.

## Production

Production is managed by this code. Its state is in
`gs://codetrend-personal-tradelab-tfstate` (prefix `tradingbud/prod`,
versioned). It was imported on 2026-12-22, and `terraform plan` shows no
changes.

```
terraform init -backend-config="bucket=codetrend-personal-tradelab-tfstate" -backend-config="prefix=tradingbud/prod"
terraform plan -var-file=envs/prod.tfvars
```

Without application-default credentials, pass a gcloud token:
`GOOGLE_OAUTH_ACCESS_TOKEN=$(gcloud auth print-access-token)`.

Notes for production:

- `generate_secrets = false`: the monitor token and DB password are read
  from Secret Manager, not generated, and the state holds them. The bucket
  is private.
- The app's built-in defaults are production's resource names, so only
  other environments set them as environment variables.
- The deploy pipeline changes the images; Terraform ignores them.
- Cloud Workflows can't be imported. The workflow was re-created by
  Terraform from `deploy/workflows/autopilot.yaml`.
