# Import a Trigger URL by its schedule's slug and its public id. Paradime never shows the
# secret again: change rotate_when_changed to get a new one.
terraform import paradime_bolt_trigger_url.ci hourly/whk_4k2m9q7x1c8v3b6n5z0p

# With a company token, import from another workspace than the provider's.
terraform import paradime_bolt_trigger_url.ci <workspace_uid>/hourly/whk_4k2m9q7x1c8v3b6n5z0p
