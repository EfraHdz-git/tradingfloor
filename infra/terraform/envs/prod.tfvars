# Production (created with gcloud first; import before applying, see README.md).
project_id    = "codetrend-personal-tradelab"
env           = "prod"
image         = "us-central1-docker.pkg.dev/codetrend-personal-tradelab/tradingbud/tradingbud:latest"
public_url    = "https://tradingfloor.codetrend.com"
domain        = "tradingfloor.codetrend.com"
min_instances = 1
anthropic_federation = {
  rule_id         = "fdrl_0137Ci4NJTvFJFB51hP2uEcz"
  organization_id = "dc1a2995-3911-8028-8000-05b9f36b461f"
  service_account = "svac_01CzQtEWK8T9PUjWx6iThAz4"
  workspace_id    = "wrkspc_01H4obGFN2JRMAN89kCEuKNm"
}
openai_key_secret = "tradingbud-openai-key"
generate_secrets  = false
# Kept from the SQLite days (read only for a one-time restore).
# Kept from the SQLite days (read only for a one-time restore).
extra_env = { LITESTREAM_BUCKET = "codetrend-personal-tradelab-tradingbud-db" }
# The site moved to tradingfloor.codetrend.com on 2026-12-23 (the old
# tradingbud address was retired the same day).
github_repo = "EfraHdz-git/tradingfloor"
