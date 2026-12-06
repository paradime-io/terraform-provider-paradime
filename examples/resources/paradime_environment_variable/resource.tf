# A variable of the workspace: every environment, schedule, agent and editor sees it.
resource "paradime_environment_variable" "snowflake_role" {
  name  = "SNOWFLAKE_ROLE"
  value = "TRANSFORMER"
}

# A variable of the production Bolt environment, which overrides the workspace's.
resource "paradime_environment_variable" "production_role" {
  environment_slug = "production"
  name             = "SNOWFLAKE_ROLE"
  value            = "TRANSFORMER_PROD"
}

