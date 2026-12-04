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

resource "paradime_git_deploy_key" "this" {
  # Change it to replace the key with a new one. The GitHub deploy key below then
  # replaces the old key with the new one in the same apply.
  rotation_trigger = "2026-12"
}

resource "github_repository_deploy_key" "paradime" {
  title      = "Paradime"
  repository = "analytics"
  key        = paradime_git_deploy_key.this.public_key
  read_only  = false
}
