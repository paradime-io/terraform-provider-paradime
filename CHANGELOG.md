# Changelog

## Unreleased

- `paradime_bolt_schedule`: `email_notifications`, `slack_notifications` and
  `teams_notifications` set where a schedule sends its run results, and on which events.
- Removed `paradime_alert_notifications`: Bolt system alerts are no longer managed by
  Terraform. Remove it from your configuration and run `terraform state rm` on it before
  upgrading.

## 0.1.0 (2026-12-07)

First release.

- Resources: `paradime_workspace`, `paradime_environment`, `paradime_environment_variable`,
  `paradime_warehouse_connection`, `paradime_git_deploy_key`, `paradime_git_repository`,
  `paradime_user`, `paradime_auto_join_domains`, `paradime_company_api_key`,
  `paradime_workspace_api_key`, `paradime_alert_notifications`, `paradime_integration`,
  `paradime_consumption_budget`, `paradime_bolt_schedule`, `paradime_bolt_trigger_url`,
  `paradime_dinoai_agent`, `paradime_dinoai_agent_graph` and `paradime_dinoai_settings`.
- Data sources: `paradime_workspace`, `paradime_environment`, `paradime_environments`,
  `paradime_environment_variables`, `paradime_setup_status`, `paradime_users` and
  `paradime_bolt_schedules`.
- Action: `paradime_deploy_bolt_schedules` (Terraform 1.14 or later).
