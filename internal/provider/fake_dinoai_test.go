package provider

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's DinoAI agent definitions and settings. Its rules follow the backend:
// business_logic/external_api/admin/dinoai.py, gql/admin_api/dinoai.py and
// core/dinoai_agent/definitions.py in paradime-io/paradime-backend.

type fakeDinoAI struct {
	agents              map[string]*fakeAgent
	sqlQueryToolEnabled bool
}

// fakeAgent is a stored agent definition. spec is in the API's shape, with Paradime's
// defaults filled in.
type fakeAgent struct {
	Slug, Name string
	Source     string // "UI" or "YAML"
	Spec       map[string]any
	Squad      []string
	BotName    *string
	IconURL    *string
	GitPath    *string
}

var (
	fakeReservedAgentSlugs = map[string]bool{"paradime-pr-reviewer": true, "paradime-dbt-cloud-migration": true}
	fakeEditorAgentSlugs   = map[string]bool{"paradime-editor-ask": true}
	fakeModelFamilies      = []string{"anthropic", "google", "openai-standard"}
)

func init() {
	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, handleDinoAI)
}

// dinoAI returns ws's DinoAI state.
func dinoAIOf(ws *fakeWorkspace) *fakeDinoAI {
	return extState(ws, "dinoai", func() *fakeDinoAI { return &fakeDinoAI{agents: map[string]*fakeAgent{}} })
}

// agents returns the provider's workspace's agents, for tests; call it inside api.do.
func (f *fakeAPI) agents() map[string]*fakeAgent {
	return dinoAIOf(f.workspaces["ws-1"]).agents
}

func handleDinoAI(f *fakeAPI, ws *fakeWorkspace, op string, variables map[string]any) (any, *fakeError, bool) {
	d := dinoAIOf(ws)
	input, _ := variables["input"].(map[string]any)
	switch op {
	case "adminDinoAiAgentDefinitions":
		slugs := make([]string, 0, len(d.agents))
		for slug := range d.agents {
			slugs = append(slugs, slug)
		}
		sort.Strings(slugs)
		edges := []any{}
		for _, slug := range slugs {
			edges = append(edges, map[string]any{"node": f.agentNode(d, d.agents[slug])})
		}
		return map[string]any{"workspace": map[string]any{"dinoAiAgentDefinitions": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}}, nil, true
	case "adminDinoAiAgentDefinition":
		slug, _ := variables["slug"].(string)
		var node any
		if a := d.agents[slug]; a != nil {
			node = f.agentNode(d, a)
		}
		return map[string]any{"workspace": map[string]any{"dinoAiAgentDefinition": node}}, nil, true
	case "adminCreateDinoAiAgentDefinition":
		a, ferr := d.create(withoutNulls(input).(map[string]any))
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createDinoAiAgentDefinition": map[string]any{"dinoAiAgentDefinition": f.agentNode(d, a)}}, nil, true
	case "adminUpdateDinoAiAgentDefinition":
		a, ferr := d.update(withoutNulls(input).(map[string]any))
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"updateDinoAiAgentDefinition": map[string]any{"dinoAiAgentDefinition": f.agentNode(d, a)}}, nil, true
	case "adminDeleteDinoAiAgentDefinition":
		slug, _ := input["slug"].(string)
		if ferr := d.delete(slug); ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"deleteDinoAiAgentDefinition": map[string]any{"deletedSlug": slug}}, nil, true
	case "adminSetDinoAiAgentGraph":
		raw, _ := input["edges"].([]any)
		if ferr := d.setGraph(raw); ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"setDinoAiAgentGraph": map[string]any{"workspace": map[string]any{"uid": ws.UID}}}, nil, true
	case "adminDinoAiSettings":
		return map[string]any{"workspace": map[string]any{"dinoAiSettings": d.settingsNode()}}, nil, true
	case "adminSetDinoAiWorkspaceSettings":
		if value, ok := input["sqlQueryToolEnabled"]; ok {
			enabled, isBool := value.(bool)
			if !isBool {
				return nil, &fakeError{client.CodeValidationFailed, "`sqlQueryToolEnabled` cannot be null; leave it out to keep its value."}, true
			}
			d.sqlQueryToolEnabled = enabled
		}
		return map[string]any{"setDinoAiWorkspaceSettings": map[string]any{"workspace": map[string]any{"dinoAiSettings": d.settingsNode()}}}, nil, true
	}
	return nil, nil, false
}

func (d *fakeDinoAI) settingsNode() map[string]any {
	return map[string]any{"sqlQueryToolEnabled": d.sqlQueryToolEnabled}
}

// withoutNulls drops null fields, as the backend does before it reads an input.
func withoutNulls(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, item := range t {
			if item != nil {
				out[k] = withoutNulls(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = withoutNulls(item)
		}
		return out
	}
	return v
}

func invalid(format string, args ...any) *fakeError {
	return &fakeError{client.CodeValidationFailed, fmt.Sprintf(format, args...)}
}

var fakeFromCode = &fakeError{client.CodeConflict, "This agent comes from `.dinoai/agents/` in the repository, and a sync from code would undo the change; change its YAML file instead."}

// checkDefinition follows _check_definition and _check_icon_url.
func checkDefinition(input map[string]any) *fakeError {
	if name, _ := input["name"].(string); strings.TrimSpace(name) == "" {
		return invalid("An agent name cannot be blank.")
	}
	spec, _ := input["spec"].(map[string]any)
	for _, field := range []string{"role", "goal", "backstory", "modelFamily", "environment"} {
		if value, ok := spec[field].(string); ok && strings.TrimSpace(value) == "" {
			return invalid("`%s` cannot be blank.", field)
		}
	}
	if name, ok := input["slackBotName"].(string); ok && strings.TrimSpace(name) == "" {
		return invalid("`slackBotName` cannot be blank.")
	}
	return nil
}

func checkIconURL(input map[string]any) *fakeError {
	url, ok := input["slackBotIconUrl"].(string)
	url = strings.TrimSpace(url)
	if !ok || url == "" {
		return nil
	}
	rest, isHTTPS := strings.CutPrefix(url, "https://")
	if !isHTTPS || rest == "" || strings.HasPrefix(rest, "/") {
		return invalid("Use an https:// URL.")
	}
	return nil
}

// stored builds the definition Paradime would store for input, with squad's delegates.
func stored(slug string, input map[string]any, squad []string) (*fakeAgent, *fakeError) {
	if fakeEditorAgentSlugs[slug] || fakeReservedAgentSlugs[slug] {
		return nil, invalid("the agent slug %q is reserved for a Paradime agent", slug)
	}
	in, _ := input["spec"].(map[string]any)
	spec := map[string]any{"role": in["role"], "goal": in["goal"], "backstory": in["backstory"], "version": float64(1)}
	for _, field := range []string{"version", "model", "modelFamily", "fallback", "environment"} {
		if v, ok := in[field]; ok {
			spec[field] = v
		}
	}
	if family, ok := spec["modelFamily"].(string); ok {
		known := false
		for _, f := range fakeModelFamilies {
			known = known || f == family
		}
		if !known {
			return nil, invalid("The model family %q does not exist. Use one of: %s.", family, strings.Join(fakeModelFamilies, ", "))
		}
	}
	for _, field := range []string{"tools", "mcpTools"} {
		if gate, ok := in[field].(map[string]any); ok {
			names := []any{}
			if list, ok := gate["names"].([]any); ok {
				names = append(names, list...)
			}
			spec[field] = map[string]any{"mode": gate["mode"], "names": names}
		}
	}
	for _, field := range []string{"slack", "msTeams"} {
		if block, ok := in[field].(map[string]any); ok {
			out := map[string]any{"answerIn": "THREAD", "updates": "ALL"}
			for k, v := range block {
				out[k] = v
			}
			spec[field] = out
		}
	}
	if jira, ok := in["jira"].(map[string]any); ok {
		watchers, seen := []any{}, map[string]bool{}
		list, _ := jira["defaultWatchers"].([]any)
		for _, w := range list {
			watcher := strings.TrimSpace(fmt.Sprint(w))
			if watcher == "" {
				return nil, invalid("jira.default_watchers cannot contain blank entries")
			}
			if !seen[watcher] {
				seen[watcher] = true
				watchers = append(watchers, watcher)
			}
		}
		spec["jira"] = map[string]any{"defaultWatchers": watchers}
	}
	if writes, ok := in["gitWrites"].(map[string]any); ok {
		out := map[string]any{"comment": false, "edit": false, "approve": false, "merge": false}
		for k, v := range writes {
			out[k] = v
		}
		spec["gitWrites"] = out
	}
	applySquad(spec, squad)
	a := &fakeAgent{Slug: slug, Name: strings.TrimSpace(input["name"].(string)), Source: "UI", Spec: spec, Squad: squad}
	if name, ok := input["slackBotName"].(string); ok {
		a.BotName = ptr(strings.TrimSpace(name))
	}
	if url, ok := input["slackBotIconUrl"].(string); ok && strings.TrimSpace(url) != "" {
		a.IconURL = ptr(strings.TrimSpace(url))
	}
	return a, nil
}

// applySquad follows apply_squad_to_spec: an agent with delegates gets invoke_agent.
func applySquad(spec map[string]any, squad []string) {
	tools, ok := spec["tools"].(map[string]any)
	if len(squad) == 0 || !ok {
		return
	}
	names, _ := tools["names"].([]any)
	kept, has := []any{}, false
	for _, n := range names {
		if n == client.DinoAIInvokeAgentTool {
			has = true
			if tools["mode"] == "DENYLIST" {
				continue
			}
		}
		kept = append(kept, n)
	}
	if tools["mode"] == "ALLOWLIST" && !has {
		kept = append(kept, client.DinoAIInvokeAgentTool)
	}
	spec["tools"] = map[string]any{"mode": tools["mode"], "names": kept}
}

func (d *fakeDinoAI) create(input map[string]any) (*fakeAgent, *fakeError) {
	if ferr := checkDefinition(input); ferr != nil {
		return nil, ferr
	}
	slug, given := input["slug"].(string)
	existing := d.agents[slug]
	if given && existing == nil {
		if fakeReservedAgentSlugs[slug] {
			return nil, invalid("This slug is reserved for a Paradime agent.")
		}
		if !fakeSlugRule.MatchString(slug) || len(slug) > client.SlugMaxLength {
			return nil, invalid("A slug is lowercase letters, digits and single hyphens, at most 80 characters.")
		}
	}
	if ferr := checkIconURL(input); ferr != nil {
		return nil, ferr
	}
	if !given {
		name, _ := input["name"].(string)
		slug = strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-") + fmt.Sprintf("-%06x", len(d.agents)+1)
	}
	if existing == nil {
		a, ferr := stored(slug, input, nil)
		if ferr != nil {
			return nil, ferr
		}
		d.agents[slug] = a
		return a, nil
	}
	if existing.Source != "UI" {
		return nil, fakeFromCode
	}
	a, ferr := stored(slug, input, existing.Squad)
	if ferr != nil {
		return nil, ferr
	}
	if a.Name != existing.Name || !reflect.DeepEqual(a.Spec, existing.Spec) || !equalPtr(a.BotName, existing.BotName) || !equalPtr(a.IconURL, existing.IconURL) {
		return nil, &fakeError{client.CodeConflict, "An agent with this slug already exists with other settings; change it with `updateDinoAiAgentDefinition`."}
	}
	return existing, nil
}

func (d *fakeDinoAI) update(input map[string]any) (*fakeAgent, *fakeError) {
	if ferr := checkDefinition(input); ferr != nil {
		return nil, ferr
	}
	if ferr := checkIconURL(input); ferr != nil {
		return nil, ferr
	}
	slug, _ := input["slug"].(string)
	existing := d.agents[slug]
	if existing == nil {
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No DinoAI agent with slug %q in this workspace; create it with `createDinoAiAgentDefinition`.", slug)}
	}
	if existing.Source != "UI" {
		return nil, fakeFromCode
	}
	a, ferr := stored(slug, input, existing.Squad)
	if ferr != nil {
		return nil, ferr
	}
	d.agents[slug] = a
	return a, nil
}

func (d *fakeDinoAI) delete(slug string) *fakeError {
	target := d.agents[slug]
	if target == nil {
		return nil
	}
	if target.Source != "UI" {
		return fakeFromCode
	}
	var delegators []string
	for _, a := range d.agents {
		for _, to := range a.Squad {
			if to == slug {
				delegators = append(delegators, a.Slug)
			}
		}
	}
	if len(delegators) > 0 {
		sort.Strings(delegators)
		return &fakeError{client.CodeConflict, fmt.Sprintf("Agents %s delegate to this agent; remove it from the agent graph with `setDinoAiAgentGraph` first.", strings.Join(delegators, ", "))}
	}
	delete(d.agents, slug)
	return nil
}

// setGraph follows save_agent_graph with keep_code_squads.
func (d *fakeDinoAI) setGraph(raw []any) *fakeError {
	adjacency := map[string]map[string]bool{}
	for slug, a := range d.agents {
		adjacency[slug] = map[string]bool{}
		if a.Source != "UI" {
			for _, to := range a.Squad {
				adjacency[slug][to] = true
			}
		}
	}
	for i, e := range raw {
		edge, _ := e.(map[string]any)
		from, _ := edge["fromSlug"].(string)
		to, _ := edge["toSlug"].(string)
		switch {
		case from == "" || to == "":
			return invalid("each edge needs fromSlug and toSlug")
		case from == to:
			return invalid("an agent cannot invoke itself (%q)", from)
		case d.agents[from] == nil || d.agents[to] == nil:
			return invalid("unknown agent in edge %q -> %q", from, to)
		case d.agents[from].Source != "UI" && !adjacency[from][to]:
			return &fakeError{client.CodeConflict, fmt.Sprintf("edge %d: This edge starts at an agent from `.dinoai/agents/` in the repository, whose delegates come from its YAML file `agents_squad`; change the YAML file instead.", i)}
		}
		adjacency[from][to] = true
	}
	plain := map[string][]string{}
	for from, tos := range adjacency {
		for to := range tos {
			plain[from] = append(plain[from], to)
		}
	}
	if findCycle(plain) != nil {
		return invalid("delegation graph must be acyclic (a cycle was detected)")
	}
	for slug, a := range d.agents {
		if a.Source != "UI" {
			continue
		}
		squad := []string{}
		for to := range adjacency[slug] {
			squad = append(squad, to)
		}
		sort.Strings(squad)
		if reflect.DeepEqual(squad, append([]string{}, a.Squad...)) {
			continue
		}
		a.Squad = squad
		applySquad(a.Spec, squad)
	}
	return nil
}

// agentNode renders a as the API does: an environment that names no agent environment
// reads null, and delegates that no longer exist are left out.
func (f *fakeAPI) agentNode(d *fakeDinoAI, a *fakeAgent) map[string]any {
	node := map[string]any{
		"slug": a.Slug, "name": a.Name, "source": a.Source,
		"slackBotName": a.BotName, "slackBotIconUrl": a.IconURL, "gitPath": a.GitPath, "gitCommitSha": nil, "syncedAt": nil,
		"createdAt": "2026-12-04T10:00:00Z", "updatedAt": "2026-12-04T10:00:00Z",
	}
	for _, field := range []string{"role", "goal", "backstory", "version", "model", "modelFamily", "fallback", "tools", "mcpTools", "slack", "msTeams", "jira", "gitWrites"} {
		node[field] = a.Spec[field]
	}
	node["environment"] = nil
	if slug, ok := a.Spec["environment"].(string); ok {
		if env := f.environments[slug]; env != nil && env.Type == client.EnvironmentTypeAgent {
			node["environment"] = map[string]any{"slug": env.Slug, "name": env.Name}
		}
	}
	squad := []any{}
	for _, to := range a.Squad {
		if d.agents[to] != nil {
			squad = append(squad, map[string]any{"node": map[string]any{"slug": to}})
		}
	}
	node["agentsSquad"] = map[string]any{"totalCount": len(squad), "edges": squad}
	return node
}
