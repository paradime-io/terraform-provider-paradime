# Paradime refuses dbt commands in a workspace with no Bolt warehouse connection.
resource "paradime_warehouse_connection" "production" {
  scope            = "SCHEDULER"
  environment_slug = "production"
  name             = "Snowflake"
  target_name      = "prod"
  threads          = 8

  snowflake = {
    account     = "xy12345.eu-west-1"
    role        = "TRANSFORMER"
    database    = "ANALYTICS"
    warehouse   = "TRANSFORMING"
    schema      = "DBT_PROD"
    username    = "PARADIME"
    private_key = var.snowflake_private_key
  }
}

variable "snowflake_private_key" {
  type      = string
  sensitive = true
}

# Builds every model each night at 02:00 London time.
resource "paradime_bolt_schedule" "nightly" {
  slug        = "nightly-build"
  name        = "Nightly build"
  environment = "production"
  schedule    = "0 2 * * *"
  timezone    = "Europe/London"
  commands    = ["dbt seed", "dbt build"]
  owner_email = "data-team@example.com"
  description = "Builds and tests every model."
  sla_seconds = 3600

  # Tells the team when a run fails or breaches its SLA.
  email_notifications = [
    { address = "data-team@example.com", events = ["failed", "sla"] },
  ]
  slack_notifications = [
    { channel = "#data-alerts", events = ["failed"] },
  ]

  depends_on = [paradime_warehouse_connection.production]
}

# Runs the exposures' models after each successful nightly build, and when a Trigger URL
# receives a request.
resource "paradime_bolt_schedule" "exposures" {
  slug               = "exposures"
  name               = "Exposures"
  environment        = "production"
  schedule           = "OFF"
  commands           = ["dbt build --select +exposure:*"]
  trigger_on_webhook = true

  trigger_after = {
    schedule_slug = paradime_bolt_schedule.nightly.slug
    on            = ["passed"]
  }

  depends_on = [paradime_warehouse_connection.production]
}
