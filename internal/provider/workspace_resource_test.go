package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

func TestWorkspaceLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	config := func(body string) string {
		return api.providerConfig() + `
resource "paradime_workspace" "new" {
` + body + `
}

# A Bolt environment and a connection in the new workspace.
resource "paradime_environment" "staging" {
  workspace_uid = paradime_workspace.new.id
  slug          = "staging"
  type          = "SCHEDULER"
  name          = "Staging"
}

resource "paradime_warehouse_connection" "production" {
  workspace_uid    = paradime_workspace.new.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.new.default_bolt_environment
  name             = "DuckDB"
  target_name      = "prod"
  threads          = 4
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			api.do(func() {
				if ws := api.workspaces["ws-new-1"]; ws == nil || !ws.Deleted {
					t.Errorf("workspace ws-new-1 not deleted")
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`
  name                = "Analytics EU"
  dbt_partial_parsing = true
  default_branch      = "main"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_workspace.new", "id", "ws-new-1"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "dbt_version", "1.10-latest"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "dbt_partial_parsing", "true"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "default_branch", "main"),
					resource.TestCheckNoResourceAttr("paradime_workspace.new", "schedule_deployment_branch"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "default_bolt_environment", "bolt-1"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "default_agent_environment", "agent-1"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "supported_dbt_versions.#", "2"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.production", "id", "SCHEDULER/bolt-1/default"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.production", "is_default", "true"),
					func(*terraform.State) error {
						api.do(func() {
							ws := api.workspaces["ws-new-1"]
							if ws.environments["staging"] == nil || ws.connections["SCHEDULER/bolt-1/default"] == nil {
								t.Errorf("environment or connection not in the new workspace")
							}
							if api.workspaces["ws-1"].environments["staging"] != nil {
								t.Errorf("environment created in the provider's workspace")
							}
						})
						return nil
					},
				),
			},
			{
				// Rename it, change its dbt version, and clear the branch; partial parsing,
				// left out, keeps its value.
				Config: config(`
  name        = "Analytics Europe"
  dbt_version = "1.9-latest"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_workspace.new", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_workspace.new", "name", "Analytics Europe"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "dbt_version", "1.9-latest"),
					resource.TestCheckResourceAttr("paradime_workspace.new", "dbt_partial_parsing", "true"),
					resource.TestCheckNoResourceAttr("paradime_workspace.new", "default_branch"),
				),
			},
			{
				ResourceName:      "paradime_workspace.new",
				ImportState:       true,
				ImportStateId:     "ws-new-1",
				ImportStateVerify: true,
			},
		},
	})
}

func TestWorkspaceNameTaken(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			// Paradime would return the existing workspace; the provider refuses to take it over.
			Config: api.providerConfig() + `
resource "paradime_workspace" "new" {
  name = "analytics"
}
`,
			ExpectError: regexp.MustCompile(`(?s)Workspace "Analytics" \(uid ws-1\) already has this name.*terraform import`),
		}},
	})
	if api.requests["adminCreateWorkspace"] != 0 {
		t.Errorf("createWorkspace was called")
	}
}

func TestWorkspaceDeletedOutsideTerraform(t *testing.T) {
	api := newFakeAPI(t)
	config := api.providerConfig() + `
resource "paradime_workspace" "new" {
  name = "Sandbox"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { api.do(func() { api.workspaces["ws-new-1"].Deleted = true }) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_workspace.new", plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_workspace.new", "id", "ws-new-2"),
			},
		},
	})
}

func TestLastWorkspace(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// removed blocks came in Terraform 1.7.
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_7_0)},
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
import {
  to = paradime_workspace.only
  id = "ws-1"
}

resource "paradime_workspace" "only" {
  name                       = "Analytics"
  dbt_partial_parsing        = true
  default_branch             = "main"
  schedule_deployment_branch = "main"
}
`,
			},
			{
				Config:      api.providerConfig(),
				ExpectError: regexp.MustCompile(`CONFLICT.*last workspace`),
			},
			{
				// Leave it in place: forget it rather than destroy it.
				Config: api.providerConfig() + `
removed {
  from = paradime_workspace.only
  lifecycle {
    destroy = false
  }
}
`,
			},
		},
	})
}
