# The company's budget.
terraform import paradime_consumption_budget.company PLATFORM

# A workspace's budgets: WORKSPACE, ALL_AGENTS, AGENT/<agent_slug> or USER/<user_uid>,
# in the provider's workspace.
terraform import paradime_consumption_budget.agents ALL_AGENTS
terraform import paradime_consumption_budget.triage AGENT/triage

# In another workspace, for a company token: prefix its uid.
terraform import paradime_consumption_budget.workspace x9jj7ybeoka8jlem/WORKSPACE
