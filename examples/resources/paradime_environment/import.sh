# Import an environment by slug.
terraform import paradime_environment.production production

# With a company token, import from another workspace than the provider's.
terraform import paradime_environment.production <workspace_uid>/production
