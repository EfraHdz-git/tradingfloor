# Production (created with gcloud first; import before applying, see README.md).
project_id    = "codetrend-personal-tradelab"
env           = "prod"
image         = "us-central1-docker.pkg.dev/codetrend-personal-tradelab/tradingbud/tradingbud:latest"
public_url    = "https://tradingbud.codetrend.com"
domain        = "tradingbud.codetrend.com"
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
# While the site moves to tradingfloor.codetrend.com it answers on both
# addresses; new passkeys are made on the new one.
extra_env = {
  LITESTREAM_BUCKET = "codetrend-personal-tradelab-tradingbud-db"
  ALSO_URLS         = "https://tradingfloor.codetrend.com"
  PASSKEY_MOVE_TO   = "https://tradingfloor.codetrend.com"
}
# The repository is being renamed to tradingfloor; both names may deploy meanwhile.
github_repo       = "EfraHdz-git/tradingfloor"
github_repos_also = ["EfraHdz-git/tradingbud"]
domains_also      = ["tradingfloor.codetrend.com"]
