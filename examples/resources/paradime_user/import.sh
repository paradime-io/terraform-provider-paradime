# Import a member, or a pending invitation, by email.
terraform import paradime_user.ada ada@example.com

# With a company token, import from another workspace than the provider's.
terraform import paradime_user.ada <workspace_uid>/ada@example.com
