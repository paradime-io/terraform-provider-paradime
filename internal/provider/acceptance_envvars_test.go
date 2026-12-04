package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// saveWorkspaceUID keeps the uid of paradime_workspace.acc, for PreConfig steps.
func saveWorkspaceUID(uid *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ws := s.RootModule().Resources["paradime_workspace.acc"]
		if ws == nil {
			return fmt.Errorf("no paradime_workspace.acc in the state")
		}
		*uid = ws.Primary.ID
		return nil
	}
}

// accVariableNames checks the names of a scope's variables in the workspace uid points at.
func accVariableNames(t *testing.T, uid *string, environmentSlug func(*terraform.State) string, want ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		env := ""
		if environmentSlug != nil {
			env = environmentSlug(s)
		}
		variables, err := accClient(t).ListEnvironmentVariables(context.Background(), *uid, env)
		if err != nil {
			return err
		}
		var got []string
		for _, v := range variables {
			got = append(got, v.Name)
		}
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			return fmt.Errorf("scope %q holds %v, want %v", env, got, want)
		}
		return nil
	}
}

func defaultBolt(s *terraform.State) string {
	return s.RootModule().Resources["paradime_workspace.acc"].Primary.Attributes["default_bolt_environment"]
}

func TestAccEnvironmentVariable(t *testing.T) {
	ws := accName("vars")
	var uid string
	config := func(wsName, wsValue string, extra string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_environment_variable" "workspace" {
  workspace_uid = paradime_workspace.acc.id
  name          = %q
  value         = %q
}

resource "paradime_environment_variable" "bolt" {
  workspace_uid    = paradime_workspace.acc.id
  environment_slug = paradime_workspace.acc.default_bolt_environment
  name             = "DBT_TARGET"
  value            = "prod"
}

resource "paradime_environment_variable" "agent" {
  workspace_uid    = paradime_workspace.acc.id
  environment_slug = paradime_workspace.acc.default_agent_environment
  name             = "DBT_TARGET"
  value            = "agent"
}

data "paradime_environment_variables" "bolt" {
  workspace_uid    = paradime_workspace.acc.id
  environment_slug = paradime_environment_variable.bolt.environment_slug
}
%s
`, wsName, wsValue, extra)
	}
	// Several variables of one scope, which Terraform writes in parallel.
	var many strings.Builder
	var manyNames []string
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&many, `
resource "paradime_environment_variable" "many_%[1]d" {
  workspace_uid = paradime_workspace.acc.id
  name          = "TF_ACC_MANY_%[1]d"
  value         = "value %[1]d"
}
`, i)
		manyNames = append(manyNames, fmt.Sprintf("TF_ACC_MANY_%d", i))
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config("SNOWFLAKE_ROLE", "TRANSFORMER", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					saveWorkspaceUID(&uid),
					resource.TestCheckResourceAttr("paradime_environment_variable.workspace", "id", "WORKSPACE/SNOWFLAKE_ROLE"),
					accVariableNames(t, &uid, nil, "SNOWFLAKE_ROLE"),
					accVariableNames(t, &uid, defaultBolt, "DBT_TARGET"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.bolt", "names.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.bolt", "names.0", "DBT_TARGET"),
				),
			},
			{
				// Rename it and give it a new value, in place.
				Config: config("DBT_ROLE", "REPORTER", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_environment_variable.workspace", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment_variable.workspace", "id", "WORKSPACE/DBT_ROLE"),
					accVariableNames(t, &uid, nil, "DBT_ROLE"),
				),
			},
			{
				ResourceName:            "paradime_environment_variable.workspace",
				ImportState:             true,
				ImportStateIdFunc:       importID("%s/WORKSPACE/DBT_ROLE"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				ResourceName: "paradime_environment_variable.bolt",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return fmt.Sprintf("%s/ENVIRONMENT/%s/DBT_TARGET", uid, defaultBolt(s)), nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				// Deleted outside Terraform: created again.
				PreConfig: func() {
					if _, err := accClient(t).DeleteEnvironmentVariables(context.Background(), uid, "", []string{"DBT_ROLE"}); err != nil {
						t.Fatal(err)
					}
				},
				Config: config("DBT_ROLE", "REPORTER", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_environment_variable.workspace", plancheck.ResourceActionCreate)},
				},
				Check: accVariableNames(t, &uid, nil, "DBT_ROLE"),
			},
			{
				Config: config("DBT_ROLE", "REPORTER", many.String()),
				Check:  accVariableNames(t, &uid, nil, append([]string{"DBT_ROLE"}, manyNames...)...),
			},
			{
				// A variable made outside Terraform is not taken over.
				PreConfig: func() {
					_, err := accClient(t).SetEnvironmentVariables(context.Background(), uid, "", map[string]string{"TF_ACC_OUTSIDE": "x"}, client.VariableModeMerge)
					if err != nil {
						t.Fatal(err)
					}
				},
				Config: config("DBT_ROLE", "REPORTER", `
resource "paradime_environment_variable" "outside" {
  workspace_uid = paradime_workspace.acc.id
  name          = "TF_ACC_OUTSIDE"
  value         = "y"
}
`),
				ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+variable.*WORKSPACE/TF_ACC_OUTSIDE`),
			},
			{
				// Renaming onto it is refused.
				Config:      config("TF_ACC_OUTSIDE", "REPORTER", ""),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*already\s+exists`),
			},
			{
				Config: config("DBT_ROLE", "REPORTER", "") + `
resource "paradime_environment_variable" "missing" {
  workspace_uid    = paradime_workspace.acc.id
  environment_slug = "tf-acc-no-such-environment"
  name             = "X"
  value            = "x"
}
`,
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
		},
	})
}

func TestAccAlertNotifications(t *testing.T) {
	ws := accName("alerts")
	var uid string
	config := func(body string) string {
		return accWorkspace(ws) + `
resource "paradime_alert_notifications" "acc" {
  workspace_uid = paradime_workspace.acc.id
` + body + `
}
`
	}
	expectEmail := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			n, err := accClient(t).GetAlertNotifications(context.Background(), uid, client.AlertCategoryBoltSystem)
			if err != nil {
				return err
			}
			if got := n.Email != nil && boolValue(n.Email.IsEnabled); got != want {
				return fmt.Errorf("email to admins = %v, want %v", got, want)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				// A new workspace has no members: no email reaches anyone.
				Config: config(`email_workspace_admins = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					saveWorkspaceUID(&uid),
					resource.TestCheckResourceAttrPair("paradime_alert_notifications.acc", "id", "paradime_workspace.acc", "id"),
					resource.TestCheckResourceAttr("paradime_alert_notifications.acc", "email_workspace_admins", "true"),
					resource.TestCheckResourceAttr("paradime_alert_notifications.acc", "slack_channel_ids.#", "0"),
					expectEmail(true),
				),
			},
			{
				ResourceName:      "paradime_alert_notifications.acc",
				ImportState:       true,
				ImportStateIdFunc: importID("%s"),
				ImportStateVerify: true,
			},
			{
				// Slack isn't connected to the test account: Paradime refuses Slack ids.
				Config:      config(`slack_channel_ids = ["C0123456789"]`),
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*Slack\s+is\s+not\s+connected`),
			},
			{
				// Destroying it resets Paradime's defaults.
				Config: accWorkspace(ws),
				Check:  expectEmail(false),
			},
		},
	})
}

// TestAccExternalSecretsProvider checks Paradime refuses credentials it can't use. The test
// account has external secret managers turned off, which Paradime refuses with
// PLAN_UPGRADE_REQUIRED; where they are on, the fake credentials fail the test reference.
func TestAccExternalSecretsProvider(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance tests run with TF_ACC=1")
	}
	accPreCheck(t)
	ws := accName("secrets")
	want := `CONNECTION_TEST_FAILED`
	// Read the provider's workspace, which this test doesn't change.
	if _, err := accClient(t).ListExternalSecretsProviders(context.Background(), ""); client.HasCode(err, client.CodePlanUpgradeRequired) {
		want = `PLAN_UPGRADE_REQUIRED`
	} else if err != nil {
		t.Fatal(err)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: accWorkspace(ws) + `
resource "paradime_external_secrets_provider" "acc" {
  workspace_uid = paradime_workspace.acc.id
  aws = {
    access_key_id     = "AKIAIOSFODNN7EXAMPLE"
    secret_access_key = "tf-acc-not-a-secret"
    role_arn          = "arn:aws:iam::123456789012:role/tf-acc-no-such-role"
    region            = "eu-west-1"
  }
  test_reference = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:tf-acc-no-such-secret"
}
`,
				ExpectError: regexp.MustCompile(want),
			},
		},
	})
}
