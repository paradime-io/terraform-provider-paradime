data "paradime_workspace" "this" {}

# The Bolt connection of the production environment. Paradime tests it before saving it.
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

# A second connection of the same environment, on BigQuery.
resource "paradime_warehouse_connection" "bigquery" {
  scope            = "SCHEDULER"
  environment_slug = "production"
  connection_id    = "bigquery"
  name             = "BigQuery"
  target_name      = "prod_bq"
  threads          = 4

  bigquery = {
    connection_type      = "SERVICE_ACCOUNT"
    location             = "EU"
    dataset_name         = "dbt_prod"
    service_account_json = var.bigquery_service_account_json
  }
}

# The part of the Code IDE connection every user shares. Each user enters their own
# role, database, user and key in their IDE onboarding.
resource "paradime_warehouse_connection" "development" {
  scope       = "DEVELOPMENT_SHARED"
  name        = "Snowflake"
  target_name = "dev"

  snowflake = {
    account = "xy12345.eu-west-1"
  }
}

variable "snowflake_private_key" {
  type      = string
  sensitive = true
}

variable "bigquery_service_account_json" {
  type      = string
  sensitive = true
}
