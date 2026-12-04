package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeAPI is an in-memory stand-in for the Paradime Admin API, answering the operations
// the provider sends by their GraphQL operation name.
type fakeAPI struct {
	t            *testing.T
	mu           sync.Mutex
	server       *httptest.Server
	environments map[string]map[string]any
	// requests counts the requests per operation name.
	requests map[string]int
	// workspaces seen in the X-Paradime-Workspace header, per operation name.
	workspaceHeaders map[string][]string
}

var operationName = regexp.MustCompile(`(?:query|mutation)\s+(\w+)`)

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		t:                t,
		environments:     map[string]map[string]any{},
		requests:         map[string]int{},
		workspaceHeaders: map[string][]string{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPI) providerConfig() string {
	return `
provider "paradime" {
  api_endpoint = "` + f.server.URL + `/api/v1/company-token/graphql"
  api_secret   = "prdm_wsp_test"
}
`
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer prdm_wsp_test" {
		writeJSON(w, map[string]any{"data": nil, "errors": []any{map[string]any{"message": "bad token", "extensions": map[string]any{"code": "UNAUTHENTICATED"}}}})
		return
	}
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("fake API: decoding request: %v", err)
		w.WriteHeader(400)
		return
	}
	m := operationName.FindStringSubmatch(body.Query)
	if m == nil {
		f.t.Errorf("fake API: no operation name in %s", body.Query)
		w.WriteHeader(400)
		return
	}
	op := m[1]
	f.requests[op]++
	f.workspaceHeaders[op] = append(f.workspaceHeaders[op], r.Header.Get("X-Paradime-Workspace"))
	input, _ := body.Variables["input"].(map[string]any)

	var data any
	switch op {
	case "adminWorkspace":
		data = map[string]any{"workspace": map[string]any{
			"uid": "ws-1", "name": "Analytics", "createdAt": "2026-01-01T00:00:00Z", "dbtVersion": "1.10",
			"supportedDbtVersions": []string{"1.9", "1.10"}, "dbtPartialParsing": true,
			"defaultBranch": "main", "scheduleDeploymentBranch": "main",
		}}
	case "adminEnvironments":
		data = map[string]any{"workspace": map[string]any{"environments": f.environmentPage(body.Variables["type"])}}
	case "adminCreateEnvironment":
		data = map[string]any{"createEnvironment": map[string]any{"environment": f.createEnvironment(input)}}
	case "adminUpdateEnvironment":
		env, err := f.environment(input)
		if err != nil {
			writeJSON(w, err)
			return
		}
		for _, key := range []string{"name", "branch", "dbtVersion"} {
			if value, ok := input[key]; ok {
				env[key] = value
			}
		}
		data = map[string]any{"updateEnvironment": map[string]any{"environment": env}}
	case "adminDeleteEnvironment":
		slug, _ := input["slug"].(string)
		env := f.environments[slug]
		if env == nil {
			env = map[string]any{"slug": slug, "type": "SCHEDULER", "name": slug}
		}
		delete(f.environments, slug)
		data = map[string]any{"deleteEnvironment": map[string]any{"environment": env}}
	case "adminSetDefaultEnvironment":
		env, err := f.environment(input)
		if err != nil {
			writeJSON(w, err)
			return
		}
		for _, other := range f.environments {
			if other["type"] == env["type"] {
				other["isDefault"] = false
			}
		}
		env["isDefault"] = true
		data = map[string]any{"setDefaultEnvironment": map[string]any{"environment": env}}
	case "adminSetAgentEnvironmentDeferTarget":
		env, err := f.environment(input)
		if err != nil {
			writeJSON(w, err)
			return
		}
		env["deferEnvironment"], env["deferSchedule"] = nil, nil
		if target, ok := input["deferTo"].(map[string]any); ok {
			if slug, ok := target["environmentSlug"].(string); ok {
				env["deferEnvironment"] = map[string]any{"slug": slug, "name": slug}
			}
			if slug, ok := target["scheduleSlug"].(string); ok {
				env["deferSchedule"] = map[string]any{"slug": slug, "name": slug}
			}
		}
		data = map[string]any{"setAgentEnvironmentDeferTarget": map[string]any{"environment": env}}
	default:
		f.t.Errorf("fake API: unexpected operation %s", op)
		w.WriteHeader(400)
		return
	}
	writeJSON(w, map[string]any{"data": data})
}

func (f *fakeAPI) createEnvironment(input map[string]any) map[string]any {
	slug, _ := input["slug"].(string)
	if slug == "" {
		slug = strings.ToLower(strings.ReplaceAll(input["name"].(string), " ", "-"))
	}
	if existing := f.environments[slug]; existing != nil {
		return existing
	}
	env := map[string]any{
		"slug": slug, "type": input["type"], "name": input["name"],
		"isDefault": false, "branch": input["branch"], "dbtVersion": input["dbtVersion"],
		"createdAt": "2026-12-04T10:00:00Z", "deferEnvironment": nil, "deferSchedule": nil,
		"hasWarehouseConnection": false, "variableNames": []string{"DBT_TARGET"},
	}
	// Like the API, fall back to the workspace's settings when left out.
	if env["branch"] == nil {
		env["branch"] = "main"
	}
	if env["dbtVersion"] == nil {
		env["dbtVersion"] = "1.10"
	}
	f.environments[slug] = env
	return env
}

func (f *fakeAPI) environment(input map[string]any) (map[string]any, map[string]any) {
	slug, _ := input["slug"].(string)
	env := f.environments[slug]
	if env == nil {
		return nil, map[string]any{"data": nil, "errors": []any{map[string]any{
			"message": "No environment " + slug, "extensions": map[string]any{"code": "NOT_FOUND"},
		}}}
	}
	return env, nil
}

func (f *fakeAPI) environmentPage(envType any) map[string]any {
	slugs := make([]string, 0, len(f.environments))
	for slug, env := range f.environments {
		if envType == nil || env["type"] == envType {
			slugs = append(slugs, slug)
		}
	}
	sort.Strings(slugs)
	edges := make([]any, 0, len(slugs))
	for _, slug := range slugs {
		edges = append(edges, map[string]any{"node": f.environments[slug]})
	}
	return map[string]any{
		"edges":      edges,
		"totalCount": len(edges),
		"pageInfo":   map[string]any{"endCursor": nil, "hasNextPage": false},
	}
}

// do runs fn with the fake's lock held, for test steps that change it out of band.
func (f *fakeAPI) do(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
