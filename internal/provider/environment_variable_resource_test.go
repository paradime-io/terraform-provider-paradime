package provider

import (
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// vars returns the fake's variables of ws-1 in a scope: "" for the workspace's.
func (f *fakeAPI) vars(scope string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for k, v := range variables(f.workspaces["ws-1"])[scope] {
		out[k] = v
	}
	return out
}

// expectVars checks the fake holds exactly these variables in a scope.
func (f *fakeAPI) expectVars(t *testing.T, scope string, want map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.vars(scope)
		if len(got) != len(want) {
			t.Errorf("scope %q: variables %v, want %v", scope, got, want)
			return nil
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("scope %q: %s = %q, want %q", scope, k, got[k], v)
			}
		}
		return nil
	}
}

func variableConfig(name, body string) string {
	return `
resource "paradime_environment_variable" "` + name + `" {
` + body + `
}
`
}

func TestEnvironmentVariableLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const ws, env = "paradime_environment_variable.ws", "paradime_environment_variable.env"
	config := func(wsName, wsValue, envBody string) string {
		return api.providerConfig() + variableConfig("ws", `
  name  = "`+wsName+`"
  value = "`+wsValue+`"
`) + variableConfig("env", envBody)
	}
	production := `
  environment_slug = "production"
  name             = "DBT_TARGET"
  value            = "prod"
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if err := api.expectVars(t, "", nil)(s); err != nil {
				return err
			}
			return api.expectVars(t, "production", nil)(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config("SNOWFLAKE_ROLE", "TRANSFORMER", production),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ws, "id", "WORKSPACE/SNOWFLAKE_ROLE"),
					resource.TestCheckNoResourceAttr(ws, "environment_slug"),
					resource.TestCheckResourceAttr(env, "id", "ENVIRONMENT/production/DBT_TARGET"),
					api.expectVars(t, "", map[string]string{"SNOWFLAKE_ROLE": "TRANSFORMER"}),
					api.expectVars(t, "production", map[string]string{"DBT_TARGET": "prod"}),
				),
			},
			{
				// A new value: an update in place.
				Config: config("SNOWFLAKE_ROLE", "REPORTER", production),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ws, plancheck.ResourceActionUpdate)},
				},
				Check: api.expectVars(t, "", map[string]string{"SNOWFLAKE_ROLE": "REPORTER"}),
			},
			{
				// A new name renames the variable in place, keeping its value.
				PreConfig: func() { api.do(func() { variables(api.workspaces["ws-1"])[""]["SNOWFLAKE_ROLE"] = "set outside" }) },
				Config:    config("DBT_ROLE", "REPORTER", production),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(ws, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(ws, tfjsonpath.New("id"), knownvalue.StringExact("WORKSPACE/DBT_ROLE")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ws, "id", "WORKSPACE/DBT_ROLE"),
					api.expectVars(t, "", map[string]string{"DBT_ROLE": "set outside"}),
				),
			},
			{
				// A new name and value: a rename, then a write.
				Config: config("DBT_ROLE_2", "ANALYST", production),
				Check:  api.expectVars(t, "", map[string]string{"DBT_ROLE_2": "ANALYST"}),
			},
			{
				ResourceName:            ws,
				ImportState:             true,
				ImportStateId:           "WORKSPACE/DBT_ROLE_2",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				ResourceName:            env,
				ImportState:             true,
				ImportStateId:           "ENVIRONMENT/production/DBT_TARGET",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				// Deleted outside Terraform: created again.
				PreConfig: func() { api.do(func() { delete(variables(api.workspaces["ws-1"])["production"], "DBT_TARGET") }) },
				Config:    config("DBT_ROLE_2", "ANALYST", production),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(env, plancheck.ResourceActionCreate)},
				},
				Check: api.expectVars(t, "production", map[string]string{"DBT_TARGET": "prod"}),
			},
			{
				// Another environment: a replacement.
				Config: config("DBT_ROLE_2", "ANALYST", `
  environment_slug = "dinoai"
  name             = "DBT_TARGET"
  value            = "prod"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(env, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					api.expectVars(t, "production", nil),
					api.expectVars(t, "dinoai", map[string]string{"DBT_TARGET": "prod"}),
				),
			},
		},
	})
}

// A variable that exists in Paradime is not taken over: the error suggests an import.
func TestEnvironmentVariableExists(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() { variables(api.workspaces["ws-1"])[""] = map[string]string{"DBT_TARGET": "outside"} })
	config := api.providerConfig() + variableConfig("v", `
  name  = "DBT_TARGET"
  value = "prod"
`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+variable.*terraform import <address>\s+WORKSPACE/DBT_TARGET`),
			},
			{
				ResourceName:       "paradime_environment_variable.v",
				Config:             config,
				ImportState:        true,
				ImportStatePersist: true,
				ImportStateId:      "WORKSPACE/DBT_TARGET",
			},
			{
				// Imported, the value is set from the configuration.
				Config: config,
				Check:  api.expectVars(t, "", map[string]string{"DBT_TARGET": "prod"}),
			},
		},
	})
}

func TestEnvironmentVariableErrors(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + variableConfig("v", `
  name  = "1_BAD"
  value = "x"
`),
				ExpectError: regexp.MustCompile(`must start with a letter or .\_.`),
			},
			{
				Config: api.providerConfig() + variableConfig("v", `
  name  = "EMPTY"
  value = ""
`),
				ExpectError: regexp.MustCompile(`Paradime refuses an empty value`),
			},
			{
				Config: api.providerConfig() + variableConfig("v", `
  name  = "NUL"
  value = "a\u0000b"
`),
				ExpectError: regexp.MustCompile(`NUL character`),
			},
			{
				Config: api.providerConfig() + variableConfig("v", `
  environment_slug = "no-such-environment"
  name             = "X"
  value            = "x"
`),
				ExpectError: regexp.MustCompile(`NOT_FOUND.*no-such-environment`),
			},
			{
				// Renaming onto a name another variable has.
				Config: api.providerConfig() + variableConfig("a", `
  name  = "A"
  value = "a"
`) + variableConfig("b", `
  name  = "B"
  value = "b"
`),
			},
			{
				Config: api.providerConfig() + variableConfig("a", `
  name  = "B"
  value = "a"
`) + variableConfig("b", `
  name  = "B"
  value = "b"
`),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*Another variable already has the name "B"`),
			},
			{
				Config: api.providerConfig(),
			},
			{
				Config:        api.providerConfig() + variableConfig("v", `name = "X"`+"\n"+`value = "x"`),
				ResourceName:  "paradime_environment_variable.v",
				ImportState:   true,
				ImportStateId: "PRODUCTION/X",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
			{
				Config:        api.providerConfig() + variableConfig("v", `name = "X"`+"\n"+`value = "x"`),
				ResourceName:  "paradime_environment_variable.v",
				ImportState:   true,
				ImportStateId: "ENVIRONMENT/X",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

// Terraform writes the variables of one scope in parallel; a write Paradime refuses as busy
// is retried.
func TestEnvironmentVariablesInParallel(t *testing.T) {
	oldTimeout, oldInterval := scopeBusyTimeout, scopeBusyInterval
	scopeBusyTimeout, scopeBusyInterval = 5*time.Second, 10*time.Millisecond
	t.Cleanup(func() { scopeBusyTimeout, scopeBusyInterval = oldTimeout, oldInterval })

	api := newFakeAPI(t)
	api.do(func() { api.account().busyWrites = 3 })
	config := api.providerConfig()
	want := map[string]string{}
	for _, name := range []string{"A", "B", "C", "D", "E"} {
		config += variableConfig(name, `
  name  = "`+name+`"
  value = "value of `+name+`"
`)
		want[name] = "value of " + name
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectVars(t, "", nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  api.expectVars(t, "", want),
			},
			{
				// Busy for longer than the timeout: the error is Paradime's.
				PreConfig: func() {
					scopeBusyTimeout = 50 * time.Millisecond
					api.do(func() { api.account().busyWrites = 1000 })
				},
				Config:      api.providerConfig(),
				ExpectError: regexp.MustCompile(`CONFLICT.*in progress`),
			},
			{
				PreConfig: func() { api.do(func() { api.account().busyWrites = 0 }) },
				Config:    api.providerConfig(),
			},
		},
	})
}

// A variable of an environment deleted outside Terraform is gone with it.
func TestEnvironmentVariableOfDeletedEnvironment(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"
}
` + variableConfig("v", `
  environment_slug = paradime_environment.ci.slug
  name             = "X"
  value            = "x"
`),
			},
			{
				PreConfig: func() { api.do(func() { delete(api.environments, "ci") }) },
				Config:    api.providerConfig(),
			},
		},
	})
}

func TestEnvironmentVariablesDataSource(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		variables(api.workspaces["ws-1"])[""] = map[string]string{"B": "b", "A": "a"}
		variables(api.workspaces["ws-1"])["production"] = map[string]string{"P": "p"}
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
data "paradime_environment_variables" "workspace" {}

data "paradime_environment_variables" "production" {
  environment_slug = "production"
}

data "paradime_environment_variables" "agent" {
  environment_slug = "dinoai"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.paradime_environment_variables.workspace", "names.#", "2"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.workspace", "names.0", "A"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.workspace", "names.1", "B"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.production", "names.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.production", "names.0", "P"),
					resource.TestCheckResourceAttr("data.paradime_environment_variables.agent", "names.#", "0"),
				),
			},
			{
				Config: api.providerConfig() + `
data "paradime_environment_variables" "missing" {
  environment_slug = "no-such-environment"
}
`,
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
		},
	})
}
