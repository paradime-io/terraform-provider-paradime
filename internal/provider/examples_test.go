package provider

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestExamples applies the documented examples against the fake API, so the docs only
// show configurations that work.
func TestExamples(t *testing.T) {
	t.Setenv("TF_VAR_snowflake_private_key", "-----BEGIN PRIVATE KEY-----")
	t.Setenv("TF_VAR_bigquery_service_account_json", "{}")
	for _, dir := range []string{
		"../../examples/resources/paradime_environment/resource.tf",
		"../../examples/resources/paradime_workspace/resource.tf",
		"../../examples/resources/paradime_warehouse_connection/resource.tf",
		"../../examples/resources/paradime_integration/resource.tf",
		"../../examples/resources/paradime_consumption_budget/resource.tf",
		"../../examples/resources/paradime_dinoai_agent/resource.tf",
		"../../examples/resources/paradime_dinoai_agent_graph/resource.tf",
		"../../examples/resources/paradime_dinoai_settings/resource.tf",
		"../../examples/data-sources/paradime_workspace/data-source.tf",
		"../../examples/data-sources/paradime_environment/data-source.tf",
		"../../examples/data-sources/paradime_environments/data-source.tf",
		"../../examples/resources/paradime_environment_variable/resource.tf",
		"../../examples/resources/paradime_alert_notifications/resource.tf",
		"../../examples/resources/paradime_external_secrets_provider/resource.tf",
		"../../examples/data-sources/paradime_environment_variables/data-source.tf",
		"../../examples/resources/paradime_bolt_schedule/resource.tf",
		"../../examples/resources/paradime_bolt_trigger_url/resource.tf",
		"../../examples/data-sources/paradime_bolt_schedules/data-source.tf",
		"../../examples/data-sources/paradime_setup_status/data-source.tf",
		"../../examples/resources/paradime_user/resource.tf",
		"../../examples/resources/paradime_auto_join_domains/resource.tf",
		"../../examples/resources/paradime_company_api_key/resource.tf",
		"../../examples/resources/paradime_workspace_api_key/resource.tf",
		"../../examples/data-sources/paradime_users/data-source.tf",
	} {
		t.Run(dir, func(t *testing.T) {
			example, err := os.ReadFile(dir)
			if err != nil {
				t.Fatal(err)
			}
			api := newFakeAPI(t)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
				Steps:                    []resource.TestStep{{Config: api.providerConfig() + string(example)}},
			})
		})
	}
}
