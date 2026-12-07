terraform {
  required_providers {
    paradime = {
      source  = "paradime-io/paradime"
      version = "~> 0.1"
    }
  }
}

# Reads PARADIME_API_ENDPOINT and PARADIME_API_SECRET from the environment.
provider "paradime" {}

# Or set them explicitly. A company token (prdm_cmp_...) also needs workspace_uid.
# provider "paradime" {
#   api_endpoint  = var.paradime_api_endpoint
#   api_secret    = var.paradime_api_token
#   workspace_uid = var.paradime_workspace_uid
# }
