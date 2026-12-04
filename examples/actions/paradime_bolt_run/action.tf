# Builds the models tagged for release. Paradime runs a schedule once it has deployed it
# from the workspace's git repository.
resource "paradime_bolt_schedule" "release" {
  slug        = "release-build"
  name        = "Release build"
  environment = "production"
  schedule    = "OFF"
  commands    = ["dbt build --select tag:release"]
}

# Runs the schedule, waits for it, and fails the apply when the run does not succeed.
action "paradime_bolt_run" "release" {
  config {
    schedule = paradime_bolt_schedule.release.slug
    reason   = "release ${var.release}"
    wait     = true
    timeout  = "30m"
  }
}

variable "release" {
  type    = string
  default = "v1.0.0"
}

# Invokes the action each time the release changes. Invoke it on its own with
# `terraform apply -invoke=action.paradime_bolt_run.release`.
resource "terraform_data" "release" {
  input = var.release

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.paradime_bolt_run.release]
    }
  }
}
