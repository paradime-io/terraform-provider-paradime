# The integration's attribute name, such as looker or power_bi.
terraform import paradime_integration.looker looker

# In another workspace than the provider's, for a company token: prefix its uid.
terraform import paradime_integration.pagerduty x9jj7ybeoka8jlem/pagerduty
