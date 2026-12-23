# The two Cloud Run services (one image), the autopilot workflow and the jobs.

locals {
  sql_connection = google_sql_database_instance.pg.connection_name
  # The app's built-in defaults are production's names, so production sets
  # only what differs; another environment names its own resources.
  common_env = merge({
    PUBLIC_URL  = var.public_url
    DB_INSTANCE = local.sql_connection
    }, var.env == "prod" ? {} : {
    GCP_PROJECT       = var.project_id
    BIGQUERY_DATASET  = local.dataset
    EVENTS_TOPIC      = google_pubsub_topic.events.name
    TASKS_QUEUE       = google_cloud_tasks_queue.reviews.name
    AI_ARMOR_TEMPLATE = google_model_armor_template.gateway.id
  })
  anthropic_env = var.anthropic_federation.rule_id == "" ? {} : {
    ANTHROPIC_FEDERATION_RULE_ID = var.anthropic_federation.rule_id
    ANTHROPIC_ORGANIZATION_ID    = var.anthropic_federation.organization_id
    ANTHROPIC_SERVICE_ACCOUNT_ID = var.anthropic_federation.service_account
    ANTHROPIC_WORKSPACE_ID       = var.anthropic_federation.workspace_id
  }
}

# The execution service: the only component that writes to Capital.com.
resource "google_cloud_run_v2_service" "execution" {
  name                = "${local.name}-execution"
  location            = var.region
  ingress             = "INGRESS_TRAFFIC_ALL"
  deletion_protection = var.env == "prod"
  template {
    service_account = google_service_account.run.email
    timeout         = "120s"
    scaling {
      min_instance_count = 0
      max_instance_count = 2
    }
    containers {
      image = var.image
      resources {
        limits            = { cpu = "1", memory = "512Mi" }
        cpu_idle          = true
        startup_cpu_boost = true
      }
      dynamic "env" {
        for_each = merge(local.common_env, { MODE = "execution", TRADINGBUD_ENV = "cloud" })
        content {
          name  = env.key
          value = env.value
        }
      }
      env {
        name = "DB_PASSWORD"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.s["db-password"].secret_id
            version = "latest"
          }
        }
      }
      env {
        name = "TRADINGBUD_MASTER_KEY"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.s["master-key"].secret_id
            version = "latest"
          }
        }
      }
    }
  }
  lifecycle {
    ignore_changes = [template[0].containers[0].image, client, client_version]
  }
}

# Only the main service may call the execution service.
resource "google_cloud_run_v2_service_iam_member" "main_calls_execution" {
  name     = google_cloud_run_v2_service.execution.name
  location = var.region
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.run.email}"
}

resource "google_cloud_run_v2_service" "main" {
  name                = local.name
  location            = var.region
  ingress             = "INGRESS_TRAFFIC_ALL"
  deletion_protection = var.env == "prod"
  # Public: OAuth, passkeys and the MCP endpoint do their own authentication.
  # (The invoker check is off instead of an allUsers grant, which the
  # organization's sharing policy does not allow.)
  invoker_iam_disabled = true
  template {
    service_account       = google_service_account.run.email
    timeout               = "900s"
    execution_environment = "EXECUTION_ENVIRONMENT_GEN2"
    scaling {
      min_instance_count = var.min_instances
      max_instance_count = 1
    }
    containers {
      image = var.image
      resources {
        limits            = { cpu = "1", memory = "512Mi" }
        cpu_idle          = true
        startup_cpu_boost = true
      }
      dynamic "env" {
        for_each = merge(local.common_env, local.anthropic_env, var.extra_env, {
          EXECUTION_URL        = google_cloud_run_v2_service.execution.uri
          MODEL_ARMOR_TEMPLATE = google_model_armor_template.untrusted.id
        })
        content {
          name  = env.key
          value = env.value
        }
      }
      dynamic "env" {
        for_each = {
          DB_PASSWORD           = "db-password"
          TRADINGBUD_MASTER_KEY = "master-key"
          MONITOR_TOKEN         = "monitor-token"
          BOOTSTRAP_INVITE      = "bootstrap-invite"
        }
        content {
          name = env.key
          value_source {
            secret_key_ref {
              secret  = google_secret_manager_secret.s[env.value].secret_id
              version = "latest"
            }
          }
        }
      }
      dynamic "env" {
        for_each = var.openai_key_secret == "" ? {} : { OPENAI_API_KEY = var.openai_key_secret }
        content {
          name = env.key
          value_source {
            secret_key_ref {
              secret  = env.value
              version = "latest"
            }
          }
        }
      }
    }
  }
  lifecycle {
    ignore_changes = [template[0].containers[0].image, client, client_version, build_config]
  }
}

resource "google_cloud_run_domain_mapping" "main" {
  for_each = toset(compact(concat([var.domain], var.domains_also)))
  name     = each.value
  location = var.region
  metadata {
    namespace = var.project_id
  }
  spec {
    route_name = google_cloud_run_v2_service.main.name
  }
  lifecycle {
    ignore_changes = [spec[0].certificate_mode, spec[0].force_override, metadata]
  }
}

# --- Orchestration: the autopilot pass as a Cloud Workflow ---

resource "google_workflows_workflow" "autopilot" {
  name            = "${local.name}-autopilot"
  region          = var.region
  service_account = google_service_account.workflows.id
  source_contents = replace(replace(file("${path.module}/../../deploy/workflows/autopilot.yaml"),
    "https://tradingfloor.codetrend.com", var.public_url),
  "tradingbud-monitor-token", google_secret_manager_secret.s["monitor-token"].secret_id)
}

# --- Jobs ---

resource "google_cloud_scheduler_job" "autopilot" {
  name             = "${local.name}-autopilot"
  region           = var.region
  schedule         = "*/15 * * * *"
  time_zone        = "UTC"
  attempt_deadline = "60s"
  http_target {
    http_method = "POST"
    uri         = "https://workflowexecutions.googleapis.com/v1/${google_workflows_workflow.autopilot.id}/executions"
    body        = base64encode("{}")
    oauth_token {
      service_account_email = google_service_account.workflows.email
      scope                 = "https://www.googleapis.com/auth/cloud-platform"
    }
  }
  retry_config {
    retry_count = 0
  }
  lifecycle {
    ignore_changes = [http_target[0].headers] # Google adds its own
  }
}

resource "google_cloud_scheduler_job" "internal" {
  for_each = {
    monitor    = { schedule = "* * * * *", path = "/internal/monitor", tz = "UTC", deadline = "60s", about = "TradingBud alert monitor (every minute)", json = true }
    candidates = { schedule = "* * * * *", path = "/internal/candidates", tz = "UTC", deadline = "300s", about = null, json = false }
    weekly     = { schedule = "0 18 * * 0", path = "/internal/weekly", tz = "America/Mexico_City", deadline = "120s", about = "TradingBud weekly summary (Sundays 18:00 Mexico City)", json = true }
  }
  description      = each.value.about
  name             = "${local.name}-${each.key}"
  region           = var.region
  schedule         = each.value.schedule
  time_zone        = each.value.tz
  attempt_deadline = each.value.deadline
  http_target {
    http_method = "POST"
    uri         = "${var.public_url}${each.value.path}"
    body        = each.value.json ? base64encode("{}") : null
    headers = merge({ Authorization = "Bearer ${local.monitor_token}" },
    each.value.json ? { "Content-Type" = "application/json" } : {})
  }
  retry_config {
    retry_count = 0
  }
}

output "services" {
  value = {
    main      = google_cloud_run_v2_service.main.uri
    execution = google_cloud_run_v2_service.execution.uri
    database  = local.sql_connection
    dataset   = local.dataset
    workflow  = google_workflows_workflow.autopilot.name
  }
}
