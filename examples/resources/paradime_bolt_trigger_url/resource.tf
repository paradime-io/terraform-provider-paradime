# A URL the CI pipeline calls to start the `hourly` schedule. A Trigger URL can start a
# schedule defined in paradime_schedules.yml, or one managed with paradime_bolt_schedule.
resource "paradime_bolt_trigger_url" "ci" {
  schedule_slug = "hourly"
  name          = "GitHub Actions"

  # Change the value to give the URL a new secret; the URL stays.
  rotate_when_changed = {
    rotated_on = "2026-12-01"
  }
}

output "trigger_url" {
  value = paradime_bolt_trigger_url.ci.url
}

output "trigger_url_secret" {
  value     = paradime_bolt_trigger_url.ci.secret
  sensitive = true
}
