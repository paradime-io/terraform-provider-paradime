package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's consumption budgets. Their rules follow business_logic/external_api/admin/
// budgets.py in the backend. The fake's key is a company key granted every workspace,
// unless fakeBudgetState.partialKey is set; it doesn't refuse a workspace key, as the
// backend does for WORKSPACE and PLATFORM.

type fakeBudget struct {
	ID                 int
	Unit, Scope        string
	WorkspaceUID       string
	UserUID, AgentSlug string
	MonthlyAllowance   int64
	UpdatedAt          string
}

type fakeBudgetState struct {
	// budgets by target key, PLATFORM's included.
	budgets map[string]*fakeBudget
	nextID  int
	// partialKey makes the key one not granted every workspace: PLATFORM is refused.
	partialKey bool
	// members are the user uids of each workspace's members, past and present.
	members map[string][]string
}

// fakeBudgetStates holds each fake's budgets: PLATFORM's is the company's, in no workspace.
var fakeBudgetStates = map[*fakeAPI]*fakeBudgetState{}

func fakeBudgets(f *fakeAPI) *fakeBudgetState {
	s := fakeBudgetStates[f]
	if s == nil {
		s = &fakeBudgetState{budgets: map[string]*fakeBudget{}, members: map[string][]string{"ws-1": {"user-1"}}}
		fakeBudgetStates[f] = s
		f.t.Cleanup(func() { delete(fakeBudgetStates, f) })
	}
	return s
}

func fakeBudgetKey(unit, scope, ws, user, agent string) string {
	return strings.Join([]string{unit, scope, ws, user, agent}, "/")
}

func init() {
	fakeAccountHandlers = append(fakeAccountHandlers, func(f *fakeAPI, op, header string, variables map[string]any) (any, *fakeError, bool) {
		switch op {
		case "adminConsumptionBudgets", "adminSetConsumptionBudget", "adminDeleteConsumptionBudget":
		default:
			return nil, nil, false
		}
		s := fakeBudgets(f)
		input, _ := variables["input"].(map[string]any)
		if op == "adminConsumptionBudgets" {
			data, ferr := s.list(f, variables)
			return data, ferr, true
		}
		unit, _ := input["unit"].(string)
		if unit == "" {
			unit = client.BudgetUnitDinoAICredits
		}
		target, _ := input["target"].(map[string]any)
		budget, ferr := s.resolve(f, header, unit, target)
		if ferr != nil {
			return nil, ferr, true
		}
		key := fakeBudgetKey(unit, budget.Scope, budget.WorkspaceUID, budget.UserUID, budget.AgentSlug)
		field := strings.ToLower(op[5:6]) + op[6:]
		if op == "adminSetConsumptionBudget" {
			allowance, _ := input["monthlyAllowance"].(float64)
			if allowance < 0 {
				return nil, &fakeError{client.CodeValidationFailed, "A monthly allowance cannot be negative."}, true
			}
			existing := s.budgets[key]
			if existing == nil {
				s.nextID++
				budget.ID = s.nextID
				existing = budget
				s.budgets[key] = existing
			}
			if existing.UpdatedAt == "" || existing.MonthlyAllowance != int64(allowance) {
				existing.MonthlyAllowance = int64(allowance)
				existing.UpdatedAt = fmt.Sprintf("2026-12-04T10:%02d:00+00:00", s.nextID%60)
				s.nextID++
			}
			return map[string]any{field: map[string]any{"consumptionBudget": fakeBudgetNode(existing, true)}}, nil, true
		}
		delete(s.budgets, key)
		return map[string]any{field: map[string]any{"consumptionBudget": fakeBudgetNode(budget, false)}}, nil, true
	})
}

// workspace returns the workspace a request targets through X-Paradime-Workspace: the
// provider's when absent.
func (s *fakeBudgetState) workspace(f *fakeAPI, header string) (*fakeWorkspace, *fakeError) {
	uid := header
	if uid == "" {
		uid = "ws-1"
	}
	ws := f.workspaces[uid]
	if ws == nil || ws.Deleted {
		return nil, &fakeError{client.CodeMissingCapability, fmt.Sprintf("This Account API key is not allowed for workspace '%s'.", uid)}
	}
	return ws, nil
}

// resolve finds what target names, as _resolve_target does.
func (s *fakeBudgetState) resolve(f *fakeAPI, header, unit string, target map[string]any) (*fakeBudget, *fakeError) {
	set := []string{}
	for _, name := range []string{"platform", "workspaceUid", "userUid", "allAgents", "agentSlug"} {
		if v, ok := target[name]; ok && v != nil {
			set = append(set, name)
		}
	}
	if len(set) != 1 {
		return nil, &fakeError{client.CodeValidationFailed, "Set exactly one of `platform`, `workspaceUid`, `userUid`, `allAgents` and `agentSlug`."}
	}
	name, value := set[0], target[set[0]]
	if b, isBool := value.(bool); isBool && !b {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("Send `%s: true`, or set another field.", name)}
	}
	if str, isString := value.(string); isString && strings.TrimSpace(str) == "" {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("`%s` cannot be blank.", name)}
	}
	switch name {
	case "platform":
		if s.partialKey {
			return nil, &fakeError{client.CodeMissingCapability, "Only a company API key granted every workspace of the company can set the company's budget; in Paradime only admins can."}
		}
		return &fakeBudget{Unit: unit, Scope: client.BudgetScopePlatform}, nil
	case "workspaceUid":
		uid := value.(string)
		if ws := f.workspaces[uid]; ws == nil || ws.Deleted {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}
		}
		return &fakeBudget{Unit: unit, Scope: client.BudgetScopeWorkspace, WorkspaceUID: uid}, nil
	}
	ws, ferr := s.workspace(f, header)
	if ferr != nil {
		return nil, ferr
	}
	budget := &fakeBudget{Unit: unit, WorkspaceUID: ws.UID}
	switch name {
	case "allAgents":
		budget.Scope = client.BudgetScopeAllAgents
	case "agentSlug":
		slug := strings.TrimSpace(value.(string))
		if !fakeSlugRule.MatchString(slug) || len(slug) > client.SlugMaxLength {
			return nil, &fakeError{client.CodeValidationFailed, "A slug is lowercase letters, digits and single hyphens, at most 80 characters."}
		}
		budget.Scope, budget.AgentSlug = client.BudgetScopeAgent, slug
	case "userUid":
		uid := value.(string)
		member := false
		for _, m := range s.members[ws.UID] {
			member = member || m == uid
		}
		if !member {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No user with uid '%s' is or was a member of this workspace.", uid)}
		}
		budget.Scope, budget.UserUID = client.BudgetScopeUser, uid
	}
	return budget, nil
}

func (s *fakeBudgetState) list(f *fakeAPI, variables map[string]any) (any, *fakeError) {
	unit, _ := variables["unit"].(string)
	if unit == "" {
		unit = client.BudgetUnitDinoAICredits
	}
	var workspaces map[string]bool
	if uid, _ := variables["workspaceUid"].(string); uid != "" {
		if ws := f.workspaces[uid]; ws == nil || ws.Deleted {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}
		}
		workspaces = map[string]bool{uid: true}
	} else {
		workspaces = map[string]bool{}
		for _, uid := range f.workspaceUIDs() {
			workspaces[uid] = true
		}
	}
	var scopes map[string]bool
	if list, ok := variables["scopes"].([]any); ok {
		scopes = map[string]bool{}
		for _, v := range list {
			scopes[fmt.Sprint(v)] = true
		}
	}
	var found []*fakeBudget
	for _, b := range s.budgets {
		inScope := scopes == nil || scopes[b.Scope]
		visible := (b.Scope == client.BudgetScopePlatform && !s.partialKey) || workspaces[b.WorkspaceUID]
		if b.Unit == unit && inScope && visible {
			found = append(found, b)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].ID < found[j].ID })
	edges := []any{}
	for _, b := range found {
		edges = append(edges, map[string]any{"node": fakeBudgetNode(b, true)})
	}
	return map[string]any{"consumptionBudgets": map[string]any{
		"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
	}}, nil
}

func fakeBudgetNode(b *fakeBudget, stored bool) map[string]any {
	var workspace, user, agent, allowance, updatedAt any
	if b.WorkspaceUID != "" {
		workspace = map[string]any{"uid": b.WorkspaceUID}
	}
	if b.UserUID != "" {
		user = b.UserUID
	}
	if b.AgentSlug != "" {
		agent = b.AgentSlug
	}
	if stored {
		allowance, updatedAt = b.MonthlyAllowance, b.UpdatedAt
	}
	return map[string]any{
		"unit": b.Unit, "scope": b.Scope, "workspace": workspace, "userUid": user, "agentSlug": agent,
		"monthlyAllowance": allowance, "updatedAt": updatedAt,
	}
}
