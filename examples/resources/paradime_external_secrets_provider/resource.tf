# Let Paradime read secrets from AWS Secrets Manager, through a role. Paradime reads
# test_reference with these credentials before saving them.
resource "paradime_external_secrets_provider" "aws" {
  aws = {
    access_key_id     = "AKIAIOSFODNN7EXAMPLE"
    secret_access_key = var.aws_secret_access_key
    role_arn          = "arn:aws:iam::123456789012:role/paradime-secrets-reader"
    region            = "eu-west-1"
  }
  test_reference = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:paradime/dbt-cloud"
}

# Warehouse connection secrets and environment variable values can then be references to
# its secrets. depends_on makes Terraform save the provider first.
resource "paradime_environment_variable" "dbt_cloud_token" {
  name       = "DBT_CLOUD_TOKEN"
  value      = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:paradime/dbt-cloud#token"
  depends_on = [paradime_external_secrets_provider.aws]
}

variable "aws_secret_access_key" {
  type      = string
  sensitive = true
}
