# TradingBud

An automated trading system on Google Cloud. An ML champion (XGBoost plus rules)
trades one instrument on Capital.com, and a Gemini challenger competes with it,
reviews it and proposes improvements, under deterministic guardrails.

- [Architecture](docs/architecture.md)
- [Model selection](docs/model-selection.md)
- [Decision log](docs/decisions.md)

> Research system, not financial advice.

## Layout

```
cmd/api        Go: REST + SSE API
cmd/worker     Go: decision cycle and 1-minute position monitor
internal/      Go packages (config, logging, http)
db/migrations  Postgres schema
ml/            Python: evaluation, training, export from TradeLab
infra/         Terraform for Google Cloud
.github/       CI (tests) and deploy (release-please, Cloud Run)
```

## Run locally

```
docker compose up -d          # Postgres + Redis
cp .env.example .env
go run ./cmd/api              # http://localhost:8080/healthz
go test ./...

cd ml && pip install -e .[dev] && pytest
```

## Deploy

Every push to `main` runs CI, and release-please versions releases from
[Conventional Commits](https://www.conventionalcommits.org) (`feat:`, `fix:`).
`deploy.yml` builds the images, pushes them to Artifact Registry and deploys to
Cloud Run once the GCP variables are set. Run `terraform apply` in
`infra/terraform` and copy its `github_variables` output into the repo settings.
