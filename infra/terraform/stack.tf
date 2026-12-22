# One TradingBud environment: identities, secrets, database, analytics,
# events, AI security, the two Cloud Run services, orchestration and jobs.

# --- Identities ---

resource "google_service_account" "run" {
  account_id   = local.run_sa
  display_name = var.env == "prod" ? "TradingBud Cloud Run" : "TradingBud ${var.env} runtime"
}

resource "google_service_account" "workflows" {
  account_id   = "${local.name}-workflows"
  display_name = var.env == "prod" ? "TradingBud autopilot workflow" : "TradingBud ${var.env} autopilot workflow"
}

resource "google_project_iam_member" "run_roles" {
  for_each = toset([
    "roles/aiplatform.user", # Gemini on Vertex AI
    "roles/modelarmor.user", # screening every model call
    "roles/cloudsql.client", # Cloud SQL connector
    "roles/cloudtrace.agent",
    "roles/telemetry.tracesWriter", # OTLP traces
    "roles/bigquery.jobUser",
    "roles/cloudtasks.enqueuer", # delayed candidate reviews
  ])
  project = var.project_id
  role    = each.value
  member  = "serviceAccount:${google_service_account.run.email}"
}

resource "google_project_iam_member" "workflows_roles" {
  for_each = toset(["roles/logging.logWriter", "roles/workflows.invoker"])
  project  = var.project_id
  role     = each.value
  member   = "serviceAccount:${google_service_account.workflows.email}"
}

# The deployer deploys as the runtime identity.
resource "google_service_account_iam_member" "deployer_acts_as_run" {
  count              = var.manage_foundation ? 1 : 0
  service_account_id = google_service_account.run.name
  role               = "roles/iam.serviceAccountUser"
  member             = "serviceAccount:${google_service_account.deployer[0].email}"
}

# --- Secrets (values for the master key and invite are added by hand) ---

# A new environment generates its monitor token and DB password; production
# keeps the values it already has (generate_secrets = false reads them).
resource "random_password" "monitor_token" {
  count   = var.generate_secrets ? 1 : 0
  length  = 48
  special = false
}

resource "random_password" "db" {
  count   = var.generate_secrets ? 1 : 0
  length  = 40
  special = false
}

data "google_secret_manager_secret_version" "existing" {
  for_each = var.generate_secrets ? toset([]) : toset(["monitor-token", "db-password"])
  secret   = "${local.name}-${each.value}"
}

locals {
  monitor_token = var.generate_secrets ? random_password.monitor_token[0].result : trimspace(data.google_secret_manager_secret_version.existing["monitor-token"].secret_data)
  db_password   = var.generate_secrets ? random_password.db[0].result : trimspace(data.google_secret_manager_secret_version.existing["db-password"].secret_data)
}

resource "google_secret_manager_secret" "s" {
  for_each  = toset(["master-key", "bootstrap-invite", "monitor-token", "db-password"])
  secret_id = "${local.name}-${each.value}"
  replication {
    user_managed {
      replicas {
        location = var.region
      }
    }
  }
}

resource "google_secret_manager_secret_version" "monitor_token" {
  count       = var.generate_secrets ? 1 : 0
  secret      = google_secret_manager_secret.s["monitor-token"].id
  secret_data = local.monitor_token
}

resource "google_secret_manager_secret_version" "db_password" {
  count       = var.generate_secrets ? 1 : 0
  secret      = google_secret_manager_secret.s["db-password"].id
  secret_data = local.db_password
}

resource "google_secret_manager_secret_iam_member" "run_reads" {
  for_each  = google_secret_manager_secret.s
  secret_id = each.value.id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.run.email}"
}

resource "google_secret_manager_secret_iam_member" "workflow_reads_token" {
  secret_id = google_secret_manager_secret.s["monitor-token"].id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.workflows.email}"
}

resource "google_secret_manager_secret_iam_member" "run_reads_openai" {
  count     = var.openai_key_secret == "" ? 0 : 1
  secret_id = var.openai_key_secret
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.run.email}"
}

# --- Database: Cloud SQL PostgreSQL (backups and point-in-time recovery) ---

resource "google_sql_database_instance" "pg" {
  name             = var.env == "prod" ? "tradingbud-pg" : "${local.name}-pg"
  database_version = "POSTGRES_16"
  region           = var.region
  settings {
    edition                     = "ENTERPRISE"
    enable_dataplex_integration = true
    tier                        = var.db_tier
    disk_type                   = "PD_SSD"
    disk_size                   = 10
    disk_autoresize             = true
    availability_type           = "ZONAL"
    backup_configuration {
      enabled                        = true
      start_time                     = "08:00"
      point_in_time_recovery_enabled = true
      backup_retention_settings {
        retained_backups = 7
      }
    }
    maintenance_window {
      day  = 6
      hour = 9
    }
    database_flags {
      name  = "cloudsql.iam_authentication"
      value = "on"
    }
  }
  deletion_protection = true
}

resource "google_sql_database" "app" {
  name     = "tradingbud"
  instance = google_sql_database_instance.pg.name
}

resource "google_sql_user" "app" {
  name     = "tradingbud"
  instance = google_sql_database_instance.pg.name
  password = local.db_password
  lifecycle {
    ignore_changes = [password]
  }
}

# --- Analytics: BigQuery (the app creates its tables; Pub/Sub archives events) ---

resource "google_bigquery_dataset" "analytics" {
  dataset_id  = local.dataset
  location    = var.region
  description = "TradingBud analytics: model calls, rounds, proposals, executions, risk checks (append-only versions)"
}

resource "google_bigquery_dataset_iam_member" "run_writes" {
  dataset_id = google_bigquery_dataset.analytics.dataset_id
  role       = "roles/bigquery.dataEditor"
  member     = "serviceAccount:${google_service_account.run.email}"
}

resource "google_bigquery_dataset_iam_member" "pubsub_writes" {
  dataset_id = google_bigquery_dataset.analytics.dataset_id
  role       = "roles/bigquery.dataEditor"
  member     = "serviceAccount:${local.pubsub_agent}"
}

resource "google_bigquery_table" "events" {
  for_each            = toset(["events", "events_dlq"])
  dataset_id          = google_bigquery_dataset.analytics.dataset_id
  table_id            = each.value
  deletion_protection = true
  time_partitioning {
    type  = "DAY"
    field = "publish_time"
  }
  schema = jsonencode([
    { name = "subscription_name", type = "STRING" },
    { name = "message_id", type = "STRING" },
    { name = "publish_time", type = "TIMESTAMP" },
    { name = "data", type = "STRING" },
    { name = "attributes", type = "STRING" },
  ])
}

# --- Events: Pub/Sub with a BigQuery archive, a push consumer and dead letters ---

resource "google_pubsub_topic" "events" {
  name                       = "${local.name}-events"
  message_retention_duration = "604800s"
}

resource "google_pubsub_topic" "dlq" {
  name                       = "${local.name}-events-dlq"
  message_retention_duration = "604800s"
}

resource "google_pubsub_topic_iam_member" "run_publishes" {
  topic  = google_pubsub_topic.events.id
  role   = "roles/pubsub.publisher"
  member = "serviceAccount:${google_service_account.run.email}"
}

resource "google_pubsub_topic_iam_member" "agent_dead_letters" {
  topic  = google_pubsub_topic.dlq.id
  role   = "roles/pubsub.publisher"
  member = "serviceAccount:${local.pubsub_agent}"
}

resource "google_pubsub_subscription" "archive" {
  name  = "${local.name}-events-bq"
  topic = google_pubsub_topic.events.id
  bigquery_config {
    table          = "${var.project_id}:${google_bigquery_dataset.analytics.dataset_id}.${google_bigquery_table.events["events"].table_id}"
    write_metadata = true
  }
  depends_on = [google_bigquery_dataset_iam_member.pubsub_writes]
}

resource "google_pubsub_subscription" "dlq_archive" {
  name  = "${local.name}-events-dlq-bq"
  topic = google_pubsub_topic.dlq.id
  bigquery_config {
    table          = "${var.project_id}:${google_bigquery_dataset.analytics.dataset_id}.${google_bigquery_table.events["events_dlq"].table_id}"
    write_metadata = true
  }
  depends_on = [google_bigquery_dataset_iam_member.pubsub_writes]
}

resource "google_pubsub_subscription" "push" {
  name                 = "${local.name}-events-push"
  topic                = google_pubsub_topic.events.id
  ack_deadline_seconds = 60
  filter               = "attributes.type = \"security.violation.detected\" OR attributes.type = \"trade.execution.reconciliation_required\" OR attributes.type = \"budget.threshold.reached\""
  push_config {
    push_endpoint = "${var.public_url}/internal/events?token=${local.monitor_token}"
  }
  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.dlq.id
    max_delivery_attempts = 5
  }
  retry_policy {
    minimum_backoff = "10s"
    maximum_backoff = "300s"
  }
}

resource "google_pubsub_subscription_iam_member" "agent_acks_dead_letters" {
  subscription = google_pubsub_subscription.push.id
  role         = "roles/pubsub.subscriber"
  member       = "serviceAccount:${local.pubsub_agent}"
}

# --- Delayed work: Cloud Tasks ---

resource "google_cloud_tasks_queue" "reviews" {
  name     = "${local.name}-reviews"
  location = var.region
  rate_limits {
    max_dispatches_per_second = 2
  }
  retry_config {
    max_attempts = 3
    min_backoff  = "30s"
  }
}

# --- AI security: Model Armor template for every model call ---

resource "google_model_armor_template" "gateway" {
  location    = var.region
  template_id = "${local.name}-gateway-v1"
  filter_config {
    pi_and_jailbreak_filter_settings {
      filter_enforcement = "ENABLED"
      confidence_level   = "MEDIUM_AND_ABOVE"
    }
    malicious_uri_filter_settings {
      filter_enforcement = "ENABLED"
    }
    sdp_settings {
      basic_config {
        filter_enforcement = "ENABLED"
      }
    }
    rai_settings {
      rai_filters {
        filter_type      = "DANGEROUS"
        confidence_level = "HIGH"
      }
      rai_filters {
        filter_type      = "HARASSMENT"
        confidence_level = "HIGH"
      }
      rai_filters {
        filter_type      = "HATE_SPEECH"
        confidence_level = "HIGH"
      }
      rai_filters {
        filter_type      = "SEXUALLY_EXPLICIT"
        confidence_level = "HIGH"
      }
    }
  }
}

# Model Armor template for untrusted outside text (news, web pages) before
# it reaches a model.
resource "google_model_armor_template" "untrusted" {
  location    = var.region
  template_id = "${local.name}-untrusted"
  filter_config {
    pi_and_jailbreak_filter_settings {
      filter_enforcement = "ENABLED"
      confidence_level   = "LOW_AND_ABOVE"
    }
    malicious_uri_filter_settings {
      filter_enforcement = "ENABLED"
    }
  }
}
