# By the key's id. Paradime shows a token only when the key is created: an imported key has
# no token in the state.
terraform import paradime_workspace_api_key.audit 45

# With a company token, import from another workspace than the provider's.
terraform import paradime_workspace_api_key.audit <workspace_uid>/45
