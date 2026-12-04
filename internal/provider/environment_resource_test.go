package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var testProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"paradime": providerserver.NewProtocol6WithError(New("test")()),
}

// These tests run the real Terraform binary against the fake API. They need no
// credentials; set TF_ACC_TERRAFORM_PATH to use a local Terraform instead of downloading one.

func TestEnvironmentResourceLifecycle(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if len(api.environments) != 0 {
				t.Errorf("environments left after destroy: %v", api.environments)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug   = "production"
  type   = "SCHEDULER"
  name   = "Production"
  branch = "release"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.prod", "id", "production"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "branch", "release"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "dbt_version", "1.10"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "is_default", "false"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "created_at", "2026-12-04T10:00:00Z"),
					resource.TestCheckNoResourceAttr("paradime_environment.prod", "defer_to_environment"),
				),
			},
			{
				// Rename in place, make it the default, and remove branch: it keeps its value.
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug       = "production"
  type       = "SCHEDULER"
  name       = "Prod"
  is_default = true
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.prod", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.prod", "name", "Prod"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "branch", "release"),
					resource.TestCheckResourceAttr("paradime_environment.prod", "is_default", "true"),
				),
			},
			{
				ResourceName:      "paradime_environment.prod",
				ImportState:       true,
				ImportStateId:     "production",
				ImportStateVerify: true,
			},
			{
				// An agent environment, minted slug, deferring to the Bolt environment.
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug       = "production"
  type       = "SCHEDULER"
  name       = "Prod"
  is_default = true
}

resource "paradime_environment" "agent" {
  type                 = "AGENT"
  name                 = "Dino Agent"
  defer_to_environment = paradime_environment.prod.slug
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.agent", "slug", "dino-agent"),
					resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "production"),
				),
			},
			{
				// Switch the agent to defer to a schedule.
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug       = "production"
  type       = "SCHEDULER"
  name       = "Prod"
  is_default = true
}

resource "paradime_environment" "agent" {
  type              = "AGENT"
  name              = "Dino Agent"
  defer_to_schedule = "nightly"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_environment"),
					resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_schedule", "nightly"),
				),
			},
			{
				// Someone deletes the agent environment in the UI: Terraform creates it again.
				PreConfig: func() { api.do(func() { delete(api.environments, "dino-agent") }) },
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug       = "production"
  type       = "SCHEDULER"
  name       = "Prod"
  is_default = true
}

resource "paradime_environment" "agent" {
  type              = "AGENT"
  name              = "Dino Agent"
  defer_to_schedule = "nightly"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.agent", plancheck.ResourceActionCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_schedule", "nightly"),
			},
			{
				// Someone moves the default in the UI: Terraform moves it back.
				PreConfig: func() {
					api.do(func() {
						api.environments["production"]["isDefault"] = false
					})
				},
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug       = "production"
  type       = "SCHEDULER"
  name       = "Prod"
  is_default = true
}
`,
				Check: resource.TestCheckResourceAttr("paradime_environment.prod", "is_default", "true"),
			},
			{
				// Changing the slug replaces the environment.
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug = "prod"
  type = "SCHEDULER"
  name = "Prod"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.prod", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("paradime_environment.prod", "id", "prod"),
			},
		},
	})
}

func TestEnvironmentResourceValidation(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "x" {
  type       = "SCHEDULER"
  name       = "X"
  is_default = false
}
`,
				ExpectError: regexp.MustCompile(`is_default can only be true`),
			},
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "x" {
  type                 = "SCHEDULER"
  name                 = "X"
  defer_to_environment = "production"
}
`,
				ExpectError: regexp.MustCompile(`Only agent environments defer`),
			},
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "x" {
  type                 = "AGENT"
  name                 = "X"
  defer_to_environment = "production"
  defer_to_schedule    = "nightly"
}
`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "x" {
  type = "STAGING"
  name = "X"
}
`,
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
		},
	})
	if len(api.requests) != 0 {
		t.Errorf("invalid configurations reached the API: %v", api.requests)
	}
}

func TestDataSources(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "prod" {
  slug = "production"
  type = "SCHEDULER"
  name = "Production"
}

resource "paradime_environment" "agent" {
  slug = "agent"
  type = "AGENT"
  name = "Agent"
}

data "paradime_workspace" "this" {}

data "paradime_environment" "prod" {
  slug = paradime_environment.prod.slug
}

data "paradime_environments" "bolt" {
  type       = "SCHEDULER"
  depends_on = [paradime_environment.prod, paradime_environment.agent]
}

data "paradime_environments" "all" {
  depends_on = [paradime_environment.prod, paradime_environment.agent]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.paradime_workspace.this", "uid", "ws-1"),
					resource.TestCheckResourceAttr("data.paradime_workspace.this", "supported_dbt_versions.#", "2"),
					resource.TestCheckResourceAttr("data.paradime_environment.prod", "name", "Production"),
					resource.TestCheckResourceAttr("data.paradime_environment.prod", "variable_names.0", "DBT_TARGET"),
					resource.TestCheckResourceAttr("data.paradime_environment.prod", "has_warehouse_connection", "false"),
					resource.TestCheckResourceAttr("data.paradime_environments.bolt", "environments.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_environments.bolt", "environments.0.slug", "production"),
					resource.TestCheckResourceAttr("data.paradime_environments.all", "environments.#", "2"),
				),
			},
			{
				Config: api.providerConfig() + `
data "paradime_environment" "missing" {
  slug = "nope"
}
`,
				ExpectError: regexp.MustCompile(`no environment with slug "nope"`),
			},
		},
	})
}

func TestCompanyTokenWorkspaceOverride(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "paradime" {
  api_endpoint  = "` + api.server.URL + `/graphql"
  api_secret    = "prdm_wsp_test"
  workspace_uid = "ws-provider"
}

resource "paradime_environment" "default_ws" {
  slug = "a"
  type = "SCHEDULER"
  name = "A"
}

resource "paradime_environment" "other_ws" {
  slug          = "b"
  type          = "SCHEDULER"
  name          = "B"
  workspace_uid = "ws-other"
}
`,
			},
			{
				ResourceName:            "paradime_environment.other_ws",
				ImportState:             true,
				ImportStateId:           "ws-other/b",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{},
			},
		},
	})
	headers := map[string]bool{}
	for _, h := range api.workspaceHeaders["adminCreateEnvironment"] {
		headers[h] = true
	}
	if !headers["ws-provider"] || !headers["ws-other"] || len(headers) != 2 {
		t.Errorf("create sent workspace headers %v, want ws-provider and ws-other", api.workspaceHeaders["adminCreateEnvironment"])
	}
}
