resource "paradime_dinoai_agent" "lead" {
  slug      = "lead"
  name      = "Lead"
  role      = "Data team lead"
  goal      = "Route each request to the agent that can answer it"
  backstory = "Knows what each agent of the workspace does."
}

resource "paradime_dinoai_agent" "analyst" {
  slug      = "analyst"
  name      = "Analyst"
  role      = "Analytics engineer"
  goal      = "Answer questions about the data"
  backstory = "Knows the dbt project and the warehouse it builds."

  # If it is ever removed, Terraform then removes the delegation to it before deleting
  # it, which Paradime requires.
  lifecycle {
    create_before_destroy = true
  }
}

# Every delegation of the workspace: lead may invoke analyst. Naming the agents by their
# resources makes Terraform create them first.
resource "paradime_dinoai_agent_graph" "this" {
  edges = [
    {
      from_slug = paradime_dinoai_agent.lead.slug
      to_slug   = paradime_dinoai_agent.analyst.slug
    },
  ]
}
