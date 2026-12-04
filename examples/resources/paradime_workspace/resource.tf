# A workspace, set up with Terraform. Needs a company token (prdm_cmp_...).
resource "paradime_workspace" "analytics" {
  name                = "Marketing analytics"
  dbt_partial_parsing = true
  default_branch      = "main"
}

# A Bolt environment in it: give the workspace's id to the resources that go in it.
resource "paradime_environment" "staging" {
  workspace_uid = paradime_workspace.analytics.id
  slug          = "staging"
  type          = "SCHEDULER"
  name          = "Staging"
}

# Its default Bolt environment's warehouse connection.
resource "paradime_warehouse_connection" "production" {
  workspace_uid    = paradime_workspace.analytics.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.analytics.default_bolt_environment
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
