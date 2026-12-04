package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The integration acceptance tests connect Rootly and New Relic, whose keys Paradime saves
// without calling them, so they need no real account. Every other integration calls its
// service: the tests check only that Paradime refuses made-up credentials.

// accWorkspaceUID records the test workspace's uid into uid.
func accWorkspaceUID(uid *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ws := s.RootModule().Resources["paradime_workspace.acc"]
		if ws == nil {
			return fmt.Errorf("no paradime_workspace.acc in the state")
		}
		*uid = ws.Primary.ID
		return nil
	}
}

func TestAccIntegration(t *testing.T) {
	ws := accName("integ")
	var uid string
	integration := func(body string) string {
		return accWorkspace(ws) + `
resource "paradime_integration" "test" {
  workspace_uid = paradime_workspace.acc.id
` + body + `
}
`
	}
	connected := func(name string, want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			i, err := accClient(t).GetIntegration(context.Background(), uid, name)
			if err != nil {
				return err
			}
			if i == nil || i.Connected() != want {
				return fmt.Errorf("%s: %+v, want connected %v", name, i, want)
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
				Config: integration(`rootly = { api_key = "tf-acc-not-a-rootly-key-1" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					accWorkspaceUID(&uid),
					resource.TestCheckResourceAttr("paradime_integration.test", "id", "rootly"),
					resource.TestCheckResourceAttr("paradime_integration.test", "status", "CONNECTED"),
					resource.TestCheckResourceAttrSet("paradime_integration.test", "updated_at"),
				),
			},
			{
				Config: integration(`rootly = { api_key = "tf-acc-not-a-rootly-key-2" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_integration.test", plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:            "paradime_integration.test",
				ImportState:             true,
				ImportStateIdFunc:       importID("%s/rootly"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rootly.api_key"},
			},
			{
				// Another integration replaces the resource: Rootly is disconnected.
				Config: integration(`
  new_relic = {
    account_id = "1234567"
    api_key    = "tf-acc-not-a-license-key"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_integration.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_integration.test", "new_relic.account_id", "1234567"),
					connected("ROOTLY", false),
					connected("NEW_RELIC", true),
				),
			},
			{
				// An endpoint setting changes with its secret.
				Config: integration(`
  new_relic = {
    account_id = "7654321"
    api_key    = "tf-acc-not-a-license-key"
  }
`),
				Check: resource.TestCheckResourceAttr("paradime_integration.test", "new_relic.account_id", "7654321"),
			},
			{
				ResourceName:            "paradime_integration.test",
				ImportState:             true,
				ImportStateIdFunc:       importID("%s/NEW_RELIC"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"new_relic.api_key"},
			},
			{
				// Made-up credentials: Hightouch refuses them, and nothing is saved.
				Config: integration(`
  new_relic = {
    account_id = "7654321"
    api_key    = "tf-acc-not-a-license-key"
  }
`) + `
resource "paradime_integration" "refused" {
  workspace_uid = paradime_workspace.acc.id
  hightouch = {
    api_key = "tf-acc-not-a-hightouch-key"
  }
}
`,
				ExpectError: regexp.MustCompile(`CONNECTION_TEST_FAILED`),
			},
			{
				// Paradime refuses a URL that doesn't resolve to a public address. (Paradime's
				// firewall answers 403 to a request holding "https://127.0.0.1": give the host.)
				PreConfig: func() {
					if err := connected("HIGHTOUCH", false)(nil); err != nil {
						t.Error(err)
					}
				},
				Config: integration(`
  new_relic = {
    account_id = "7654321"
    api_key    = "tf-acc-not-a-license-key"
  }
`) + `
resource "paradime_integration" "private" {
  workspace_uid = paradime_workspace.acc.id
  looker = {
    base_url      = "127.0.0.1"
    client_id     = "tf-acc"
    client_secret = "tf-acc-not-a-secret"
  }
}
`,
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*non-public address`),
			},
			{
				// An integration connected outside Terraform is not taken over.
				PreConfig: func() {
					if _, err := accClient(t).SetIntegration(context.Background(), uid, map[string]any{"rootly": map[string]any{"apiKey": "tf-acc-theirs"}}); err != nil {
						t.Fatal(err)
					}
				},
				Config: integration(`
  new_relic = {
    account_id = "7654321"
    api_key    = "tf-acc-not-a-license-key"
  }
`) + `
resource "paradime_integration" "taken" {
  workspace_uid = paradime_workspace.acc.id
  rootly = {
    api_key = "tf-acc-mine"
  }
}
`,
				ExpectError: regexp.MustCompile(`(?s)already connected.*import`),
			},
		},
	})
}

func TestAccConsumptionBudget(t *testing.T) {
	ws := accName("budget")
	budgets := func(allowance int, agent string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_consumption_budget" "workspace" {
  workspace_uid     = paradime_workspace.acc.id
  scope             = "WORKSPACE"
  monthly_allowance = %[1]d
}

resource "paradime_consumption_budget" "agents" {
  workspace_uid     = paradime_workspace.acc.id
  scope             = "ALL_AGENTS"
  monthly_allowance = %[1]d
}

resource "paradime_consumption_budget" "agent" {
  workspace_uid     = paradime_workspace.acc.id
  scope             = "AGENT"
  agent_slug        = %[2]q
  monthly_allowance = 0
}
`, allowance, agent)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: budgets(100000, "tf-acc-agent"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_consumption_budget.workspace", "id", "WORKSPACE"),
					resource.TestCheckResourceAttr("paradime_consumption_budget.workspace", "unit", "DINOAI_CREDITS"),
					resource.TestCheckResourceAttrSet("paradime_consumption_budget.workspace", "updated_at"),
					resource.TestCheckResourceAttr("paradime_consumption_budget.agents", "monthly_allowance", "100000"),
					resource.TestCheckResourceAttr("paradime_consumption_budget.agent", "id", "AGENT/tf-acc-agent"),
					resource.TestCheckResourceAttr("paradime_consumption_budget.agent", "monthly_allowance", "0"),
				),
			},
			{
				// A new allowance is an update in place, beyond 2^53 too.
				Config: budgets(9007199254740993, "tf-acc-agent"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_consumption_budget.workspace", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("paradime_consumption_budget.agents", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr("paradime_consumption_budget.workspace", "monthly_allowance", "9007199254740993"),
			},
			{
				ResourceName:      "paradime_consumption_budget.workspace",
				ImportState:       true,
				ImportStateIdFunc: importID("%s/WORKSPACE"),
				ImportStateVerify: true,
			},
			{
				ResourceName:      "paradime_consumption_budget.agents",
				ImportState:       true,
				ImportStateIdFunc: importID("%s/ALL_AGENTS"),
				ImportStateVerify: true,
			},
			{
				ResourceName:      "paradime_consumption_budget.agent",
				ImportState:       true,
				ImportStateIdFunc: importID("%s/AGENT/tf-acc-agent"),
				ImportStateVerify: true,
			},
			{
				// Another agent is another budget.
				Config: budgets(9007199254740993, "tf-acc-other-agent"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_consumption_budget.agent", plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
			{
				// A user who was never a member of the workspace.
				Config: budgets(9007199254740993, "tf-acc-other-agent") + `
resource "paradime_consumption_budget" "user" {
  workspace_uid     = paradime_workspace.acc.id
  scope             = "USER"
  user_uid          = "tf-acc-no-such-user"
  monthly_allowance = 1
}
`,
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
			{
				// The test key is not granted every workspace of the company: Paradime refuses
				// the company's budget, and nothing changes.
				Config: budgets(9007199254740993, "tf-acc-other-agent") + `
resource "paradime_consumption_budget" "platform" {
  scope             = "PLATFORM"
  monthly_allowance = 1000000000000
}
`,
				ExpectError: regexp.MustCompile(`MISSING_CAPABILITY`),
			},
		},
	})
}
