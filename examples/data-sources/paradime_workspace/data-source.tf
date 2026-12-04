data "paradime_workspace" "this" {}

output "dbt_version" {
  value = data.paradime_workspace.this.dbt_version
}
