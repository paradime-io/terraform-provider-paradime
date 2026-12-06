data "paradime_environments" "bolt" {
  type = "SCHEDULER"
}

output "bolt_environment_slugs" {
  value = data.paradime_environments.bolt.environments[*].slug
}
