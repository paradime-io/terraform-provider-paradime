# Invite a developer to the provider's workspace. Paradime emails the invitation.
resource "paradime_user" "ada" {
  email        = "ada@example.com"
  account_type = "DEVELOPER"
}

# With a company token, invite someone to another workspace.
resource "paradime_workspace" "sandbox" {
  name = "Sandbox"
}

resource "paradime_user" "grace" {
  workspace_uid = paradime_workspace.sandbox.id
  email         = "grace@example.com"
  account_type  = "ADMIN"
}
