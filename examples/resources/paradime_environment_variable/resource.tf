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

# A secret, as an external-secret reference: Paradime reads it from AWS Secrets Manager
# when Bolt runs, so the value stays out of the Terraform state.
resource "paradime_environment_variable" "dbt_cloud_token" {
  environment_slug = "production"
  name             = "DBT_CLOUD_TOKEN"
  value            = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:paradime/dbt-cloud#token"
}
