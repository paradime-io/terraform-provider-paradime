package client

import (
	"context"
	"errors"
	"fmt"
)

// Consumption budget scopes: what a budget caps.
const (
	BudgetScopePlatform  = "PLATFORM"
	BudgetScopeWorkspace = "WORKSPACE"
	BudgetScopeUser      = "USER"
	BudgetScopeAllAgents = "ALL_AGENTS"
	BudgetScopeAgent     = "AGENT"
)

// BudgetUnitDinoAICredits is what a consumption budget counts by default.
const BudgetUnitDinoAICredits = "DINOAI_CREDITS"

const consumptionBudgetFields = `
	unit
	scope
	workspace { uid }
	userUid
	agentSlug
	monthlyAllowance
	updatedAt
`

// ConsumptionBudget is a monthly cap on consumption.
type ConsumptionBudget struct {
	Unit      string `json:"unit"`
	Scope     string `json:"scope"`
	Workspace *struct {
		UID string `json:"uid"`
	} `json:"workspace"`
	UserUID   *string `json:"userUid"`
	AgentSlug *string `json:"agentSlug"`
	// MonthlyAllowance is nil when the target has no budget.
	MonthlyAllowance *int64  `json:"monthlyAllowance"`
	UpdatedAt        *string `json:"updatedAt"`
}

// WorkspaceUID is the uid of the workspace the budget caps; empty for PLATFORM.
func (b *ConsumptionBudget) WorkspaceUID() string {
	if b.Workspace == nil {
		return ""
	}
	return b.Workspace.UID
}

// BudgetTarget is what a budget caps: a scope and, for WORKSPACE, USER and AGENT, its key.
type BudgetTarget struct {
	Scope string
	// WorkspaceUID is the target workspace for WORKSPACE. For USER, ALL_AGENTS and AGENT it
	// is the workspace the request targets, as for other workspace-scoped requests: empty
	// is the client's own. Not used for PLATFORM.
	WorkspaceUID string
	UserUID      string
	AgentSlug    string
}

// accountWide reports whether the target is named without X-Paradime-Workspace: PLATFORM
// and WORKSPACE are, the others act on the workspace the request targets.
func (t BudgetTarget) accountWide() bool {
	return t.Scope == BudgetScopePlatform || t.Scope == BudgetScopeWorkspace
}

func (t BudgetTarget) input() (map[string]any, error) {
	switch t.Scope {
	case BudgetScopePlatform:
		return map[string]any{"platform": true}, nil
	case BudgetScopeWorkspace:
		if t.WorkspaceUID == "" {
			return nil, errors.New("a WORKSPACE budget names its workspace")
		}
		return map[string]any{"workspaceUid": t.WorkspaceUID}, nil
	case BudgetScopeUser:
		return map[string]any{"userUid": t.UserUID}, nil
	case BudgetScopeAllAgents:
		return map[string]any{"allAgents": true}, nil
	case BudgetScopeAgent:
		return map[string]any{"agentSlug": t.AgentSlug}, nil
	}
	return nil, fmt.Errorf("unknown budget scope %q", t.Scope)
}

func (t BudgetTarget) request(query string, variables map[string]any) Request {
	req := Request{Query: query, Variables: variables, AccountWide: t.accountWide()}
	if !req.AccountWide {
		req.WorkspaceUID = t.WorkspaceUID
	}
	return req
}

// matches reports whether b is the budget of t. workspaceUID is the uid t resolves to;
// empty when not known, as for a workspace token's own workspace.
func (t BudgetTarget) matches(b *ConsumptionBudget, workspaceUID string) bool {
	if b.Scope != t.Scope {
		return false
	}
	if t.Scope != BudgetScopePlatform && workspaceUID != "" && b.WorkspaceUID() != workspaceUID {
		return false
	}
	switch t.Scope {
	case BudgetScopeUser:
		return b.UserUID != nil && *b.UserUID == t.UserUID
	case BudgetScopeAgent:
		return b.AgentSlug != nil && *b.AgentSlug == t.AgentSlug
	}
	return true
}

// ListConsumptionBudgets reads the budgets of unit, of one workspace when workspaceUID is
// set, else of every workspace the key reaches; only of scopes when not empty. The PLATFORM
// budget is listed only for a company key granted every workspace of the company.
func (c *Client) ListConsumptionBudgets(ctx context.Context, unit, workspaceUID string, scopes []string, accountWide bool) ([]ConsumptionBudget, error) {
	query := `
		query adminConsumptionBudgets($unit: ConsumptionUnit, $workspaceUid: String, $scopes: [ConsumptionBudgetScope!], $first: Int, $after: String) {
			consumptionBudgets(unit: $unit, workspaceUid: $workspaceUid, scopes: $scopes, first: $first, after: $after) {
				edges {
					node {` + consumptionBudgetFields + `}
				}` + connectionFields + `
			}
		}`
	var scopeList any
	if len(scopes) > 0 {
		scopeList = scopes
	}
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[ConsumptionBudget], error) {
		var data struct {
			ConsumptionBudgets *Connection[ConsumptionBudget] `json:"consumptionBudgets"`
		}
		err := c.Execute(ctx, Request{
			Query: query,
			Variables: map[string]any{
				"unit":         nullable(unit),
				"workspaceUid": nullable(workspaceUID),
				"scopes":       scopeList,
				"first":        MaxPageSize,
				"after":        after,
			},
			WorkspaceUID: workspaceUID,
			AccountWide:  accountWide,
		}, &data)
		return data.ConsumptionBudgets, err
	})
}

// GetConsumptionBudget reads the budget of a target; nil when the target has none.
func (c *Client) GetConsumptionBudget(ctx context.Context, unit string, target BudgetTarget) (*ConsumptionBudget, error) {
	var budgets []ConsumptionBudget
	var err error
	workspaceUID := ""
	switch target.Scope {
	case BudgetScopePlatform:
		budgets, err = c.ListConsumptionBudgets(ctx, unit, "", []string{target.Scope}, true)
	case BudgetScopeWorkspace:
		workspaceUID = target.WorkspaceUID
		budgets, err = c.ListConsumptionBudgets(ctx, unit, workspaceUID, []string{target.Scope}, true)
	default:
		// The workspace the request targets: named by the argument as well, so a company key
		// lists only its budgets.
		workspaceUID = c.Workspace(target.WorkspaceUID)
		budgets, err = c.ListConsumptionBudgets(ctx, unit, workspaceUID, []string{target.Scope}, false)
	}
	if err != nil {
		return nil, err
	}
	for i := range budgets {
		if target.matches(&budgets[i], workspaceUID) {
			return &budgets[i], nil
		}
	}
	return nil, nil
}

// SetConsumptionBudget creates or replaces the monthly budget of a target. Sending the same
// budget again changes nothing.
func (c *Client) SetConsumptionBudget(ctx context.Context, unit string, target BudgetTarget, monthlyAllowance int64) (*ConsumptionBudget, error) {
	input, err := c.budgetInput(unit, target)
	if err != nil {
		return nil, err
	}
	input["monthlyAllowance"] = monthlyAllowance
	return c.mutateBudget(ctx, target, "setConsumptionBudget", input)
}

// DeleteConsumptionBudget deletes the budget of a target, which is then unlimited. Deleting
// it again is not an error.
func (c *Client) DeleteConsumptionBudget(ctx context.Context, unit string, target BudgetTarget) error {
	input, err := c.budgetInput(unit, target)
	if err != nil {
		return err
	}
	_, err = c.mutateBudget(ctx, target, "deleteConsumptionBudget", input)
	return err
}

func (c *Client) budgetInput(unit string, target BudgetTarget) (map[string]any, error) {
	targetInput, err := target.input()
	if err != nil {
		return nil, err
	}
	input := map[string]any{"target": targetInput}
	if unit != "" {
		input["unit"] = unit
	}
	return input, nil
}

func (c *Client) mutateBudget(ctx context.Context, target BudgetTarget, mutation string, input map[string]any) (*ConsumptionBudget, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				consumptionBudget {%[3]s}
			}
		}`, upperFirst(mutation), mutation, consumptionBudgetFields)
	var data map[string]*struct {
		ConsumptionBudget *ConsumptionBudget `json:"consumptionBudget"`
	}
	if err := c.Execute(ctx, target.request(query, map[string]any{"input": input}), &data); err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].ConsumptionBudget == nil {
		return nil, fmt.Errorf("the API returned no consumption budget for %s", mutation)
	}
	return data[mutation].ConsumptionBudget, nil
}
