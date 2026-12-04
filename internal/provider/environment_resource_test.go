package provider

import (
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var testProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"paradime": providerserver.NewProtocol6WithError(New("test")()),
}

// These tests run the real Terraform binary against the fake API, whose rules follow the
// backend's. They need no credentials; set TF_ACC_TERRAFORM_PATH to use a local Terraform
// instead of downloading one. After each apply, the test framework also checks that a new
// plan is empty, so a value that reads back differently from how it was planned fails.

// slugs lists the fake's environments, sorted.
func (f *fakeAPI) slugs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	slugs := make([]string, 0, len(f.environments))
	for slug := range f.environments {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	return slugs
}

// expectOnly checks, after destroy, that only these environments are left.
func (f *fakeAPI) expectOnly(t *testing.T, want ...string) func(*terraform.State) error {
	return func(*terraform.State) error {
		if got := strings.Join(f.slugs(), ","); got != strings.Join(want, ",") {
			t.Errorf("environments after destroy: %s, want %s", got, strings.Join(want, ","))
		}
		return nil
	}
}

func TestEnvironmentLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	staging := func(body string) string {
		return api.providerConfig() + `
resource "paradime_environment" "staging" {
  slug = "staging"
  type = "SCHEDULER"
` + body + `
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{
				Config: staging(`
  name        = "Staging"
  branch      = "develop"
  dbt_version = "1.9-latest"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.staging", "id", "staging"),
					resource.TestCheckResourceAttr("paradime_environment.staging", "branch", "develop"),
					resource.TestCheckResourceAttr("paradime_environment.staging", "dbt_version", "1.9-latest"),
					resource.TestCheckResourceAttr("paradime_environment.staging", "is_default", "false"),
					resource.TestCheckResourceAttr("paradime_environment.staging", "created_at", "2026-12-04T10:00:00Z"),
					resource.TestCheckNoResourceAttr("paradime_environment.staging", "defer_to_environment"),
					resource.TestCheckNoResourceAttr("paradime_environment.staging", "defer_to_schedule"),
				),
			},
			{
				// Removing branch and dbt_version falls back to the workspace's.
				Config: staging(`name = "Pre-prod"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.staging", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.staging", "name", "Pre-prod"),
					resource.TestCheckNoResourceAttr("paradime_environment.staging", "branch"),
					resource.TestCheckNoResourceAttr("paradime_environment.staging", "dbt_version"),
				),
			},
			{
				ResourceName:      "paradime_environment.staging",
				ImportState:       true,
				ImportStateId:     "staging",
				ImportStateVerify: true,
			},
			{
				// Someone sets a branch in the UI: Terraform sets it back to the workspace's.
				PreConfig: func() {
					api.do(func() {
						branch := "hotfix"
						api.environments["staging"].Branch = &branch
					})
				},
				Config: staging(`name = "Pre-prod"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.staging", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckNoResourceAttr("paradime_environment.staging", "branch"),
			},
			{
				// Changing the slug replaces the environment.
				Config: api.providerConfig() + `
resource "paradime_environment" "staging" {
  slug = "pre-prod"
  type = "SCHEDULER"
  name = "Pre-prod"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.staging", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: func(*terraform.State) error {
					if got := strings.Join(api.slugs(), ","); got != "dinoai,pre-prod,production" {
						t.Errorf("environments: %s", got)
					}
					return nil
				},
			},
		},
	})
}

func TestAgentEnvironmentDeferTarget(t *testing.T) {
	api := newFakeAPI(t)
	agent := func(body string) string {
		return api.providerConfig() + `
resource "paradime_environment" "agent" {
  slug = "review"
  type = "AGENT"
  name = "Review agent"
` + body + `
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{
				// Left out, Paradime points a new agent environment at the default Bolt
				// environment, and the next plan is empty.
				Config: agent(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "production"),
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_schedule"),
				),
			},
			{
				Config: agent(`defer_to_schedule = "nightly"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_environment"),
					resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_schedule", "nightly"),
				),
			},
			{
				// Removing it from the configuration keeps the current target.
				Config: agent(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_schedule", "nightly"),
			},
			{
				// Back to an environment, created in the same apply.
				Config: agent(`defer_to_environment = paradime_environment.ci.slug`) + `
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"

  # Agents defer to it: Terraform updates them before deleting it.
  lifecycle {
    create_before_destroy = true
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "ci"),
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_schedule"),
				),
			},
			{
				// Someone deletes the agent environment in the UI: Terraform creates it again.
				PreConfig: func() { api.do(func() { delete(api.environments, "review") }) },
				Config: agent(`defer_to_environment = paradime_environment.ci.slug`) + `
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"

  # Agents defer to it: Terraform updates them before deleting it.
  lifecycle {
    create_before_destroy = true
  }
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_environment.agent", plancheck.ResourceActionCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "ci"),
			},
			{
				// Point the agent elsewhere and remove its old target in one apply: with
				// create_before_destroy, Terraform updates the agent before deleting ci.
				Config: agent(`defer_to_schedule = "nightly"`),
				Check:  resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_schedule", "nightly"),
			},
			{
				// A target that doesn't exist is the API's NOT_FOUND.
				Config:      agent(`defer_to_schedule = "weekly"`),
				ExpectError: regexp.MustCompile(`no Bolt schedule with slug\s+"weekly"`),
			},
		},
	})
}

func TestDefaultEnvironment(t *testing.T) {
	api := newFakeAPI(t)
	config := func(stagingDefault bool) string {
		production, staging := "is_default = true", ""
		if stagingDefault {
			production, staging = "", "is_default = true"
		}
		return api.providerConfig() + `
import {
  to = paradime_environment.production
  id = "production"
}

resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "Production"
  ` + production + `
}

resource "paradime_environment" "staging" {
  slug = "staging"
  type = "SCHEDULER"
  name = "Staging"
  ` + staging + `
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Destroying the production environment only removes it from the state.
		CheckDestroy: api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.staging", "is_default", "true"),
					// Read again after staging took the default.
					resource.TestCheckResourceAttr("paradime_environment.production", "is_default", "true"),
				),
				// production read is_default before staging took it: the refresh shows it.
				ExpectNonEmptyPlan: false,
			},
			{
				// Someone moves the default in the UI: Terraform moves it back.
				PreConfig: func() {
					api.do(func() {
						api.environments["staging"].IsDefault = false
						api.environments["production"].IsDefault = true
					})
				},
				Config: config(true),
				Check:  resource.TestCheckResourceAttr("paradime_environment.staging", "is_default", "true"),
			},
			{
				// The default can't be deleted: it leaves the state, with a warning, and stays.
				PreConfig: func() { shortDeferWait(t, 300*time.Millisecond) },
				Config: api.providerConfig() + `
resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "Production"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						if _, ok := s.RootModule().Resources["paradime_environment.staging"]; ok {
							t.Error("staging is still in the state")
						}
						var env *fakeEnvironment
						api.do(func() { env = api.environments["staging"] })
						if env == nil || !env.IsDefault {
							t.Error("staging was deleted, or is no longer the default")
						}
						return nil
					},
				),
			},
			{
				// Import it again.
				Config: config(true) + `
import {
  to = paradime_environment.staging
  id = "staging"
}
`,
			},
			{
				// Moving the default to production first lets staging go.
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.production", "is_default", "true"),
					// staging's state says true until the next refresh: it had no change to
					// apply, so Terraform did not read it again. Paradime has it right.
					func(*terraform.State) error {
						var got bool
						api.do(func() { got = api.environments["staging"].IsDefault })
						if got {
							t.Error("staging is still the default")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestProductionEnvironment(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{
				// It can't be created: the error says to import it, before any API call.
				Config: api.providerConfig() + `
resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "Production"
}
`,
				ExpectError: regexp.MustCompile(`Import it to manage it`),
			},
			{
				// Import it and change it.
				Config: api.providerConfig() + `
import {
  to = paradime_environment.production
  id = "production"
}

resource "paradime_environment" "production" {
  slug   = "production"
  type   = "SCHEDULER"
  name   = "Prod"
  branch = "main"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.production", "name", "Prod"),
					resource.TestCheckResourceAttr("paradime_environment.production", "branch", "main"),
					resource.TestCheckResourceAttr("paradime_environment.production", "is_default", "true"),
				),
			},
		},
	})
	if n := api.requests["adminCreateEnvironment"]; n != 0 {
		t.Errorf("createEnvironment called %d times, want 0", n)
	}
	if n := api.requests["adminDeleteEnvironment"]; n != 0 {
		t.Errorf("deleteEnvironment called %d times, want 0", n)
	}
}

func TestEnvironmentSlugConflict(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		api.environments["staging"] = &fakeEnvironment{Slug: "staging", Type: "SCHEDULER", Name: "Staging (UI)"}
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "staging" {
  slug = "staging"
  type = "SCHEDULER"
  name = "Staging"
}
`,
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*import it`),
			},
			{
				// The same settings adopt it: Paradime returns the existing environment.
				Config: api.providerConfig() + `
resource "paradime_environment" "staging" {
  slug = "staging"
  type = "SCHEDULER"
  name = "Staging (UI)"
}
`,
				Check: resource.TestCheckResourceAttr("paradime_environment.staging", "id", "staging"),
			},
		},
	})
}

func TestEnvironmentValidation(t *testing.T) {
	api := newFakeAPI(t)
	invalid := map[string]struct{ body, err string }{
		"is_default false":      {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `is_default = false`, `is_default can only be true`},
		"defer on bolt":         {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `defer_to_environment = "production"`, `Only agent environments defer`},
		"both defer targets":    {`type = "AGENT"` + "\n" + `name = "X"` + "\n" + `defer_to_environment = "production"` + "\n" + `defer_to_schedule = "nightly"`, `Invalid Attribute Combination`},
		"unknown type":          {`type = "STAGING"` + "\n" + `name = "X"`, `value must be one of`},
		"bad slug":              {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `slug = "Staging_1"`, `lowercase letters and digits`},
		"slug too long":         {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `slug = "` + strings.Repeat("a", 81) + `"`, `string length must be between 1 and 80`},
		"padded name":           {`type = "SCHEDULER"` + "\n" + `name = " X "`, `must not be blank`},
		"blank branch":          {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `branch = ""`, `string length must be at least 1`},
		"unsupported dbt (API)": {`type = "SCHEDULER"` + "\n" + `name = "X"` + "\n" + `dbt_version = "0.1"`, `VALIDATION_FAILED: dbt version "0.1"`},
	}
	names := make([]string, 0, len(invalid))
	for name := range invalid {
		names = append(names, name)
	}
	sort.Strings(names)
	steps := make([]resource.TestStep, 0, len(names))
	for _, name := range names {
		c := invalid[name]
		steps = append(steps, resource.TestStep{
			Config:      api.providerConfig() + "resource \"paradime_environment\" \"x\" {\n" + c.body + "\n}\n",
			ExpectError: regexp.MustCompile(c.err),
		})
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: testProviderFactories, Steps: steps})

	// Only the dbt version is left for the API to refuse.
	if got := api.requests["adminCreateEnvironment"]; got != 1 {
		t.Errorf("createEnvironment called %d times, want 1", got)
	}
}

func TestDataSources(t *testing.T) {
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_environment" "staging" {
  slug   = "staging"
  type   = "SCHEDULER"
  name   = "Staging"
  branch = "develop"
}

data "paradime_workspace" "this" {}

data "paradime_environment" "staging" {
  slug = paradime_environment.staging.slug
}

data "paradime_environment" "dinoai" {
  slug = "dinoai"
  type = "AGENT"
}

data "paradime_environments" "bolt" {
  type       = "SCHEDULER"
  depends_on = [paradime_environment.staging]
}

data "paradime_environments" "all" {
  depends_on = [paradime_environment.staging]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.paradime_workspace.this", "uid", "ws-1"),
					resource.TestCheckResourceAttr("data.paradime_workspace.this", "supported_dbt_versions.#", "2"),
					resource.TestCheckResourceAttr("data.paradime_environment.staging", "name", "Staging"),
					resource.TestCheckResourceAttr("data.paradime_environment.staging", "type", "SCHEDULER"),
					resource.TestCheckResourceAttr("data.paradime_environment.staging", "branch", "develop"),
					resource.TestCheckNoResourceAttr("data.paradime_environment.staging", "dbt_version"),
					resource.TestCheckResourceAttr("data.paradime_environment.staging", "variable_names.0", "DBT_TARGET"),
					resource.TestCheckResourceAttr("data.paradime_environment.staging", "has_warehouse_connection", "false"),
					resource.TestCheckResourceAttr("data.paradime_environment.dinoai", "defer_to_environment", "production"),
					resource.TestCheckResourceAttr("data.paradime_environment.dinoai", "is_default", "true"),
					resource.TestCheckResourceAttr("data.paradime_environments.bolt", "environments.#", "2"),
					resource.TestCheckResourceAttr("data.paradime_environments.bolt", "environments.0.slug", "production"),
					resource.TestCheckResourceAttr("data.paradime_environments.bolt", "environments.1.slug", "staging"),
					resource.TestCheckResourceAttr("data.paradime_environments.all", "environments.#", "3"),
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
	api.addWorkspace("ws-provider")
	api.addWorkspace("ws-other")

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
				ResourceName:      "paradime_environment.other_ws",
				ImportState:       true,
				ImportStateId:     "ws-other/b",
				ImportStateVerify: true,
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

func TestDeleteGivesUpWhenAgentsKeepDeferring(t *testing.T) {
	timeout, interval := deferWaitTimeout, deferPollInterval
	deferWaitTimeout, deferPollInterval = 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { deferWaitTimeout, deferPollInterval = timeout, interval })

	api := newFakeAPI(t)
	ci := api.providerConfig() + `
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{Config: ci},
			{
				// An agent made in the UI defers to it: the delete waits, then says why.
				PreConfig: func() {
					api.do(func() {
						api.environments["ui-agent"] = &fakeEnvironment{Slug: "ui-agent", Type: "AGENT", Name: "UI agent", DeferEnvironment: "ci"}
					})
				},
				Config:      api.providerConfig(),
				ExpectError: regexp.MustCompile(`(?s)Agent environments\s+"ui-agent"\s+still\s+defer\s+to\s+it\s+after\s+300ms.*create_before_destroy`),
			},
			{
				PreConfig: func() { api.do(func() { delete(api.environments, "ui-agent") }) },
				Config:    api.providerConfig(),
			},
		},
	})
}

// agentConfig is an agent environment "review" with deferTo as its defer setting.
func (f *fakeAPI) agentConfig(deferTo string) string {
	return f.providerConfig() + `
resource "paradime_environment" "agent" {
  slug = "review"
  type = "AGENT"
  name = "Review agent"
  ` + deferTo + `
}
`
}

const ciConfig = `
resource "paradime_environment" "ci" {
  slug = "ci"
  type = "SCHEDULER"
  name = "CI"
}
`

// shortDeferWait makes delete give up waiting for agents quickly, for one test.
func shortDeferWait(t *testing.T, timeout time.Duration) {
	oldTimeout, oldInterval := deferWaitTimeout, deferPollInterval
	deferWaitTimeout, deferPollInterval = timeout, 50*time.Millisecond
	t.Cleanup(func() { deferWaitTimeout, deferPollInterval = oldTimeout, oldInterval })
}

// TestRemovingADeferTargetWithoutCreateBeforeDestroy shows why the docs ask for
// create_before_destroy: without it, Terraform deletes the Bolt environment before it
// updates the agent that referenced it. Paradime refuses, and the error says what to do.
func TestRemovingADeferTargetWithoutCreateBeforeDestroy(t *testing.T) {
	shortDeferWait(t, 300*time.Millisecond)
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{Config: api.agentConfig(`defer_to_environment = paradime_environment.ci.slug`) + ciConfig},
			{
				Config:      api.agentConfig(`defer_to_environment = "production"`),
				ExpectError: regexp.MustCompile(`(?s)Agent environments\s+"review"\s+still\s+defer.*create_before_destroy`),
			},
			{
				// The two-step way works: point the agent elsewhere, then remove ci.
				Config: api.agentConfig(`defer_to_environment = "production"`) + ciConfig,
			},
			{Config: api.agentConfig(`defer_to_environment = "production"`)},
		},
	})
}

// TestRemovingADeferTargetNamedByString covers an agent that names the Bolt environment by
// a plain string: Terraform doesn't order the two changes, so the delete waits for the
// agent to move.
func TestRemovingADeferTargetNamedByString(t *testing.T) {
	shortDeferWait(t, 30*time.Second) // the cap, not the wait: the delete returns once the agent changes
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectOnly(t, "dinoai", "production"),
		Steps: []resource.TestStep{
			{Config: api.providerConfig() + ciConfig},
			{Config: api.agentConfig(`defer_to_environment = "ci"`) + ciConfig},
			{
				Config: api.agentConfig(`defer_to_environment = "production"`),
				Check:  resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "production"),
			},
		},
	})
}
