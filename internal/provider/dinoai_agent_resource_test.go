package provider

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// agentConfig declares paradime_dinoai_agent.<name> with the required fields and body.
func agentConfig(name, body string) string {
	return `
resource "paradime_dinoai_agent" "` + name + `" {
  role      = "Analytics engineer"
  goal      = "Keep the dbt project healthy"
  backstory = "Knows the warehouse"
` + body + `
}
`
}

// agentSlugs lists the fake's agents in ws-1, sorted.
func (f *fakeAPI) agentSlugs() []string {
	var slugs []string
	f.do(func() {
		for slug := range f.agents() {
			slugs = append(slugs, slug)
		}
	})
	sort.Strings(slugs)
	return slugs
}

func (f *fakeAPI) expectAgents(t *testing.T, want ...string) func(*terraform.State) error {
	return func(*terraform.State) error {
		if got := strings.Join(f.agentSlugs(), ","); got != strings.Join(want, ",") {
			t.Errorf("agents: %s, want %s", got, strings.Join(want, ","))
		}
		return nil
	}
}

func TestDinoAIAgentLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_dinoai_agent.main"
	full := `
  slug               = "analyst"
  name               = "Analyst"
  version            = 2
  model              = "OPUS"
  model_family       = "anthropic"
  fallback           = "NONE"
  environment        = "dinoai"
  slack_bot_name     = "Analyst Bot"
  slack_bot_icon_url = "https://example.com/dino.png"
  tools = {
    mode  = "ALLOWLIST"
    names = ["read_file", "run_sql_query"]
  }
  mcp_tools = {
    mode = "DENYLIST"
  }
  slack = {
    channel = "#data"
  }
  ms_teams = {
    team      = "Data"
    channel   = "General"
    answer_in = "CHANNEL"
    updates   = "FINAL"
  }
  jira = {
    default_watchers = ["ana@example.com", "bo@example.com"]
  }
  git_writes = {
    comment = true
  }
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectAgents(t),
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + agentConfig("main", `
  slug = "analyst"
  name = "Analyst"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "analyst"),
					resource.TestCheckResourceAttr(addr, "version", "1"),
					resource.TestCheckNoResourceAttr(addr, "model"),
					resource.TestCheckNoResourceAttr(addr, "environment"),
					resource.TestCheckNoResourceAttr(addr, "tools"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
				),
			},
			{
				// Every setting changes in place.
				Config: api.providerConfig() + agentConfig("main", full),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "environment", "dinoai"),
					resource.TestCheckResourceAttr(addr, "tools.names.#", "2"),
					resource.TestCheckResourceAttr(addr, "mcp_tools.names.#", "0"),
					resource.TestCheckResourceAttr(addr, "slack.answer_in", "THREAD"),
					resource.TestCheckResourceAttr(addr, "slack.updates", "ALL"),
					resource.TestCheckResourceAttr(addr, "ms_teams.updates", "FINAL"),
					resource.TestCheckResourceAttr(addr, "git_writes.comment", "true"),
					resource.TestCheckResourceAttr(addr, "git_writes.merge", "false"),
					resource.TestCheckResourceAttr(addr, "version", "2"),
					func(*terraform.State) error {
						api.do(func() {
							spec := api.agents()["analyst"].Spec
							if spec["model"] != "OPUS" || spec["fallback"] != "NONE" || spec["environment"] != "dinoai" {
								t.Errorf("spec = %v", spec)
							}
						})
						return nil
					},
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "analyst",
				ImportStateVerify: true,
			},
			{
				// Changed outside Terraform: Terraform sets it back.
				PreConfig: func() {
					api.do(func() {
						a := api.agents()["analyst"]
						a.Name = "Renamed in the UI"
						a.Spec["jira"] = map[string]any{"defaultWatchers": []any{"eve@example.com"}}
					})
				},
				Config: api.providerConfig() + agentConfig("main", full),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "name", "Analyst"),
			},
			{
				// Leaving settings out clears them: the update replaces the whole definition.
				Config: api.providerConfig() + agentConfig("main", `
  slug = "analyst"
  name = "Analyst"
`),
				Check: func(*terraform.State) error {
					api.do(func() {
						a := api.agents()["analyst"]
						for _, field := range []string{"model", "tools", "slack", "jira", "gitWrites", "environment"} {
							if _, ok := a.Spec[field]; ok {
								t.Errorf("%s still set: %v", field, a.Spec)
							}
						}
						if a.BotName != nil || a.IconURL != nil {
							t.Errorf("Slack bot fields still set")
						}
					})
					return nil
				},
			},
			{
				Config: api.providerConfig() + agentConfig("main", `
  slug = "analyst-2"
  name = "Analyst"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: api.expectAgents(t, "analyst-2"),
			},
			{
				// Deleted outside Terraform: Terraform creates it again.
				PreConfig: func() { api.do(func() { delete(api.agents(), "analyst-2") }) },
				Config: api.providerConfig() + agentConfig("main", `
  slug = "analyst-2"
  name = "Analyst"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
				Check: api.expectAgents(t, "analyst-2"),
			},
		},
	})
}

// Left out, the slug is made by Paradime, and kept.
func TestDinoAIAgentMintedSlug(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_dinoai_agent.main"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectAgents(t),
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + agentConfig("main", `name = "Data Analyst"`),
				Check:  resource.TestMatchResourceAttr(addr, "slug", regexp.MustCompile(`^data-analyst-`)),
			},
			{
				Config: api.providerConfig() + agentConfig("main", `name = "Data analyst"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestMatchResourceAttr(addr, "slug", regexp.MustCompile(`^data-analyst-`)),
			},
		},
	})
}

func TestDinoAIAgentExisting(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		agents := api.agents()
		agents["analyst"] = &fakeAgent{Slug: "analyst", Name: "Analyst", Source: "UI", Spec: map[string]any{
			"role": "Analytics engineer", "goal": "Keep the dbt project healthy", "backstory": "Knows the warehouse", "version": float64(1),
		}}
		agents["reviewer"] = &fakeAgent{Slug: "reviewer", Name: "Reviewer", Source: "YAML", GitPath: ptr(".dinoai/agents/reviewer.yml"), Spec: map[string]any{
			"role": "r", "goal": "g", "backstory": "b", "version": float64(1),
		}}
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Even with the same settings, Paradime would return the agent: refuse to take it over.
				Config:      api.providerConfig() + agentConfig("main", `slug = "analyst"`+"\n"+`name = "Analyst"`),
				ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import <address> analyst`),
			},
			{
				Config:      api.providerConfig() + agentConfig("main", `slug = "reviewer"`+"\n"+`name = "Reviewer"`),
				ExpectError: regexp.MustCompile(`(?s)comes from code.*Change its YAML file`),
			},
			{
				Config:        api.providerConfig() + agentConfig("main", `slug = "reviewer"`+"\n"+`name = "Reviewer"`),
				ResourceName:  "paradime_dinoai_agent.main",
				ImportState:   true,
				ImportStateId: "reviewer",
				ExpectError:   regexp.MustCompile(`(?s)Can't import a DinoAI agent from code`),
			},
			{
				// An agent Paradime holds can be imported, and then managed.
				Config:             api.providerConfig() + agentConfig("main", `slug = "analyst"`+"\n"+`name = "Analyst"`),
				ResourceName:       "paradime_dinoai_agent.main",
				ImportState:        true,
				ImportStateId:      "analyst",
				ImportStatePersist: true,
			},
			{
				Config: api.providerConfig() + agentConfig("main", `slug = "analyst"`+"\n"+`name = "Analyst"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A sync from code replaces an agent Terraform manages: Terraform lets it go.
func TestDinoAIAgentTakenOverByCode(t *testing.T) {
	api := newFakeAPI(t)
	config := api.providerConfig() + agentConfig("main", `slug = "analyst"`+"\n"+`name = "Analyst"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectAgents(t, "analyst"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					api.do(func() {
						a := api.agents()["analyst"]
						a.Source, a.GitPath = "YAML", ptr(".dinoai/agents/analyst.yml")
					})
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)comes from code`),
			},
		},
	})
}

func TestDinoAIAgentEnvironment(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_dinoai_agent.main"
	config := func(env string) string {
		return api.providerConfig() + `
resource "paradime_environment" "agent" {
  slug = "triage"
  type = "AGENT"
  name = "Triage"
}
` + agentConfig("main", `slug = "analyst"`+"\n"+`name = "Analyst"`+"\n"+env)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config(`environment = "no-such-environment"`),
				ExpectError: regexp.MustCompile(`No such agent environment`),
			},
			{
				Config:      config(`environment = "production"`),
				ExpectError: regexp.MustCompile(`is a Bolt environment`),
			},
			{
				Config: config(`environment = paradime_environment.agent.slug`),
				Check:  resource.TestCheckResourceAttr(addr, "environment", "triage"),
			},
			{
				// The agent's environment was cleared outside Terraform: Terraform sets it again.
				PreConfig: func() { api.do(func() { delete(api.agents()["analyst"].Spec, "environment") }) },
				Config:    config(`environment = paradime_environment.agent.slug`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "environment", "triage"),
			},
		},
	})
}

func TestDinoAIAgentValidation(t *testing.T) {
	api := newFakeAPI(t)
	invalid := map[string]struct{ body, err string }{
		"padded name":       {`name = " X "`, `must not be blank`},
		"blank role":        {`name = "X"` + "\n" + `role = "  "`, `must not be blank`},
		"bad slug":          {`name = "X"` + "\n" + `slug = "Analyst_1"`, `lowercase letters and digits`},
		"bad model":         {`name = "X"` + "\n" + `model = "GPT"`, `value must be one of`},
		"bad fallback":      {`name = "X"` + "\n" + `fallback = "ANY"`, `value must be one of`},
		"http icon":         {`name = "X"` + "\n" + `slack_bot_icon_url = "http://example.com/i.png"`, `must be an https:// URL`},
		"padded watcher":    {`name = "X"` + "\n" + `jira = { default_watchers = [" a@example.com"] }`, `must not be blank`},
		"tool gate no mode": {`name = "X"` + "\n" + `tools = { names = ["a"] }`, `Incorrect attribute value type|attribute "mode" is required`},
		"slack no channel":  {`name = "X"` + "\n" + `slack = { updates = "FINAL" }`, `Incorrect attribute value type|attribute "channel" is required`},
		"bad answer_in":     {`name = "X"` + "\n" + `slack = { channel = "#a", answer_in = "DM" }`, `value must be one of`},
		"family (API)":      {`slug = "x"` + "\n" + `name = "X"` + "\n" + `model_family = "nonsense"`, `VALIDATION_FAILED: The model family "nonsense" does not exist`},
		"reserved (API)":    {`slug = "paradime-pr-reviewer"` + "\n" + `name = "X"`, `VALIDATION_FAILED: This slug is reserved`},
	}
	names := make([]string, 0, len(invalid))
	for name := range invalid {
		names = append(names, name)
	}
	sort.Strings(names)
	steps := make([]resource.TestStep, 0, len(names))
	for _, name := range names {
		c := invalid[name]
		body := c.body
		if !strings.Contains(body, "role") {
			body = `role = "r"` + "\n" + body
		}
		steps = append(steps, resource.TestStep{
			Config: api.providerConfig() + "resource \"paradime_dinoai_agent\" \"x\" {\n" + body + "\n" +
				"goal = \"g\"\nbackstory = \"b\"\n}\n",
			ExpectError: regexp.MustCompile(c.err),
		})
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: testProviderFactories, Steps: steps})

	// Only the model family and the reserved slug are left for the API to refuse.
	if got := api.requests["adminCreateDinoAiAgentDefinition"]; got != 2 {
		t.Errorf("createDinoAiAgentDefinition called %d times, want 2", got)
	}
}

func TestDinoAIAgentImportIDs(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	api.do(func() {
		dinoAIOf(api.workspaces["ws-2"]).agents["analyst"] = &fakeAgent{Slug: "analyst", Name: "Analyst", Source: "UI", Spec: map[string]any{
			"role": "r", "goal": "g", "backstory": "b", "version": float64(1),
		}}
	})
	config := api.providerConfig() + `
resource "paradime_dinoai_agent" "main" {
  workspace_uid = "ws-2"
  slug          = "analyst"
  name          = "Analyst"
  role          = "r"
  goal          = "g"
  backstory     = "b"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        config,
				ResourceName:  "paradime_dinoai_agent.main",
				ImportState:   true,
				ImportStateId: "ws-2/",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
			{
				Config:             config,
				ResourceName:       "paradime_dinoai_agent.main",
				ImportState:        true,
				ImportStateId:      "ws-2/analyst",
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
