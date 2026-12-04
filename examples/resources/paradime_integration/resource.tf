# Looker. Paradime tests the credentials before saving them, then starts the first import.
resource "paradime_integration" "looker" {
  looker = {
    base_url      = "https://acme.cloud.looker.com"
    client_id     = "aBcDeFgHiJkLmNoP"
    client_secret = var.looker_client_secret
  }
}

# Datadog, on its EU site.
resource "paradime_integration" "datadog" {
  datadog = {
    site            = "EU"
    api_key         = var.datadog_api_key
    application_key = var.datadog_app_key
  }
}

# Tableau, importing two projects only.
resource "paradime_integration" "tableau" {
  tableau = {
    url         = "https://prod-uk-a.online.tableau.com/#/site/acme"
    pat_name    = "paradime"
    pat_secret  = var.tableau_pat_secret
    project_ids = ["8a1b2c3d-0000-0000-0000-000000000001", "8a1b2c3d-0000-0000-0000-000000000002"]
  }
}

# PagerDuty.
resource "paradime_integration" "pagerduty" {
  pagerduty = {
    api_region = "EU"
    api_key    = var.pagerduty_api_key
  }
}

variable "looker_client_secret" {
  type      = string
  sensitive = true
}

variable "datadog_api_key" {
  type      = string
  sensitive = true
}

variable "datadog_app_key" {
  type      = string
  sensitive = true
}

variable "tableau_pat_secret" {
  type      = string
  sensitive = true
}

variable "pagerduty_api_key" {
  type      = string
  sensitive = true
}
