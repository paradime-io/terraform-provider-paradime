# Every workspace has a built-in `production` Bolt environment: import it to manage it.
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

# A DinoAI agent environment that defers to the CI environment's latest run.
resource "paradime_environment" "review_agent" {
  slug                 = "review-agent"
  type                 = "AGENT"
  name                 = "Review agent"
  dbt_version          = "1.10-latest"
  defer_to_environment = paradime_environment.ci.slug
}
