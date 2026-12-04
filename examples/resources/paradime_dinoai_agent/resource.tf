# The agent environment the agents run in.
resource "paradime_environment" "agents" {
  slug = "agents"
  type = "AGENT"
  name = "Agents"
}

# An agent that answers data questions in Slack, on the most capable model tier, and may
# only read files and run SQL.
resource "paradime_dinoai_agent" "analyst" {
  slug        = "analyst"
  name        = "Analyst"
  role        = "Analytics engineer"
  goal        = "Answer questions about the data, with the SQL behind each answer"
  backstory   = "Knows the dbt project and the warehouse it builds."
  model       = "OPUS"
  environment = paradime_environment.agents.slug

  tools = {
    mode  = "ALLOWLIST"
    names = ["read_file", "run_sql_query"]
  }

  slack = {
    channel = "#data-questions"
    updates = "FINAL"
  }
  slack_bot_name = "Analyst"
}

# An agent that reviews pull requests: it may comment, but not push, approve or merge,
# and files Jira issues with the data team watching.
resource "paradime_dinoai_agent" "reviewer" {
  slug      = "reviewer"
  name      = "Reviewer"
  role      = "dbt reviewer"
  goal      = "Catch breaking changes before they merge"
  backstory = "Reviews every pull request on the dbt project."

  git_writes = {
    comment = true
  }

  jira = {
    default_watchers = ["data-team@example.com"]
  }
}
