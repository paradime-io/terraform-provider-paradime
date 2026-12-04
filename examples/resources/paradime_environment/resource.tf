resource "paradime_environment" "production" {
  slug        = "production"
  type        = "SCHEDULER"
  name        = "Production"
  branch      = "main"
  dbt_version = "1.10"
  is_default  = true
}

resource "paradime_environment" "dinoai" {
  slug                 = "dinoai"
  type                 = "AGENT"
  name                 = "DinoAI agents"
  defer_to_environment = paradime_environment.production.slug
}
