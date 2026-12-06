data "paradime_environment" "production" {
  slug = "production"
}

output "production_branch" {
  value = data.paradime_environment.production.branch
}
