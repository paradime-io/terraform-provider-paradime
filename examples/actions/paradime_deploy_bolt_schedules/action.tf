# Deploys the schedules in paradime_schedules.yml right away, and fails the apply when
# Paradime can't. Paradime also deploys them on its own, on a schedule.
action "paradime_deploy_bolt_schedules" "main" {
  config {
    branch = "main"
  }
}

variable "schedules_commit" {
  description = "The commit that last changed paradime_schedules.yml on main."
  type        = string
  default     = "0a1b2c3"
}

# Invokes the action each time the schedules change. Invoke it on its own with
# `terraform apply -invoke=action.paradime_deploy_bolt_schedules.main`.
resource "terraform_data" "schedules" {
  input = var.schedules_commit

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.paradime_deploy_bolt_schedules.main]
    }
  }
}
