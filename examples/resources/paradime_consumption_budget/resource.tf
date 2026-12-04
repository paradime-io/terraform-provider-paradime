data "paradime_workspace" "this" {}

# The workspace as a whole: needs a company token granted the workspace.
resource "paradime_consumption_budget" "workspace" {
  scope             = "WORKSPACE"
  workspace_uid     = data.paradime_workspace.this.uid
  monthly_allowance = 100000
}

# Every DinoAI agent of the provider's workspace together.
resource "paradime_consumption_budget" "agents" {
  scope             = "ALL_AGENTS"
  monthly_allowance = 50000
}

# One agent, by the slug its runs name it by. It need not be defined yet.
resource "paradime_consumption_budget" "triage" {
  scope             = "AGENT"
  agent_slug        = "triage"
  monthly_allowance = 5000
}

# The whole company: needs a company token granted every workspace of the company.
resource "paradime_consumption_budget" "company" {
  scope             = "PLATFORM"
  monthly_allowance = 1000000
}
