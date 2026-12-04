package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// fakeAPI is an in-memory stand-in for the Paradime Admin API, answering the operations
// the provider sends by their GraphQL operation name.
//
// Its rules follow the backend: business_logic/external_api/admin/environments.py and
// gql/admin_api/environment.py in paradime-io/paradime-backend. When the backend changes,
// change this to match.
type fakeAPI struct {
	t      *testing.T
	mu     sync.Mutex
	server *httptest.Server

	// environments, deleted and connections are the maps of the workspace the request in
	// progress targets; between requests, those of the provider's workspace, ws-1.
	environments map[string]*fakeEnvironment
	deleted      map[string]*fakeEnvironment
	connections  map[string]*fakeConnection
	workspaces   map[string]*fakeWorkspace
	nextUID      int
	schedules    map[string]bool
	dbtVersions  map[string]bool

	// requests counts the requests per operation name.
	requests map[string]int
	// workspaceHeaders holds the X-Paradime-Workspace header per operation name.
	workspaceHeaders map[string][]string
}

type fakeEnvironment struct {
	Slug             string
	Type             string
	Name             string
	IsDefault        bool
	Branch           *string
	DbtVersion       *string
	DeferEnvironment string
	DeferSchedule    string
}

var (
	operationName = regexp.MustCompile(`(?:query|mutation)\s+(\w+)`)
	fakeSlugRule  = regexp.MustCompile(client.SlugPattern)
	nonSlugChars  = regexp.MustCompile(`[^a-z0-9]+`)
)

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		t: t,
		// Every workspace has the built-in production Bolt environment and a default agent
		// environment.
		environments: map[string]*fakeEnvironment{
			"production": {Slug: "production", Type: client.EnvironmentTypeScheduler, Name: "Production", IsDefault: true},
			"dinoai":     {Slug: "dinoai", Type: client.EnvironmentTypeAgent, Name: "DinoAI", IsDefault: true, DeferEnvironment: "production"},
		},
		deleted:          map[string]*fakeEnvironment{},
		schedules:        map[string]bool{"nightly": true, "hourly": true},
		dbtVersions:      map[string]bool{"1.9-latest": true, "1.10-latest": true},
		requests:         map[string]int{},
		workspaceHeaders: map[string][]string{},
	}
	f.workspaces = map[string]*fakeWorkspace{"ws-1": {
		UID: "ws-1", Name: "Analytics", DbtVersion: "1.10-latest", PartialParsing: true,
		DefaultBranch: ptr("main"), ScheduleBranch: ptr("main"),
		environments: f.environments, deleted: f.deleted, connections: map[string]*fakeConnection{},
	}}
	f.use(f.workspaces["ws-1"])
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

type fakeError struct {
	code    client.ErrorCode
	message string
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer prdm_wsp_test" {
		writeError(w, &fakeError{client.CodeUnauthenticated, "bad token"})
		return
	}
	if r.Header.Get(client.RuntimeHeader) != client.Runtime {
		f.t.Errorf("fake API: %s header = %q", client.RuntimeHeader, r.Header.Get(client.RuntimeHeader))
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
	f.workspaceHeaders[op] = append(f.workspaceHeaders[op], r.Header.Get(client.WorkspaceHeader))
	input, _ := body.Variables["input"].(map[string]any)

	var (
		data any
		ferr *fakeError
		env  *fakeEnvironment
	)
	for _, h := range fakeAccountHandlers {
		if data, ferr, handled := h(f, op, r.Header.Get(client.WorkspaceHeader), body.Variables); handled {
			if ferr != nil {
				writeError(w, ferr)
				return
			}
			writeJSON(w, map[string]any{"data": data})
			return
		}
	}
	if data, ferr, handled := f.handleAccount(op, r.Header.Get(client.WorkspaceHeader), body.Variables); handled {
		if ferr != nil {
			writeError(w, ferr)
			return
		}
		writeJSON(w, map[string]any{"data": data})
		return
	}
	// The rest act on the workspace in X-Paradime-Workspace, the provider's when absent.
	uid := r.Header.Get(client.WorkspaceHeader)
	if uid == "" {
		uid = "ws-1"
	}
	ws := f.workspaces[uid]
	if ws == nil || ws.Deleted {
		writeError(w, &fakeError{client.CodeMissingCapability, fmt.Sprintf("This Account API key is not allowed for workspace '%s'.", uid)})
		return
	}
	f.use(ws)
	defer f.use(f.workspaces["ws-1"])
	for _, h := range fakeWorkspaceHandlers {
		if data, ferr, handled := h(f, ws, op, body.Variables); handled {
			if ferr != nil {
				writeError(w, ferr)
				return
			}
			writeJSON(w, map[string]any{"data": data})
			return
		}
	}
	if data, ferr, handled := f.handleConnections(op, body.Variables); handled {
		if ferr != nil {
			writeError(w, ferr)
			return
		}
		writeJSON(w, map[string]any{"data": data})
		return
	}
	switch op {
	case "adminEnvironments":
		envType, _ := body.Variables["type"].(string)
		data = map[string]any{"workspace": map[string]any{"environments": f.page(envType)}}
	case "adminCreateEnvironment":
		env, ferr = f.create(input)
	case "adminUpdateEnvironment":
		env, ferr = f.update(input)
	case "adminDeleteEnvironment":
		env, ferr = f.delete(input)
	case "adminSetDefaultEnvironment":
		env, ferr = f.setDefault(input)
	case "adminSetAgentEnvironmentDeferTarget":
		env, ferr = f.setDeferTarget(input)
	default:
		f.t.Errorf("fake API: unexpected operation %s", op)
		w.WriteHeader(400)
		return
	}
	if ferr != nil {
		writeError(w, ferr)
		return
	}
	if env != nil {
		field := strings.ToLower(op[5:6]) + op[6:] // adminCreateEnvironment -> createEnvironment
		data = map[string]any{field: map[string]any{"environment": f.node(env)}}
	}
	writeJSON(w, map[string]any{"data": data})
}

func (f *fakeAPI) create(input map[string]any) (*fakeEnvironment, *fakeError) {
	envType, _ := input["type"].(string)
	name := strings.TrimSpace(fmt.Sprint(input["name"]))
	if name == "" {
		return nil, &fakeError{client.CodeValidationFailed, "An environment name cannot be blank."}
	}
	branch, dbtVersion := blankAsNull(input["branch"]), blankAsNull(input["dbtVersion"])
	if dbtVersion != nil && !f.dbtVersions[*dbtVersion] {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("dbt version %q is not one this company can use.", *dbtVersion)}
	}
	slug, given := input["slug"].(string)
	if given {
		if !fakeSlugRule.MatchString(slug) || len(slug) > client.SlugMaxLength || slug == "production" {
			return nil, &fakeError{client.CodeValidationFailed, "A slug is lowercase letters and digits in groups joined by single hyphens, at most 80 characters, and is not `production`."}
		}
		if existing := f.environments[slug]; existing != nil {
			if existing.Type != envType || existing.Name != name || !equalPtr(existing.Branch, branch) || !equalPtr(existing.DbtVersion, dbtVersion) {
				return nil, &fakeError{client.CodeConflict, "An environment with this slug already exists with other settings."}
			}
			return existing, nil
		}
	} else {
		base := strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
		slug = base
		for i := 2; f.environments[slug] != nil || slug == "production"; i++ {
			slug = fmt.Sprintf("%s-%d", base, i)
		}
	}
	env := &fakeEnvironment{Slug: slug, Type: envType, Name: name, Branch: branch, DbtVersion: dbtVersion}
	if envType == client.EnvironmentTypeAgent {
		// A new agent environment defers to the default Bolt environment.
		env.DeferEnvironment = f.defaultOf(client.EnvironmentTypeScheduler)
	}
	delete(f.deleted, slug)
	f.environments[slug] = env
	return env, nil
}

func (f *fakeAPI) update(input map[string]any) (*fakeEnvironment, *fakeError) {
	env, ferr := f.require(input)
	if ferr != nil {
		return nil, ferr
	}
	if value, ok := input["name"]; ok {
		if value == nil {
			return nil, &fakeError{client.CodeValidationFailed, "`name` cannot be null; leave it out to keep its value."}
		}
		name := strings.TrimSpace(fmt.Sprint(value))
		if name == "" {
			return nil, &fakeError{client.CodeValidationFailed, "An environment name cannot be blank."}
		}
		env.Name = name
	}
	if value, ok := input["branch"]; ok {
		env.Branch = blankAsNull(value)
	}
	if value, ok := input["dbtVersion"]; ok {
		version := blankAsNull(value)
		if version != nil && !f.dbtVersions[*version] {
			return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("dbt version %q is not one this company can use.", *version)}
		}
		env.DbtVersion = version
	}
	return env, nil
}

func (f *fakeAPI) delete(input map[string]any) (*fakeEnvironment, *fakeError) {
	slug, _ := input["slug"].(string)
	env := f.environments[slug]
	if env == nil {
		if gone := f.deleted[slug]; gone != nil {
			return gone, nil
		}
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no environment with slug %q.", slug)}
	}
	if env.Type == client.EnvironmentTypeScheduler && slug == "production" {
		return nil, &fakeError{client.CodeConflict, "The built-in `production` environment can't be deleted."}
	}
	if env.IsDefault {
		return nil, &fakeError{client.CodeConflict, "This is the workspace's default environment of its type; make another one the default first."}
	}
	if env.Type == client.EnvironmentTypeScheduler {
		var deferring []string
		for _, other := range f.environments {
			if other.Type == client.EnvironmentTypeAgent && other.DeferEnvironment == slug {
				deferring = append(deferring, fmt.Sprintf("%q", other.Slug))
			}
		}
		if len(deferring) > 0 {
			sort.Strings(deferring)
			return nil, &fakeError{client.CodeConflict, fmt.Sprintf("Agent environments %s defer to this environment; point them elsewhere first.", strings.Join(deferring, ", "))}
		}
	}
	delete(f.environments, slug)
	f.deleted[slug] = env
	return env, nil
}

func (f *fakeAPI) setDefault(input map[string]any) (*fakeEnvironment, *fakeError) {
	env, ferr := f.require(input)
	if ferr != nil {
		return nil, ferr
	}
	for _, other := range f.environments {
		if other.Type == env.Type {
			other.IsDefault = false
		}
	}
	env.IsDefault = true
	return env, nil
}

func (f *fakeAPI) setDeferTarget(input map[string]any) (*fakeEnvironment, *fakeError) {
	env, ferr := f.require(input)
	if ferr != nil {
		return nil, ferr
	}
	if env.Type != client.EnvironmentTypeAgent {
		return nil, &fakeError{client.CodeValidationFailed, "Only an agent environment has a defer target."}
	}
	target, _ := input["deferTo"].(map[string]any)
	environmentSlug, _ := target["environmentSlug"].(string)
	scheduleSlug, _ := target["scheduleSlug"].(string)
	switch {
	case target == nil:
	case (environmentSlug == "") == (scheduleSlug == ""):
		return nil, &fakeError{client.CodeValidationFailed, "Set exactly one of `environmentSlug` and `scheduleSlug`, or send `deferTo: null` to clear the target."}
	case environmentSlug != "":
		if other := f.environments[environmentSlug]; other == nil || other.Type != client.EnvironmentTypeScheduler {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no Bolt environment with slug %q.", environmentSlug)}
		}
	case !f.schedules[scheduleSlug]:
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no Bolt schedule with slug %q.", scheduleSlug)}
	}
	env.DeferEnvironment, env.DeferSchedule = environmentSlug, scheduleSlug
	return env, nil
}

func (f *fakeAPI) require(input map[string]any) (*fakeEnvironment, *fakeError) {
	slug, _ := input["slug"].(string)
	if env := f.environments[slug]; env != nil {
		return env, nil
	}
	return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no environment with slug %q.", slug)}
}

func (f *fakeAPI) defaultOf(envType string) string {
	for _, env := range f.environments {
		if env.Type == envType && env.IsDefault {
			return env.Slug
		}
	}
	return ""
}

// node renders env as the API does; a link to something that no longer exists reads null.
func (f *fakeAPI) node(env *fakeEnvironment) map[string]any {
	var deferEnvironment, deferSchedule any
	if target := f.environments[env.DeferEnvironment]; target != nil {
		deferEnvironment = map[string]any{"slug": target.Slug, "name": target.Name}
	}
	if f.schedules[env.DeferSchedule] {
		deferSchedule = map[string]any{"slug": env.DeferSchedule, "name": env.DeferSchedule}
	}
	return map[string]any{
		"slug": env.Slug, "type": env.Type, "name": env.Name, "isDefault": env.IsDefault,
		"branch": env.Branch, "dbtVersion": env.DbtVersion, "createdAt": "2026-12-04T10:00:00Z",
		"deferEnvironment": deferEnvironment, "deferSchedule": deferSchedule,
		"hasWarehouseConnection": false, "variableNames": []string{"DBT_TARGET"},
	}
}

func (f *fakeAPI) page(envType string) map[string]any {
	slugs := make([]string, 0, len(f.environments))
	for slug, env := range f.environments {
		if envType == "" || env.Type == envType {
			slugs = append(slugs, slug)
		}
	}
	sort.Strings(slugs)
	edges := make([]any, 0, len(slugs))
	for _, slug := range slugs {
		edges = append(edges, map[string]any{"node": f.node(f.environments[slug])})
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

func blankAsNull(value any) *string {
	s, ok := value.(string)
	if !ok || s == "" {
		return nil
	}
	return &s
}

func equalPtr(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func writeError(w http.ResponseWriter, e *fakeError) {
	writeJSON(w, map[string]any{"data": nil, "errors": []any{map[string]any{
		"message": e.message, "extensions": map[string]any{"code": string(e.code)},
	}}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
