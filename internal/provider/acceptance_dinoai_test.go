package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The DinoAI acceptance tests need the DinoAI admin capabilities. They save Slack, Teams
// and Jira settings on agents, which Paradime stores without contacting those services.

// captureWorkspace stores the uid of paradime_workspace.acc in uid.
func captureWorkspace(uid *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ws := s.RootModule().Resources["paradime_workspace.acc"]
		if ws == nil {
			return fmt.Errorf("no paradime_workspace.acc in the state")
		}
		*uid = ws.Primary.ID
		return nil
	}
}

func TestAccDinoAIAgent(t *testing.T) {
	ws := accName("dinoai")
	const addr = "paradime_dinoai_agent.analyst"
	config := func(settings string) string {
		return accWorkspace(ws) + `
resource "paradime_environment" "agents" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "tf-acc-agents"
  type          = "AGENT"
  name          = "Agents"
}

resource "paradime_dinoai_agent" "analyst" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "analyst"
  name          = "Analyst"
  role          = "Analytics engineer"
  goal          = "Answer questions about the data"
  backstory     = "Knows the dbt project."
` + settings + `
}
`
	}
	full := `
  version            = 2
  model              = "SONNET"
  model_family       = "anthropic"
  fallback           = "NONE"
  environment        = paradime_environment.agents.slug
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
    channel = "#tf-acc"
  }
  ms_teams = {
    team      = "tf-acc"
    channel   = "General"
    answer_in = "CHANNEL"
    updates   = "FINAL"
  }
  jira = {
    default_watchers = ["tf-acc@example.com", "tf-acc-2@example.com"]
  }
  git_writes = {
    comment = true
  }
`
	var uid string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					captureWorkspace(&uid),
					resource.TestCheckResourceAttr(addr, "id", "analyst"),
					resource.TestCheckResourceAttr(addr, "version", "1"),
					resource.TestCheckNoResourceAttr(addr, "environment"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
				),
			},
			{
				Config: config(full),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "environment", "tf-acc-agents"),
					resource.TestCheckResourceAttr(addr, "slack.answer_in", "THREAD"),
					resource.TestCheckResourceAttr(addr, "mcp_tools.names.#", "0"),
					resource.TestCheckResourceAttr(addr, "git_writes.edit", "false"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateIdFunc: importID("%s/analyst"),
				ImportStateVerify: true,
			},
			{
				// The update replaces the whole definition: settings left out are cleared.
				Config: config(`environment = paradime_workspace.acc.default_agent_environment`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "tools"),
					resource.TestCheckNoResourceAttr(addr, "slack_bot_name"),
					func(*terraform.State) error {
						agent, err := accClient(t).GetDinoAIAgent(context.Background(), uid, "analyst")
						if err != nil || agent == nil {
							return fmt.Errorf("reading the agent: %v, %v", agent, err)
						}
						if agent.Tools != nil || agent.Slack != nil || agent.Model != nil || agent.SlackBotName != nil {
							return fmt.Errorf("settings left in Paradime: %+v", agent)
						}
						return nil
					},
				),
			},
			{
				Config:      config(`environment = "tf-acc-no-such-environment"`),
				ExpectError: regexp.MustCompile(`No such agent environment`),
			},
			{
				Config:      config(`environment = paradime_workspace.acc.default_bolt_environment`),
				ExpectError: regexp.MustCompile(`is a Bolt environment`),
			},
			{
				Config:      config(`model_family = "tf-acc-no-such-family"`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: The model family`),
			},
			{
				// An agent made outside Terraform is refused, not taken over.
				PreConfig: func() {
					_, err := accClient(t).CreateDinoAIAgent(context.Background(), uid, client.DinoAIAgentInput{
						Slug: ptr("outsider"), Name: "Outsider",
						Spec: client.DinoAIAgentSpec{Role: "r", Goal: "g", Backstory: "b"},
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				Config: config("") + `
resource "paradime_dinoai_agent" "outsider" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "outsider"
  name          = "Outsider"
  role          = "r"
  goal          = "g"
  backstory     = "b"
}
`,
				ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import <address> \w+/outsider`),
			},
			{
				Config: accWorkspace(ws) + `
resource "paradime_dinoai_agent" "reserved" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "paradime-pr-reviewer"
  name          = "Reviewer"
  role          = "r"
  goal          = "g"
  backstory     = "b"
}
`,
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: This slug is reserved`),
			},
		},
	})
}

func TestAccDinoAIAgentGraph(t *testing.T) {
	ws := accName("dinoai-graph")
	const graph = "paradime_dinoai_agent_graph.this"
	agent := func(name, extra string) string {
		return fmt.Sprintf(`
resource "paradime_dinoai_agent" %[1]q {
  workspace_uid = paradime_workspace.acc.id
  slug          = %[1]q
  name          = %[1]q
  role          = "r"
  goal          = "g"
  backstory     = "b"
  %[2]s
}
`, name, extra)
	}
	lead := agent("lead", `tools = {
    mode  = "ALLOWLIST"
    names = ["read_file"]
  }`)
	sql := agent("sql", "lifecycle {\n    create_before_destroy = true\n  }")
	docs := agent("docs", "")
	edges := func(edges string) string {
		return `
resource "paradime_dinoai_agent_graph" "this" {
  workspace_uid = paradime_workspace.acc.id
  edges         = [` + edges + `]
}
`
	}
	leadToSQL := `{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.sql.slug },`
	leadToDocs := `{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = paradime_dinoai_agent.docs.slug },`
	sqlToDocs := `{ from_slug = paradime_dinoai_agent.sql.slug, to_slug = paradime_dinoai_agent.docs.slug },`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				// Paradime gives lead invoke_agent; the plans after stay empty.
				Config: accWorkspace(ws) + lead + sql + docs + edges(leadToSQL+leadToDocs+sqlToDocs),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(graph, "edges.#", "3"),
					resource.TestCheckResourceAttr("paradime_dinoai_agent.lead", "tools.names.#", "1"),
				),
			},
			{
				ResourceName:      graph,
				ImportState:       true,
				ImportStateIdFunc: importID("%s"),
				ImportStateVerify: true,
			},
			{
				Config:      accWorkspace(ws) + lead + sql + docs + edges(leadToSQL+`{ from_slug = "sql", to_slug = "lead" },`),
				ExpectError: regexp.MustCompile(`Delegation cycle`),
			},
			{
				// Remove sql and the delegations to it in one apply: create_before_destroy on
				// sql makes Terraform update the graph first.
				Config: accWorkspace(ws) + lead + docs + edges(leadToDocs),
				Check:  resource.TestCheckResourceAttr(graph, "edges.#", "1"),
			},
			{
				// Without delegations, lead keeps invoke_agent in Paradime; its plan stays empty.
				Config: accWorkspace(ws) + lead + docs + edges(""),
				Check:  resource.TestCheckResourceAttr(graph, "edges.#", "0"),
			},
			{
				// Last: a failed apply records the graph's new dependencies, without sql, which
				// would let Terraform delete sql before it updates the graph.
				Config:      accWorkspace(ws) + lead + docs + edges(`{ from_slug = paradime_dinoai_agent.lead.slug, to_slug = "tf-acc-ghost" },`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: unknown agent`),
			},
		},
	})
}

func TestAccDinoAISettings(t *testing.T) {
	ws := accName("dinoai-settings")
	const addr = "paradime_dinoai_settings.this"
	config := func(settings string) string {
		return accWorkspace(ws) + `
resource "paradime_dinoai_settings" "this" {
  workspace_uid = paradime_workspace.acc.id
  ` + settings + `
}
`
	}
	var uid string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config(`sql_query_tool_enabled = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					captureWorkspace(&uid),
					resource.TestCheckResourceAttrPair(addr, "id", "paradime_workspace.acc", "id"),
					resource.TestCheckResourceAttr(addr, "sql_query_tool_enabled", "true"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateIdFunc: importID("%s"),
				ImportStateVerify: true,
			},
			{
				// Destroying the settings sets Paradime's defaults back.
				Config: accWorkspace(ws),
				Check: func(*terraform.State) error {
					settings, err := accClient(t).GetDinoAISettings(context.Background(), uid)
					if err != nil || settings == nil || settings.SQLQueryToolEnabled == nil || *settings.SQLQueryToolEnabled {
						return fmt.Errorf("settings after destroy: %+v, %v", settings, err)
					}
					return nil
				},
			},
			{
				Config: config(``),
				Check:  resource.TestCheckResourceAttr(addr, "sql_query_tool_enabled", "false"),
			},
		},
	})
}
