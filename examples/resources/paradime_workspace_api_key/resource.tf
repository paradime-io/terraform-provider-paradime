# A key for the provider's workspace that reads its users.
resource "paradime_workspace_api_key" "audit" {
  name              = "user audit"
  capability_groups = ["VIEW_USERS_ADMIN"]
  expires_at        = "2030-01-01T00:00:00Z"
}

output "audit_token" {
  value     = paradime_workspace_api_key.audit.token
  sensitive = true
}
