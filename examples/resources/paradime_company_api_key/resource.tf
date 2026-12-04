data "paradime_workspace" "this" {}

# A company key for CI that reads usage and manages users. Needs a company token.
resource "paradime_company_api_key" "ci" {
  name              = "ci"
  capability_groups = ["VIEW_USAGE", "MANAGE_USERS_ADMIN"]
  workspace_uids    = [data.paradime_workspace.this.uid]
  expires_at        = "2030-01-01T00:00:00Z"
}

# The token is in the state, and only there: hand it on, for instance to a CI secret.
output "ci_token" {
  value     = paradime_company_api_key.ci.token
  sensitive = true
}
