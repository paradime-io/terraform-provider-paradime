# Import an environment by slug.
terraform import paradime_environment.ci ci

# With a company token, import from another workspace than the provider's.
terraform import paradime_environment.ci <workspace_uid>/ci
