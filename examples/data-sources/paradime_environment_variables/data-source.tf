# The names of the workspace's own variables.
data "paradime_environment_variables" "workspace" {}

# The names of the production environment's variables.
data "paradime_environment_variables" "production" {
  environment_slug = "production"
}

output "production_variable_names" {
  value = data.paradime_environment_variables.production.names
}
