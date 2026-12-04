package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The acceptance tests run against a real Paradime account. They run only with TF_ACC=1,
// PARADIME_API_ENDPOINT and PARADIME_API_SECRET set: a company token (prdm_cmp_...) with
// the Workspace admin, Environment admin and Warehouse connections admin capabilities, and
// PARADIME_WORKSPACE_UID naming one of its workspaces.
//
// Each test creates its own workspace, named tf-acc-..., and deletes it at the end, so tests
// can run in parallel and leave nothing behind. TestAccProductionEnvironment alone reads the
// provider's workspace, and changes nothing in it.

// accName returns a name no other run uses.
func accName(name string) string {
	return fmt.Sprintf("tf-acc-%s-%d", name, time.Now().UnixNano()%1_000_000_000)
}

// accWorkspace declares a new workspace, paradime_workspace.acc.
func accWorkspace(name string) string {
	return fmt.Sprintf(`
resource "paradime_workspace" "acc" {
  name = %q
}
`, name)
}

// accDuckDB is the settings of an in-memory DuckDB database, which passes Paradime's
// connection test without a warehouse.
const accDuckDB = `
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`

func accClient(t *testing.T) *client.Client {
	c, err := client.New(client.Config{
		Endpoint:     os.Getenv(envEndpoint),
		APISecret:    os.Getenv(envAPISecret),
		APIKey:       os.Getenv(envAPIKey),
		WorkspaceUID: os.Getenv(envWorkspaceUID),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// checkWorkspacesDeleted checks, after destroy, that the test's workspaces are gone.
func checkWorkspacesDeleted(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "paradime_workspace" {
				continue
			}
			ws, err := accClient(t).GetWorkspace(context.Background(), rs.Primary.ID)
			if !client.IsNotFound(err) {
				return fmt.Errorf("workspace %s still exists after destroy (%v, %v)", rs.Primary.ID, ws, err)
			}
		}
		return nil
	}
}

// importID builds an import ID from the workspace's uid in the state.
func importID(format string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		ws := s.RootModule().Resources["paradime_workspace.acc"]
		if ws == nil {
			return "", fmt.Errorf("no paradime_workspace.acc in the state")
		}
		return fmt.Sprintf(format, ws.Primary.ID), nil
	}
}

func TestAccWorkspace(t *testing.T) {
	name := accName("ws")
	config := func(name, settings string) string {
		return fmt.Sprintf(`
data "paradime_workspace" "provider" {}

resource "paradime_workspace" "acc" {
  name = %q
  %s
}
`, name, settings)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config(name, `
  dbt_partial_parsing = true
  default_branch      = "main"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("paradime_workspace.acc", "id"),
					resource.TestCheckResourceAttrSet("paradime_workspace.acc", "dbt_version"),
					resource.TestCheckResourceAttr("paradime_workspace.acc", "dbt_partial_parsing", "true"),
					resource.TestCheckResourceAttr("paradime_workspace.acc", "default_branch", "main"),
					resource.TestCheckResourceAttrSet("paradime_workspace.acc", "default_bolt_environment"),
					resource.TestCheckResourceAttrSet("paradime_workspace.acc", "default_agent_environment"),
					resource.TestCheckResourceAttrSet("paradime_workspace.acc", "created_at"),
				),
			},
			{
				// Rename it, pick another dbt version, and clear the branch.
				Config: config(name+"-renamed", `
  dbt_version = data.paradime_workspace.provider.supported_dbt_versions[2]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_workspace.acc", "name", name+"-renamed"),
					resource.TestCheckResourceAttrPair("paradime_workspace.acc", "dbt_version", "data.paradime_workspace.provider", "supported_dbt_versions.2"),
					resource.TestCheckResourceAttr("paradime_workspace.acc", "dbt_partial_parsing", "true"),
					resource.TestCheckNoResourceAttr("paradime_workspace.acc", "default_branch"),
				),
			},
			{
				ResourceName:      "paradime_workspace.acc",
				ImportState:       true,
				ImportStateIdFunc: importID("%s"),
				ImportStateVerify: true,
			},
			{
				// A second workspace with the same name is refused, not taken over.
				Config: config(name+"-renamed", "") + `
resource "paradime_workspace" "twin" {
  name       = paradime_workspace.acc.name
  depends_on = [paradime_workspace.acc]
}
`,
				ExpectError: regexp.MustCompile(`already\s+has\s+this\s+name`),
			},
		},
	})
}

func TestAccEnvironment(t *testing.T) {
	// The last step leaves the default environment to go with the workspace: don't wait
	// long for it to stop being the default.
	shortDeferWait(t, 5*time.Second)
	ws, slug := accName("env"), "staging"
	config := func(name, settings string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_environment" "test" {
  workspace_uid = paradime_workspace.acc.id
  slug          = %q
  type          = "SCHEDULER"
  name          = %q
  %s
}
`, slug, name, settings)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config("Staging", `
  branch      = "tf-acc-branch"
  dbt_version = paradime_workspace.acc.supported_dbt_versions[1]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.test", "slug", slug),
					resource.TestCheckResourceAttr("paradime_environment.test", "branch", "tf-acc-branch"),
					resource.TestCheckResourceAttrPair("paradime_environment.test", "dbt_version", "paradime_workspace.acc", "supported_dbt_versions.1"),
					resource.TestCheckResourceAttr("paradime_environment.test", "is_default", "false"),
					resource.TestCheckResourceAttrSet("paradime_environment.test", "created_at"),
				),
			},
			{
				// Removing branch and dbt_version falls back to the workspace's: the API reads null.
				Config: config("Staging (renamed)", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.test", "name", "Staging (renamed)"),
					resource.TestCheckNoResourceAttr("paradime_environment.test", "branch"),
					resource.TestCheckNoResourceAttr("paradime_environment.test", "dbt_version"),
				),
			},
			{
				ResourceName:      "paradime_environment.test",
				ImportState:       true,
				ImportStateIdFunc: importID("%s/" + slug),
				ImportStateVerify: true,
			},
			{
				// Delete it, then create it again with the same slug.
				Config: accWorkspace(ws),
			},
			{
				Config: config("Staging (again)", ""),
				Check:  resource.TestCheckResourceAttr("paradime_environment.test", "slug", slug),
			},
			{
				// Make it the default. Destroying it at the end leaves it, with a warning, to
				// go with the workspace.
				Config: config("Staging (again)", "is_default = true"),
				Check:  resource.TestCheckResourceAttr("paradime_environment.test", "is_default", "true"),
			},
			{
				// The workspace reads the new default on refresh.
				Config: config("Staging (again)", "is_default = true"),
				Check:  resource.TestCheckResourceAttr("paradime_workspace.acc", "default_bolt_environment", slug),
			},
		},
	})
}

func TestAccAgentEnvironment(t *testing.T) {
	ws, bolt, agent := accName("agent"), "tf-acc-bolt", "tf-acc-agent"
	config := func(deferTo string, withBolt bool) string {
		c := accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_environment" "agent" {
  workspace_uid = paradime_workspace.acc.id
  slug          = %q
  type          = "AGENT"
  name          = "Agent"
  %s
}
`, agent, deferTo)
		if withBolt {
			c += fmt.Sprintf(`
resource "paradime_environment" "bolt" {
  workspace_uid = paradime_workspace.acc.id
  slug          = %q
  type          = "SCHEDULER"
  name          = "Bolt"

  # The agent defers to it: Terraform updates the agent before deleting it.
  lifecycle {
    create_before_destroy = true
  }
}
`, bolt)
		}
		return c
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				// Left out, Paradime picks the defer target: the default Bolt environment.
				Config: config("", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("paradime_environment.agent", "defer_to_environment", "paradime_workspace.acc", "default_bolt_environment"),
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_schedule"),
				),
			},
			{
				Config: config(`defer_to_environment = paradime_environment.bolt.slug`, true),
				Check:  resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", bolt),
			},
			{
				// Paradime refuses to delete a Bolt environment an agent defers to. Point the
				// agent back and remove the Bolt environment in one apply: create_before_destroy
				// makes Terraform update the agent first.
				Config: config(`defer_to_environment = paradime_workspace.acc.default_bolt_environment`, false),
				Check:  resource.TestCheckResourceAttrPair("paradime_environment.agent", "defer_to_environment", "paradime_workspace.acc", "default_bolt_environment"),
			},
			{
				Config:      config(`defer_to_schedule = "tf-acc-no-such-schedule"`, false),
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
		},
	})
}

func TestAccWarehouseConnection(t *testing.T) {
	ws := accName("conn")
	bolt := func(schema string) string {
		return fmt.Sprintf(`
resource "paradime_warehouse_connection" "bolt" {
  workspace_uid    = paradime_workspace.acc.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.acc.default_bolt_environment
  name             = "DuckDB"
  target_name      = "prod"
  threads          = 4
  duckdb = {
    connection_type = "DUCKDB"
    schema          = %q
    profile         = "path: ':memory:'"
  }
}
`, schema)
	}
	second := func(isDefault string) string {
		return `
resource "paradime_warehouse_connection" "second" {
  workspace_uid    = paradime_workspace.acc.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.acc.default_bolt_environment
  connection_id    = "second"
  name             = "DuckDB (second)"
  target_name      = "prod"
  threads          = 2
  ` + isDefault + accDuckDB + `
}
`
	}
	others := `
resource "paradime_warehouse_connection" "agent" {
  workspace_uid    = paradime_workspace.acc.id
  scope            = "AGENT"
  environment_slug = paradime_workspace.acc.default_agent_environment
  name             = "DuckDB (agent)"
  target_name      = "agent"
  threads          = 1
` + accDuckDB + `
}

resource "paradime_warehouse_connection" "development" {
  workspace_uid = paradime_workspace.acc.id
  scope         = "DEVELOPMENT_SHARED"
  name          = "DuckDB (development)"
  target_name   = "dev"

  # The schema and profile are each user's own, set in their IDE onboarding.
  duckdb = {
    connection_type = "DUCKDB"
  }
}
`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: accWorkspace(ws) + bolt("main") + others,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_warehouse_connection.bolt", "type", "DUCKDB"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.bolt", "is_default", "true"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.agent", "is_default", "true"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.development", "id", "DEVELOPMENT_SHARED/default"),
				),
			},
			{
				// Change a setting, and add a second connection to the Bolt environment.
				Config: accWorkspace(ws) + bolt("analytics") + second("") + others,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_warehouse_connection.bolt", "duckdb.schema", "analytics"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.second", "is_default", "false"),
				),
			},
			{
				ResourceName: "paradime_warehouse_connection.bolt",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					ws := s.RootModule().Resources["paradime_workspace.acc"].Primary.ID
					return ws + "/" + s.RootModule().Resources["paradime_warehouse_connection.bolt"].Primary.ID, nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"duckdb.profile"},
			},
			{
				// Remove the default and make the second one the default in one apply.
				Config: accWorkspace(ws) + second("is_default = true") + others,
				Check:  resource.TestCheckResourceAttr("paradime_warehouse_connection.second", "is_default", "true"),
			},
			{
				// A connection Paradime can't open is refused, and nothing is saved.
				Config: accWorkspace(ws) + second("is_default = true") + others + `
resource "paradime_warehouse_connection" "refused" {
  workspace_uid    = paradime_workspace.acc.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.acc.default_bolt_environment
  connection_id    = "refused"
  name             = "Refused"
  target_name      = "prod"
  threads          = 1
  redshift = {
    host_name = "127.0.0.1"
    port      = "1"
    database  = "analytics"
    schema    = "dbt"
    username  = "tf_acc"
    password  = "not-a-password"
  }
}
`,
				ExpectError: regexp.MustCompile(`CONNECTION_TEST_FAILED`),
			},
		},
	})
}

// TestAccProductionEnvironment imports the provider workspace's built-in production
// environment and checks it reads back as the API holds it. It changes nothing: destroying
// it only removes it from the state.
func TestAccProductionEnvironment(t *testing.T) {
	config := `
resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "production"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        config,
				ResourceName:  "paradime_environment.production",
				ImportState:   true,
				ImportStateId: "production",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources", len(states))
					}
					attrs := states[0].Attributes
					for name, want := range map[string]string{"slug": "production", "type": "SCHEDULER", "is_default": "true"} {
						if attrs[name] != want {
							return fmt.Errorf("%s = %q, want %q", name, attrs[name], want)
						}
					}
					return nil
				},
			},
			{
				// Creating it is refused before any API call.
				Config:      config,
				ExpectError: regexp.MustCompile(`Import it to manage it`),
			},
		},
	})
}

func TestAccEnvironmentErrors(t *testing.T) {
	ws := accName("err")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: accWorkspace(ws) + `
resource "paradime_environment" "test" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "staging"
  type          = "SCHEDULER"
  name          = "Staging"
  dbt_version   = "0.0-not-a-version"
}
`,
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED`),
			},
			{
				// Two resources with one slug and different settings: the second is a
				// CONFLICT, and the error suggests an import.
				Config: accWorkspace(ws) + `
resource "paradime_environment" "first" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "staging"
  type          = "SCHEDULER"
  name          = "First"
}

resource "paradime_environment" "second" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "staging"
  type          = "SCHEDULER"
  name          = "Second"
  depends_on    = [paradime_environment.first]
}
`,
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*import it`),
			},
		},
	})
}

func accPreCheck(t *testing.T) {
	for _, env := range []string{envEndpoint, envAPISecret, envWorkspaceUID} {
		if os.Getenv(env) == "" {
			t.Fatalf("%s must be set for acceptance tests", env)
		}
	}
}
