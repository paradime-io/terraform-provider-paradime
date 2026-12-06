data "paradime_workspace" "this" {}

# Every workspace has a default Bolt environment: import it to manage it. In older
# workspaces it is the built-in `production`; in newer ones its slug is generated, and is
# the `default_bolt_environment` of paradime_workspace.
import {
  to = paradime_environment.production
  id = "production"
}

resource "paradime_environment" "production" {
  slug   = "production"
  type   = "SCHEDULER"
  name   = "Production"
  branch = "main"
}

# A Bolt environment for CI runs, on the workspace's branch and dbt version.
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"

  # An agent defers to it. If it is ever removed, Terraform then points the agent
  # elsewhere before deleting it, which Paradime requires.
  lifecycle {
    create_before_destroy = true
  }
}

# A DinoAI agent environment on another dbt version, deferring to the CI environment's
# latest run.
resource "paradime_environment" "review_agent" {
  slug                 = "review-agent"
  type                 = "AGENT"
  name                 = "Review agent"
  dbt_version          = data.paradime_workspace.this.supported_dbt_versions[0]
  defer_to_environment = paradime_environment.ci.slug
}
