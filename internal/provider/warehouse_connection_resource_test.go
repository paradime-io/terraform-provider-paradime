package provider

import (
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func duckdbConnection(name, body string) string {
	return `
resource "paradime_warehouse_connection" "` + name + `" {
  scope            = "SCHEDULER"
  environment_slug = "production"
  target_name      = "prod"
  threads          = 4
` + body + `
}
`
}

func TestWarehouseConnectionLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_warehouse_connection.main"
	config := func(body string) string {
		return api.providerConfig() + duckdbConnection("main", body)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			api.do(func() {
				if len(api.connections) != 0 {
					t.Errorf("connections left after destroy: %v", api.connections)
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`
  name = "DuckDB"
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "SCHEDULER/production/default"),
					resource.TestCheckResourceAttr(addr, "connection_id", "default"),
					resource.TestCheckResourceAttr(addr, "type", "DUCKDB"),
					resource.TestCheckResourceAttr(addr, "is_default", "true"),
					resource.TestCheckResourceAttr(addr, "duckdb.schema", "main"),
					resource.TestCheckResourceAttr(addr, "duckdb.profile", "path: ':memory:'"),
				),
			},
			{
				// Change a setting and the name: an update, not a replacement.
				Config: config(`
  name = "DuckDB (analytics)"
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "analytics"
    profile         = "path: ':memory:'"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "DuckDB (analytics)"),
					resource.TestCheckResourceAttr(addr, "duckdb.schema", "analytics"),
				),
			},
			{
				// Secrets can't be read back: an import leaves them unset.
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "SCHEDULER/production/default",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"duckdb.profile"},
			},
			{
				// The secret was removed in Paradime: Terraform sets it again.
				PreConfig: func() {
					api.do(func() { delete(api.connections["SCHEDULER/production/default"].Secrets, "profile") })
				},
				Config: config(`
  name = "DuckDB (analytics)"
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "analytics"
    profile         = "path: ':memory:'"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					api.do(func() {
						if api.connections["SCHEDULER/production/default"].Secrets["profile"] != "path: ':memory:'" {
							t.Errorf("profile not set again")
						}
					})
					return nil
				},
			},
			{
				// Switch to another warehouse in place.
				Config: config(`
  name = "Postgres via profile"
  profile_connection = {
    warehouse_type = "TRINO"
    schema         = "analytics"
    profile        = "host: trino.internal"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "type", "TRINO"),
					resource.TestCheckNoResourceAttr(addr, "duckdb"),
				),
			},
		},
	})
}

// A setting left out of the configuration that Paradime defaults shows no change.
func TestWarehouseConnectionServerDefaults(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + duckdbConnection("sf", `
  name = "Snowflake"
  snowflake = {
    account     = "xy12345"
    role        = "TRANSFORMER"
    database    = "ANALYTICS"
    warehouse   = "TRANSFORMING"
    schema      = "DBT"
    username    = "PARADIME"
    private_key = "-----BEGIN PRIVATE KEY-----"
  }
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("paradime_warehouse_connection.sf", "type", "SNOWFLAKE"),
				resource.TestCheckNoResourceAttr("paradime_warehouse_connection.sf", "snowflake.use_key_pair_auth"),
			),
		}},
	})
}

func TestWarehouseConnectionDefault(t *testing.T) {
	api := newFakeAPI(t)
	first := duckdbConnection("first", `
  name = "First"
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`)
	second := func(isDefault string) string {
		return duckdbConnection("second", `
  connection_id = "second"
  name          = "Second"
  `+isDefault+`
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`)
	}
	isDefault := func(key string, want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			api.do(func() {
				if c := api.connections[key]; c == nil || c.IsDefault != want {
					t.Errorf("%s: is_default = %v, want %v", key, c != nil && c.IsDefault, want)
				}
			})
			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// The first connection of an environment is its default.
				Config: api.providerConfig() + first,
			},
			{
				Config: api.providerConfig() + first + second(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_warehouse_connection.first", "is_default", "true"),
					resource.TestCheckResourceAttr("paradime_warehouse_connection.second", "is_default", "false"),
				),
			},
			{
				Config:      api.providerConfig() + first + second("is_default = false"),
				ExpectError: regexp.MustCompile(`set\s+.is_default = true.\s+on\s+that\s+one`),
			},
			{
				// Remove the default and make the other one the default in one apply: the
				// delete waits for the new default.
				Config: api.providerConfig() + second("is_default = true"),
				Check:  isDefault("SCHEDULER/production/second", true),
			},
		},
	})
}

func TestWarehouseConnectionDeleteGivesUp(t *testing.T) {
	api := newFakeAPI(t)
	defer func(timeout, interval time.Duration) { defaultWaitTimeout, defaultPollInterval = timeout, interval }(defaultWaitTimeout, defaultPollInterval)
	defaultWaitTimeout, defaultPollInterval = 300*time.Millisecond, 50*time.Millisecond

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + duckdbConnection("main", `
  name = "DuckDB"
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`),
			},
			{
				// Another connection, made outside Terraform, keeps the environment busy.
				PreConfig: func() {
					api.do(func() {
						api.connections["SCHEDULER/production/other"] = &fakeConnection{
							Scope: "SCHEDULER", EnvironmentSlug: "production", ConnectionID: "other", Adapter: "duckdb",
							Settings: map[string]any{}, Secrets: map[string]string{},
						}
					})
				},
				Config:      api.providerConfig(),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*other connections after 300ms`),
			},
			{
				PreConfig: func() { api.do(func() { delete(api.connections, "SCHEDULER/production/other") }) },
				Config:    api.providerConfig(),
			},
		},
	})
}

func TestWarehouseConnectionErrors(t *testing.T) {
	api := newFakeAPI(t)
	step := func(body string, want string) resource.TestStep {
		return resource.TestStep{Config: api.providerConfig() + body, ExpectError: regexp.MustCompile(want)}
	}
	duckdb := `
  duckdb = {
    connection_type = "DUCKDB"
    schema          = "main"
    profile         = "path: ':memory:'"
  }
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			step(duckdbConnection("c", `
  name = "Unreachable"
  redshift = {
    host_name = "unreachable.example.com"
    port      = "5439"
    database  = "analytics"
    schema    = "dbt"
    username  = "paradime"
    password  = "secret"
  }
`), `CONNECTION_TEST_FAILED`),
			step(`
resource "paradime_warehouse_connection" "c" {
  scope            = "SCHEDULER"
  environment_slug = "no-such-environment"
  name             = "C"
  target_name      = "prod"
  threads          = 1
`+duckdb+`
}
`, `NOT_FOUND`),
			step(`
resource "paradime_warehouse_connection" "c" {
  scope       = "SCHEDULER"
  name        = "C"
  target_name = "prod"
  threads     = 1
`+duckdb+`
}
`, `A SCHEDULER connection names its environment`),
			step(`
resource "paradime_warehouse_connection" "c" {
  scope            = "COST"
  environment_slug = "production"
  name             = "C"
`+duckdb+`
}
`, `(?s)belongs to no environment.*COST connection has no .name.`),
			step(`
resource "paradime_warehouse_connection" "c" {
  scope       = "DEVELOPMENT_SHARED"
  name        = "C"
  target_name = "dev"
  threads     = 4
`+duckdb+`
}
`, `Each user sets their own threads`),
			step(`
resource "paradime_warehouse_connection" "c" {
  scope       = "DEVELOPMENT_SHARED"
  name        = "C"
  target_name = "dev"
  snowflake = {
    account  = "xy12345"
    username = "someone"
  }
}
`, `Set by each user`),
			step(duckdbConnection("c", `
  name = "C"
`), `Set one of .snowflake.`),
			step(duckdbConnection("c", `
  name = "C"
  databricks = { host = "h" }
`+duckdb), `(?s)Invalid Attribute Combination`),
		},
	})
}

func TestWarehouseConnectionImportIDs(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-other")
	shared := `
resource "paradime_warehouse_connection" "dev" {
  workspace_uid = "ws-other"
  scope         = "DEVELOPMENT_SHARED"
  name          = "Shared"
  target_name   = "dev"
  bigquery = {
    connection_type = "OAUTH"
    location        = "EU"
    project_id      = "analytics"
  }
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + shared,
				Check:  resource.TestCheckResourceAttr("paradime_warehouse_connection.dev", "id", "DEVELOPMENT_SHARED/default"),
			},
			{
				ResourceName:      "paradime_warehouse_connection.dev",
				ImportState:       true,
				ImportStateId:     "ws-other/DEVELOPMENT_SHARED/default",
				ImportStateVerify: true,
			},
			{
				ResourceName:  "paradime_warehouse_connection.dev",
				ImportState:   true,
				ImportStateId: "ws-other/SCHEDULER/default",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}
