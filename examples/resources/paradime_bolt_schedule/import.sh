# Import a schedule created in the UI or through the API by slug. Schedules defined in
# paradime_schedules.yml can't be imported.
terraform import paradime_bolt_schedule.nightly nightly-build

# With a company token, import from another workspace than the provider's.
terraform import paradime_bolt_schedule.nightly <workspace_uid>/nightly-build
