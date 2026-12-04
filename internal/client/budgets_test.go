package client

import (
	"context"
	"testing"
)

const budgetsPage = `{"data":{"consumptionBudgets":{"edges":[
	{"node":{"unit":"DINOAI_CREDITS","scope":"AGENT","workspace":{"uid":"ws-other"},"userUid":null,"agentSlug":"triage","monthlyAllowance":5,"updatedAt":"x"}},
	{"node":{"unit":"DINOAI_CREDITS","scope":"AGENT","workspace":{"uid":"ws-default"},"userUid":null,"agentSlug":"review","monthlyAllowance":6,"updatedAt":"x"}},
	{"node":{"unit":"DINOAI_CREDITS","scope":"AGENT","workspace":{"uid":"ws-default"},"userUid":null,"agentSlug":"triage","monthlyAllowance":9007199254740993,"updatedAt":"x"}}
],"totalCount":3,"pageInfo":{"endCursor":null,"hasNextPage":false}}}}`

// A budget is found by its scope, workspace and key; its allowance reads as a 64-bit
// integer.
func TestGetConsumptionBudget(t *testing.T) {
	srv, calls := serve(t, reply(200, budgetsPage))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-default"})
	b, err := c.GetConsumptionBudget(context.Background(), BudgetUnitDinoAICredits, BudgetTarget{Scope: BudgetScopeAgent, AgentSlug: "triage"})
	if err != nil {
		t.Fatal(err)
	}
	if b == nil || b.WorkspaceUID() != "ws-default" || *b.MonthlyAllowance != 9007199254740993 {
		t.Fatalf("got %+v", b)
	}
	call := (*calls)[0]
	if call.header.Get(WorkspaceHeader) != "ws-default" || call.variables["workspaceUid"] != "ws-default" {
		t.Errorf("header %q, workspaceUid %v", call.header.Get(WorkspaceHeader), call.variables["workspaceUid"])
	}
	if scopes, _ := call.variables["scopes"].([]any); len(scopes) != 1 || scopes[0] != BudgetScopeAgent {
		t.Errorf("scopes = %v", call.variables["scopes"])
	}
}

// PLATFORM and WORKSPACE are named without a workspace header; the others act on the
// workspace in it.
func TestConsumptionBudgetTargets(t *testing.T) {
	ok := `{"data":{"setConsumptionBudget":{"consumptionBudget":{"unit":"DINOAI_CREDITS","scope":"X","monthlyAllowance":1}}}}`
	srv, calls := serve(t, reply(200, ok), reply(200, ok), reply(200, ok), reply(200, ok), reply(200, ok))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-default"})
	for _, tc := range []struct {
		target BudgetTarget
		header string
		input  map[string]any
	}{
		{BudgetTarget{Scope: BudgetScopePlatform, WorkspaceUID: "ignored"}, "", map[string]any{"platform": true}},
		{BudgetTarget{Scope: BudgetScopeWorkspace, WorkspaceUID: "ws-2"}, "", map[string]any{"workspaceUid": "ws-2"}},
		{BudgetTarget{Scope: BudgetScopeAllAgents}, "ws-default", map[string]any{"allAgents": true}},
		{BudgetTarget{Scope: BudgetScopeAgent, WorkspaceUID: "ws-2", AgentSlug: "a"}, "ws-2", map[string]any{"agentSlug": "a"}},
		{BudgetTarget{Scope: BudgetScopeUser, UserUID: "u"}, "ws-default", map[string]any{"userUid": "u"}},
	} {
		n := len(*calls)
		if _, err := c.SetConsumptionBudget(context.Background(), BudgetUnitDinoAICredits, tc.target, 1); err != nil {
			t.Fatalf("%s: %v", tc.target.Scope, err)
		}
		call := (*calls)[n]
		if got := call.header.Get(WorkspaceHeader); got != tc.header {
			t.Errorf("%s: header = %q, want %q", tc.target.Scope, got, tc.header)
		}
		input, _ := call.variables["input"].(map[string]any)
		target, _ := input["target"].(map[string]any)
		if len(target) != 1 {
			t.Errorf("%s: target = %v", tc.target.Scope, target)
		}
		for k, v := range tc.input {
			if target[k] != v {
				t.Errorf("%s: target = %v, want %v", tc.target.Scope, target, tc.input)
			}
		}
		if input["monthlyAllowance"] != float64(1) || input["unit"] != BudgetUnitDinoAICredits {
			t.Errorf("%s: input = %v", tc.target.Scope, input)
		}
	}
	if _, err := c.SetConsumptionBudget(context.Background(), "", BudgetTarget{Scope: BudgetScopeWorkspace}, 1); err == nil {
		t.Errorf("a WORKSPACE target without a workspace was sent")
	}
}

func TestGetIntegration(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"workspace":{"integrations":{"edges":[
		{"node":{"name":"AIRBYTE","status":"NOT_CONNECTED","settings":null}},
		{"node":{"name":"LOOKER","status":"SYNCING","syncProgress":0.5,"settings":{"__typename":"LookerSettings","baseUrl":"https://x","hasClientSecret":true}}}
	],"totalCount":2,"pageInfo":{"endCursor":null,"hasNextPage":false}}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok"})
	i, err := c.GetIntegration(context.Background(), "ws-2", "LOOKER")
	if err != nil {
		t.Fatal(err)
	}
	if i == nil || !i.Connected() || i.Settings["baseUrl"] != "https://x" || i.Settings["hasClientSecret"] != true {
		t.Fatalf("got %+v", i)
	}
	if got := (*calls)[0].header.Get(WorkspaceHeader); got != "ws-2" {
		t.Errorf("header = %q", got)
	}
}
