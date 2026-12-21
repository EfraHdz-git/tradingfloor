# TradingBud infrastructure (Terraform)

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

## Importing production

Production was created with gcloud before this code existed. To manage it with
Terraform, import each resource into the prod state before the first apply,
for example:

```
terraform import -var-file=envs/prod.tfvars google_sql_database_instance.pg projects/codetrend-personal-tradelab/instances/tradingbud-pg
terraform import -var-file=envs/prod.tfvars google_cloud_run_v2_service.main projects/codetrend-personal-tradelab/locations/us-central1/services/tradingbud
terraform import -var-file=envs/prod.tfvars google_cloud_run_v2_service.execution projects/codetrend-personal-tradelab/locations/us-central1/services/tradingbud-execution
terraform import -var-file=envs/prod.tfvars google_pubsub_topic.events projects/codetrend-personal-tradelab/topics/tradingbud-events
…
```

then `terraform plan` must show no destructive changes before applying. The
generated secrets (monitor token, DB password) differ from production's
existing ones, so for prod import their secret containers and leave the
versions out of the plan (or `terraform state rm` the version resources).
