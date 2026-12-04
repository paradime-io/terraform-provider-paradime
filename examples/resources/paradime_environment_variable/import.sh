# A workspace's variable: WORKSPACE/<name>.
terraform import paradime_environment_variable.snowflake_role WORKSPACE/SNOWFLAKE_ROLE

# An environment's variable: ENVIRONMENT/<environment_slug>/<name>.
terraform import paradime_environment_variable.production_role ENVIRONMENT/production/SNOWFLAKE_ROLE

# In another workspace than the provider's, for a company token: prefix its uid.
terraform import paradime_environment_variable.snowflake_role x9jj7ybeoka8jlem/WORKSPACE/SNOWFLAKE_ROLE

# Paradime never returns values: the value is set again from the configuration on the
# next apply.
