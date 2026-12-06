terraform {
  required_providers {
    paradime = {
      source = "paradime-io/paradime"
    }
    github = {
      source = "integrations/github"
    }
  }
}

provider "github" {
  owner = "acme"
}

# The workspace's deploy key. Reading it creates the first one.
resource "paradime_git_deploy_key" "this" {}

# Add it to the repository. Paradime clones with it, and the Code IDE pushes with it.
resource "github_repository_deploy_key" "paradime" {
  title      = "Paradime"
  repository = "analytics"
  key        = paradime_git_deploy_key.this.public_key
  read_only  = false
}

# Connect the repository. The apply waits while Paradime clones it, and fails with
# Paradime's reason if it can't.
resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }

  depends_on = [github_repository_deploy_key.paradime]
}

output "repository_state" {
  value = paradime_git_repository.this.state
}
