package provider

import (
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// squadOf returns the fake's delegates of agent slug in ws-1.
func (f *fakeAPI) squadOf(slug string) []string {
	var squad []string
	f.do(func() {
		if a := f.agents()[slug]; a != nil {
			squad = append(squad, a.Squad...)
		}
	})
	return squad
}

func (f *fakeAPI) expectSquad(t *testing.T, slug string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.squadOf(slug); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("delegates of %s: %v, want %v", slug, got, want)
		}
		return nil
	}
}

// threeAgents declares lead, with an allowlist, and helpers sql and docs.
func threeAgents(leadTools string) string {
	return agentConfig("lead", `
  slug = "lead"
  name = "Lead"
  tools = {
    mode  = "ALLOWLIST"
    names = [`+leadTools+`]
  }
`) + agentConfig("sql", `
  slug = "sql"
  name = "SQL"
`) + agentConfig("docs", `
  slug = "docs"
  name = "Docs"
`)
}

func graphConfig(edges string) string {
	return `
resource "paradime_dinoai_agent_graph" "main" {
  edges = [` + edges + `]
}
`
}

func TestDinoAIAgentGraphLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_dinoai_agent_graph.main"
	leadToSQL := `{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.sql.slug }`
	leadToDocs := `{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.docs.slug }`
	sqlToDocs := `{ from_slug = paradime_dinoai_agent.sql.slug, to_slug = paradime_dinoai_agent.docs.slug }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectAgents(t),
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + threeAgents(`"read_file"`) + graphConfig(leadToSQL+",\n"+leadToDocs),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "ws-1"),
					resource.TestCheckResourceAttr(addr, "edges.#", "2"),
					api.expectSquad(t, "lead", "docs", "sql"),
					// Paradime gave lead invoke_agent; the agent's plan stays empty.
					func(*terraform.State) error {
						api.do(func() {
							names := api.agents()["lead"].Spec["tools"].(map[string]any)["names"]
							if !reflect.DeepEqual(names, []any{"read_file", "invoke_agent"}) {
								t.Errorf("lead's tools: %v", names)
							}
						})
						return nil
					},
				),
			},
			{
				// A change to lead keeps its delegates, and invoke_agent.
				Config: api.providerConfig() + threeAgents(`"read_file", "run_sql_query"`) + graphConfig(leadToSQL+",\n"+leadToDocs),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_dinoai_agent.lead", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionNoop),
					},
				},
				Check: api.expectSquad(t, "lead", "docs", "sql"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
			{
				// A delegation added outside Terraform is removed.
				PreConfig: func() { api.do(func() { api.agents()["sql"].Squad = []string{"docs"} }) },
				Config:    api.providerConfig() + threeAgents(`"read_file", "run_sql_query"`) + graphConfig(leadToSQL+",\n"+leadToDocs),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: api.expectSquad(t, "sql"),
			},
			{
				Config: api.providerConfig() + threeAgents(`"read_file", "run_sql_query"`) + graphConfig(sqlToDocs),
				Check: resource.ComposeAggregateTestCheckFunc(
					api.expectSquad(t, "lead"),
					api.expectSquad(t, "sql", "docs"),
				),
			},
			{
				// No delegations: lead keeps invoke_agent in Paradime, and its plan stays empty.
				Config: api.providerConfig() + threeAgents(`"read_file", "run_sql_query"`) + graphConfig(""),
				Check:  api.expectSquad(t, "sql"),
			},
		},
	})
}

func TestDinoAIAgentGraphDestroyClears(t *testing.T) {
	api := newFakeAPI(t)
	agents := threeAgents(`"read_file"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + agents + graphConfig(`{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.sql.slug }`),
				Check:  api.expectSquad(t, "lead", "sql"),
			},
			{
				// The graph goes, the agents stay.
				Config: api.providerConfig() + agents,
				Check:  api.expectSquad(t, "lead"),
			},
		},
	})
}

// Removing an agent and the delegations to it in one apply needs create_before_destroy on
// the agent: without it, Terraform deletes the agent first, which Paradime refuses.
func TestDinoAIAgentRemovedWithItsDelegations(t *testing.T) {
	for _, cbd := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "create_before_destroy"}[cbd], func(t *testing.T) {
			api := newFakeAPI(t)
			lifecycle := ""
			if cbd {
				lifecycle = "lifecycle {\n create_before_destroy = true\n}"
			}
			lead := agentConfig("lead", `slug = "lead"`+"\n"+`name = "Lead"`)
			sql := agentConfig("sql", `slug = "sql"`+"\n"+`name = "SQL"`+"\n"+lifecycle)
			step2 := resource.TestStep{
				Config: api.providerConfig() + lead + graphConfig(""),
				Check:  api.expectAgents(t, "lead"),
			}
			if !cbd {
				step2.Check = nil
				step2.ExpectError = regexp.MustCompile(`(?s)CONFLICT: Agents lead delegate to this agent.*create_before_destroy`)
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps: []resource.TestStep{
					{Config: api.providerConfig() + lead + sql + graphConfig(`{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.sql.slug }`)},
					step2,
				},
			})
		})
	}
}

func TestDinoAIAgentGraphFromCode(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		agents := api.agents()
		agents["reviewer"] = &fakeAgent{Slug: "reviewer", Name: "Reviewer", Source: "YAML", Squad: []string{"helper"}, Spec: map[string]any{
			"role": "r", "goal": "g", "backstory": "b", "version": float64(1),
		}}
		agents["helper"] = &fakeAgent{Slug: "helper", Name: "Helper", Source: "YAML", Spec: map[string]any{
			"role": "r", "goal": "g", "backstory": "b", "version": float64(1),
		}}
	})
	agents := agentConfig("lead", `slug = "lead"`+"\n"+`name = "Lead"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      api.providerConfig() + agents + graphConfig(`{ from_slug = "reviewer", to_slug = paradime_dinoai_agent.lead.slug }`),
				ExpectError: regexp.MustCompile(`(?s)Agent "reviewer" comes from .*YAML file`),
			},
			{
				// An agent from code can be delegated to; its own delegates stay out of edges.
				Config: api.providerConfig() + agents + graphConfig(`{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = "reviewer" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_dinoai_agent_graph.main", "edges.#", "1"),
					api.expectSquad(t, "reviewer", "helper"),
				),
			},
			{
				// Destroying the graph keeps the YAML agent's delegates.
				Config: api.providerConfig() + agents,
				Check: resource.ComposeAggregateTestCheckFunc(
					api.expectSquad(t, "reviewer", "helper"),
					api.expectSquad(t, "lead"),
				),
			},
		},
	})
}

func TestDinoAIAgentGraphValidation(t *testing.T) {
	api := newFakeAPI(t)
	agents := threeAgents(`"read_file"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      api.providerConfig() + graphConfig(`{ from_slug = "a", to_slug = "a" }`),
				ExpectError: regexp.MustCompile(`Agent "a" delegates to itself`),
			},
			{
				Config:      api.providerConfig() + graphConfig(`{ from_slug = "a", to_slug = "b" }, { from_slug = "b", to_slug = "c" }, { from_slug = "c", to_slug = "a" }`),
				ExpectError: regexp.MustCompile(`cycle, a -> b -> c -> a`),
			},
			{
				// Slugs Paradime makes are known only at apply, when Terraform checks the configuration again.
				Config: api.providerConfig() + agentConfig("one", `name = "One"`) + agentConfig("two", `name = "Two"`) + graphConfig(`
  { from_slug = paradime_dinoai_agent.one.slug, to_slug = paradime_dinoai_agent.two.slug },
  { from_slug = paradime_dinoai_agent.two.slug, to_slug = paradime_dinoai_agent.one.slug },
`),
				ExpectError: regexp.MustCompile(`(?s)Error running apply.*Delegation cycle`),
			},
			{
				Config:      api.providerConfig() + agents + graphConfig(`{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = "ghost" }`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: unknown agent in edge "lead" -> "ghost"`),
			},
		},
	})
}

func TestDinoAISettings(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_dinoai_settings.main"
	enabled := func() bool {
		var on bool
		api.do(func() { on = dinoAIOf(api.workspaces["ws-1"]).sqlQueryToolEnabled })
		return on
	}
	expect := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := enabled(); got != want {
				t.Errorf("sqlQueryToolEnabled = %v, want %v", got, want)
			}
			return nil
		}
	}
	config := func(body string) string {
		return api.providerConfig() + `
resource "paradime_dinoai_settings" "main" {
` + body + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             func(s *terraform.State) error { return expect(false)(s) },
		Steps: []resource.TestStep{
			{
				Config: config(`sql_query_tool_enabled = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "ws-1"),
					resource.TestCheckNoResourceAttr(addr, "workspace_uid"),
					expect(true),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
			{
				// Changed outside Terraform: Terraform sets it back.
				PreConfig: func() { api.do(func() { dinoAIOf(api.workspaces["ws-1"]).sqlQueryToolEnabled = false }) },
				Config:    config(`sql_query_tool_enabled = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: expect(true),
			},
			{
				// Left out, Paradime's default.
				Config: config(``),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "sql_query_tool_enabled", "false"),
					expect(false),
				),
			},
			{
				Config: config(`sql_query_tool_enabled = true`),
				Check:  expect(true),
			},
		},
	})
}

// With a company token, the singletons of another workspace import with its uid.
func TestDinoAISettingsOtherWorkspace(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	config := api.providerConfig() + `
resource "paradime_dinoai_settings" "other" {
  workspace_uid          = "ws-2"
  sql_query_tool_enabled = true
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					api.do(func() {
						if !dinoAIOf(api.workspaces["ws-2"]).sqlQueryToolEnabled || dinoAIOf(api.workspaces["ws-1"]).sqlQueryToolEnabled {
							t.Errorf("set in the wrong workspace")
						}
					})
					return nil
				},
			},
			{
				ResourceName:      "paradime_dinoai_settings.other",
				ImportState:       true,
				ImportStateId:     "ws-2",
				ImportStateVerify: true,
			},
		},
	})
}
