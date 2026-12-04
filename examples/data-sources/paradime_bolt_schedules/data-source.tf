# The schedules created in the UI or through the API; YAML schedules are not listed.
data "paradime_bolt_schedules" "all" {}

output "suspended_schedules" {
  value = [for s in data.paradime_bolt_schedules.all.schedules : s.slug if s.suspended]
}
