package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func budgetConfig(api *fakeAPI, body string) string {
	return api.providerConfig() + `
resource "paradime_consumption_budget" "main" {
` + body + `
}
`
}

// budget returns the fake's budget of a target key; nil when it has none.
func (f *fakeAPI) budget(scope, ws, user, agent string) *fakeBudget {
	var b *fakeBudget
	f.do(func() { b = fakeBudgets(f).budgets[fakeBudgetKey("DINOAI_CREDITS", scope, ws, user, agent)] })
	return b
}

func expectNoBudgets(t *testing.T, api *fakeAPI) func(*terraform.State) error {
	return func(*terraform.State) error {
		api.do(func() {
			if n := len(fakeBudgets(api).budgets); n != 0 {
				t.Errorf("%d budgets left after destroy", n)
			}
		})
		return nil
	}
}

func TestConsumptionBudgetLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_consumption_budget.main"
	config := func(allowance string) string {
		return budgetConfig(api, `
  scope             = "ALL_AGENTS"
  monthly_allowance = `+allowance)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoBudgets(t, api),
		Steps: []resource.TestStep{
			{
				Config: config("5000"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "ALL_AGENTS"),
					resource.TestCheckResourceAttr(addr, "unit", "DINOAI_CREDITS"),
					resource.TestCheckResourceAttr(addr, "monthly_allowance", "5000"),
					resource.TestCheckResourceAttrSet(addr, "updated_at"),
					func(*terraform.State) error {
						if b := api.budget("ALL_AGENTS", "ws-1", "", ""); b == nil || b.MonthlyAllowance != 5000 {
							t.Errorf("budget = %+v", b)
						}
						return nil
					},
				),
			},
			{
				// 0 stops all spend: an update in place.
				Config: config("0"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "monthly_allowance", "0"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "ALL_AGENTS",
				ImportStateVerify: true,
			},
			{
				// Changed in Paradime: Terraform sets it back.
				PreConfig: func() {
					b := api.budget("ALL_AGENTS", "ws-1", "", "")
					api.do(func() { b.MonthlyAllowance = 99 })
				},
				Config: config("0"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if b := api.budget("ALL_AGENTS", "ws-1", "", ""); b.MonthlyAllowance != 0 {
						t.Errorf("allowance not set back: %+v", b)
					}
					return nil
				},
			},
			{
				// Deleted in Paradime: Terraform sets it again.
				PreConfig: func() {
					api.do(func() { fakeBudgets(api).budgets = map[string]*fakeBudget{} })
				},
				Config: config("0"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestConsumptionBudgetAgent(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_consumption_budget.main"
	config := func(slug string) string {
		return budgetConfig(api, `
  scope             = "AGENT"
  agent_slug        = "`+slug+`"
  monthly_allowance = 100
`)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoBudgets(t, api),
		Steps: []resource.TestStep{
			{
				Config: config("triage"),
				Check:  resource.TestCheckResourceAttr(addr, "id", "AGENT/triage"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "ws-1/AGENT/triage",
				ImportStateVerify: true,
				// The import names the workspace; the configuration takes the provider's.
				ImportStateVerifyIgnore: []string{"workspace_uid"},
			},
			{
				// Another agent is another budget.
				Config: config("review"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					if api.budget("AGENT", "ws-1", "", "triage") != nil || api.budget("AGENT", "ws-1", "", "review") == nil {
						t.Errorf("the budget did not move to the other agent")
					}
					return nil
				},
			},
			{
				Config:      config("Not A Slug"),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED`),
			},
		},
	})
}

// A WORKSPACE budget names its workspace; a company token sends no workspace header.
func TestConsumptionBudgetWorkspaceAndPlatform(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoBudgets(t, api),
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + `
resource "paradime_consumption_budget" "workspace" {
  workspace_uid     = "ws-2"
  scope             = "WORKSPACE"
  monthly_allowance = 100000
}

resource "paradime_consumption_budget" "platform" {
  scope             = "PLATFORM"
  monthly_allowance = 1000000
}

resource "paradime_consumption_budget" "agents" {
  workspace_uid     = "ws-2"
  scope             = "ALL_AGENTS"
  monthly_allowance = 500
}
`,
				Check: func(*terraform.State) error {
					if api.budget("WORKSPACE", "ws-2", "", "") == nil || api.budget("PLATFORM", "", "", "") == nil || api.budget("ALL_AGENTS", "ws-2", "", "") == nil {
						t.Errorf("budgets not set")
					}
					api.do(func() {
						// PLATFORM and WORKSPACE are named without a workspace header; ALL_AGENTS
						// targets its workspace through it.
						headers := map[string]int{}
						for _, h := range api.workspaceHeaders["adminSetConsumptionBudget"] {
							headers[h]++
						}
						if headers[""] != 2 || headers["ws-2"] != 1 {
							t.Errorf("setConsumptionBudget workspace headers = %v", headers)
						}
					})
					return nil
				},
			},
			{
				ResourceName:      "paradime_consumption_budget.workspace",
				ImportState:       true,
				ImportStateId:     "ws-2/WORKSPACE",
				ImportStateVerify: true,
			},
			{
				ResourceName:      "paradime_consumption_budget.platform",
				ImportState:       true,
				ImportStateId:     "PLATFORM",
				ImportStateVerify: true,
			},
			{
				// The workspace was deleted, and its budgets with it: only the company's is left.
				PreConfig: func() {
					api.do(func() {
						api.workspaces["ws-2"].Deleted = true
						for key, b := range fakeBudgets(api).budgets {
							if b.WorkspaceUID == "ws-2" {
								delete(fakeBudgets(api).budgets, key)
							}
						}
					})
				},
				Config: api.providerConfig() + `
resource "paradime_consumption_budget" "platform" {
  scope             = "PLATFORM"
  monthly_allowance = 1000000
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestConsumptionBudgetUser(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoBudgets(t, api),
		Steps: []resource.TestStep{
			{
				Config: budgetConfig(api, `
  scope             = "USER"
  user_uid          = "user-1"
  monthly_allowance = 300
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_consumption_budget.main", "id", "USER/user-1"),
					func(*terraform.State) error {
						if b := api.budget("USER", "ws-1", "user-1", ""); b == nil || b.MonthlyAllowance != 300 {
							t.Errorf("budget = %+v", b)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "paradime_consumption_budget.main",
				ImportState:       true,
				ImportStateId:     "USER/user-1",
				ImportStateVerify: true,
			},
			{
				Config: budgetConfig(api, `
  scope             = "USER"
  user_uid          = "not-a-member"
  monthly_allowance = 300
`),
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
		},
	})
}

func TestConsumptionBudgetErrors(t *testing.T) {
	api := newFakeAPI(t)
	plan := func(body string, want string) resource.TestStep {
		return resource.TestStep{Config: budgetConfig(api, body), PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoBudgets(t, api),
		Steps: []resource.TestStep{
			plan(`
  scope             = "AGENT"
  monthly_allowance = 1
`, `A AGENT budget needs\s+.agent_slug`),
			plan(`
  scope             = "ALL_AGENTS"
  user_uid          = "user-1"
  monthly_allowance = 1
`, `Only a USER budget has`),
			plan(`
  scope             = "PLATFORM"
  workspace_uid     = "ws-1"
  monthly_allowance = 1
`, `leave\s+.workspace_uid.\s+out`),
			plan(`
  scope             = "ALL_AGENTS"
  monthly_allowance = -1
`, `at least 0`),
			plan(`
  scope             = "AGENT"
  agent_slug        = " triage "
  monthly_allowance = 1
`, `must not start or end with a space`),
			plan(`
  scope             = "MONTH"
  monthly_allowance = 1
`, `value must be one of`),
			{
				// The provider has no workspace: a WORKSPACE budget names one.
				Config: budgetConfig(api, `
  scope             = "WORKSPACE"
  monthly_allowance = 1
`),
				ExpectError: regexp.MustCompile(`names its workspace`),
			},
			{
				// A budget set outside Terraform is not taken over.
				PreConfig: func() {
					api.do(func() {
						fakeBudgets(api).budgets[fakeBudgetKey("DINOAI_CREDITS", "ALL_AGENTS", "ws-1", "", "")] = &fakeBudget{
							Unit: "DINOAI_CREDITS", Scope: "ALL_AGENTS", WorkspaceUID: "ws-1", MonthlyAllowance: 7, UpdatedAt: "2026-12-01T00:00:00+00:00",
						}
					})
				},
				Config: budgetConfig(api, `
  scope             = "ALL_AGENTS"
  monthly_allowance = 1
`),
				ExpectError: regexp.MustCompile(`(?s)already has a monthly budget.*terraform\s+import\s+<address>\s+ALL_AGENTS`),
			},
			{
				// A key not granted every workspace can't set the company's budget.
				PreConfig: func() {
					api.do(func() {
						fakeBudgets(api).budgets = map[string]*fakeBudget{}
						fakeBudgets(api).partialKey = true
					})
				},
				Config: budgetConfig(api, `
  scope             = "PLATFORM"
  monthly_allowance = 1
`),
				ExpectError: regexp.MustCompile(`MISSING_CAPABILITY`),
			},
			{
				ResourceName:  "paradime_consumption_budget.main",
				Config:        budgetConfig(api, `scope = "PLATFORM"`+"\n"+`monthly_allowance = 1`),
				ImportState:   true,
				ImportStateId: "ws-1/PLATFORM",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}
