# Import an agent by slug. Agents from `.dinoai/agents/` in the repository can't be
# imported: change their YAML files instead.
terraform import paradime_dinoai_agent.analyst analyst

# With a company token, import from another workspace than the provider's.
terraform import paradime_dinoai_agent.analyst <workspace_uid>/analyst
