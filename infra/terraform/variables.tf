variable "project_id" {
  type = string
}

variable "region" {
  type    = string
  default = "us-central1"
}

variable "env" {
  description = "Environment name. prod keeps the original resource names; any other value (dev, staging) suffixes them."
  type        = string
  default     = "prod"
}

variable "manage_foundation" {
  description = "Create the project-level foundation (APIs, image registry, GitHub keyless deploys). True for exactly one environment per project."
  type        = bool
  default     = true
}

variable "github_repos_also" {
  description = "Other repository names trusted to deploy (while the repository is renamed)."
  type        = list(string)
  default     = []
}

variable "domains_also" {
  description = "Other custom domains mapped to the main service (while the site moves to a new address)."
  type        = list(string)
  default     = []
}

variable "github_repo" {
  type    = string
  default = "EfraHdz-git/tradingbud"
}

variable "image" {
  description = "Container image for both services; the deploy pipeline updates it afterwards (Terraform ignores later changes)."
  type        = string
}

variable "public_url" {
  description = "Public URL of the main service, e.g. https://tradingfloor.codetrend.com (staging: its run.app URL or a subdomain)."
  type        = string
}

variable "domain" {
  description = "Custom domain to map to the main service (empty: none)."
  type        = string
  default     = ""
}

variable "db_tier" {
  type    = string
  default = "db-f1-micro"
}

variable "min_instances" {
  description = "Main service minimum instances (1 keeps the every-minute monitor warm)."
  type        = number
  default     = 1
}

variable "anthropic_federation" {
  description = "Claude workload identity federation ids (not secrets). Empty rule_id: Claude team disabled."
  type = object({
    rule_id         = string
    organization_id = string
    service_account = string
    workspace_id    = string
  })
  default = { rule_id = "", organization_id = "", service_account = "", workspace_id = "" }
}

variable "openai_key_secret" {
  description = "Secret Manager secret holding the OpenAI API key (created by hand; empty: OpenAI team disabled)."
  type        = string
  default     = ""
}

variable "alert_email" {
  type    = string
  default = ""
}

variable "generate_secrets" {
  description = "Generate the monitor token and DB password (new environments). false: use the values already in Secret Manager (production)."
  type        = bool
  default     = true
}

variable "extra_env" {
  description = "Extra environment variables for the main service."
  type        = map(string)
  default     = {}
}
