# TradingBud on Google Cloud, as code. One state per environment:
#
#   terraform init -backend-config="bucket=<project>-tfstate" -backend-config="prefix=tradingbud/<env>"
#   terraform apply -var-file=envs/<env>.tfvars
#
# Production was first created with gcloud; this code describes the same
# stack (see README.md for importing it). A new environment (dev, staging)
# is created from scratch with manage_foundation = false.

terraform {
  required_version = ">= 1.9"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 6.0"
    }
    random = {
      source  = "hashicorp/random"
      version = ">= 3.6"
    }
  }
  backend "gcs" {}
}

provider "google" {
  project = var.project_id
  region  = var.region
}

data "google_project" "this" {}

locals {
  # prod keeps the original names; other environments get a suffix.
  name         = var.env == "prod" ? "tradingbud" : "tradingbud-${var.env}"
  dataset      = var.env == "prod" ? "tradingbud" : "tradingbud_${var.env}"
  run_sa       = "${local.name}-run"
  pubsub_agent = "service-${data.google_project.this.number}@gcp-sa-pubsub.iam.gserviceaccount.com"
  apis = [
    "run.googleapis.com",
    "artifactregistry.googleapis.com",
    "sqladmin.googleapis.com",
    "secretmanager.googleapis.com",
    "aiplatform.googleapis.com",
    "modelarmor.googleapis.com",
    "bigquery.googleapis.com",
    "pubsub.googleapis.com",
    "cloudtasks.googleapis.com",
    "workflows.googleapis.com",
    "workflowexecutions.googleapis.com",
    "cloudscheduler.googleapis.com",
    "cloudtrace.googleapis.com",
    "telemetry.googleapis.com",
    "iamcredentials.googleapis.com",
    "monitoring.googleapis.com",
    "logging.googleapis.com",
  ]
}

# --- Project foundation (one environment per project manages it) ---

resource "google_project_service" "apis" {
  for_each           = var.manage_foundation ? toset(local.apis) : toset([])
  service            = each.value
  disable_on_destroy = false
}

resource "google_artifact_registry_repository" "images" {
  count         = var.manage_foundation ? 1 : 0
  repository_id = "tradingbud"
  format        = "DOCKER"
  location      = var.region
  description   = "TradingBud images"
  depends_on    = [google_project_service.apis]
}

# GitHub Actions deploys via Workload Identity Federation (no JSON keys).
resource "google_service_account" "deployer" {
  count        = var.manage_foundation ? 1 : 0
  account_id   = "tradingbud-deployer"
  display_name = "TradingBud GitHub deployer"
}

resource "google_iam_workload_identity_pool" "github" {
  count                     = var.manage_foundation ? 1 : 0
  workload_identity_pool_id = "github"
  display_name              = "GitHub"
}

resource "google_iam_workload_identity_pool_provider" "github" {
  count                              = var.manage_foundation ? 1 : 0
  workload_identity_pool_id          = google_iam_workload_identity_pool.github[0].workload_identity_pool_id
  workload_identity_pool_provider_id = "tradingbud"
  attribute_mapping = {
    "google.subject"       = "assertion.sub"
    "attribute.repository" = "assertion.repository"
    "attribute.ref"        = "assertion.ref"
  }
  # Only this repository's main branch can assume the deployer.
  attribute_condition = length(var.github_repos_also) == 0 ? "assertion.repository=='${var.github_repo}' && assertion.ref=='refs/heads/main'" : "assertion.repository in [${join(", ", formatlist("'%s'", concat(var.github_repos_also, [var.github_repo])))}] && assertion.ref=='refs/heads/main'"
  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account_iam_member" "github_impersonation" {
  for_each           = var.manage_foundation ? toset(concat([var.github_repo], var.github_repos_also)) : toset([])
  service_account_id = google_service_account.deployer[0].name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github[0].name}/attribute.repository/${each.value}"
}

resource "google_project_iam_member" "deployer_roles" {
  for_each = var.manage_foundation ? toset(["roles/run.developer"]) : toset([])
  project  = var.project_id
  role     = each.value
  member   = "serviceAccount:${google_service_account.deployer[0].email}"
}

# The deployer pushes images to this repository only.
resource "google_artifact_registry_repository_iam_member" "deployer_pushes" {
  count      = var.manage_foundation ? 1 : 0
  location   = var.region
  repository = google_artifact_registry_repository.images[0].name
  role       = "roles/artifactregistry.writer"
  member     = "serviceAccount:${google_service_account.deployer[0].email}"
}

output "github_variables" {
  description = "GitHub repository variables for deploy.yml"
  value = var.manage_foundation ? {
    GCP_PROJECT_ID   = var.project_id
    GCP_REGION       = var.region
    GCP_WIF_PROVIDER = google_iam_workload_identity_pool_provider.github[0].name
    GCP_DEPLOY_SA    = google_service_account.deployer[0].email
  } : null
}
