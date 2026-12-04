# By the provider: AWS, AZURE or GCP.
terraform import paradime_external_secrets_provider.aws AWS

# In another workspace than the provider's, for a company token: prefix its uid.
terraform import paradime_external_secrets_provider.aws x9jj7ybeoka8jlem/AWS
