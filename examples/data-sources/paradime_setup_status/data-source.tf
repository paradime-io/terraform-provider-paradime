data "paradime_setup_status" "this" {}

# The required steps that are not done yet.
output "missing_steps" {
  value = [
    for s in data.paradime_setup_status.this.steps : s.step
    if s.is_required && s.status != "DONE"
  ]
}

output "bolt_ready" {
  value = data.paradime_setup_status.this.products.bolt.status == "DONE"
}
