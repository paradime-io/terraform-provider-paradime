# Send the workspace's Bolt system alerts to its admins by email, and to a Slack channel
# and a user. Slack must be connected to the account first, in Paradime's settings.
resource "paradime_alert_notifications" "this" {
  email_workspace_admins = true
  slack_channel_ids      = ["C0123456789"]
  slack_user_ids         = ["U0123456789"]
}
