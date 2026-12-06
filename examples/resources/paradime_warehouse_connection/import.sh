# A Bolt or agent environment's connection: <scope>/<environment_slug>/<connection_id>.
terraform import paradime_warehouse_connection.production SCHEDULER/production/default

# A workspace-level connection: <scope>/<connection_id>.
terraform import paradime_warehouse_connection.development DEVELOPMENT_SHARED/default

# In another workspace than the provider's, for a company token: prefix its uid.
terraform import paradime_warehouse_connection.production x9jj7ybeoka8jlem/SCHEDULER/production/default
