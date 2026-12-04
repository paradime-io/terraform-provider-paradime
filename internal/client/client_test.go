package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type recorded struct {
	header    http.Header
	query     string
	variables map[string]any
}

// serve answers each request with the next reply: status and JSON body.
func serve(t *testing.T, replies ...func(w http.ResponseWriter)) (*httptest.Server, *[]recorded) {
	t.Helper()
	var calls []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding request: %v", err)
		}
		calls = append(calls, recorded{header: r.Header.Clone(), query: body.Query, variables: body.Variables})
		if len(calls) > len(replies) {
			t.Errorf("unexpected request %d", len(calls))
			w.WriteHeader(500)
			return
		}
		replies[len(calls)-1](w)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func reply(status int, body string, headers ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func newClient(t *testing.T, cfg Config) (*Client, *[]time.Duration) {
	t.Helper()
	var slept []time.Duration
	cfg.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, &slept
}

func TestNewRequiresKeyForLegacySecret(t *testing.T) {
	_, err := New(Config{Endpoint: "http://x", APISecret: "legacy"})
	if err == nil || !strings.Contains(err.Error(), "API key is required") {
		t.Fatalf("got %v", err)
	}
	if _, err := New(Config{Endpoint: "http://x", APISecret: "prdm_wsp_abc"}); err != nil {
		t.Fatalf("bearer token: %v", err)
	}
}

func TestBearerAndWorkspaceHeaders(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"workspace":null}}`), reply(200, `{"data":{"workspace":null}}`), reply(200, `{"data":{"workspace":null}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-default", UserAgent: "ua/1"})

	if _, err := c.GetWorkspace(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListEnvironments(context.Background(), "ws-other", ""); err != nil {
		t.Fatal(err)
	}
	// A workspace read by uid names it in the query, not the header: a deleted workspace is
	// then NOT_FOUND rather than MISSING_CAPABILITY.
	if _, err := c.GetWorkspace(context.Background(), "ws-other"); err != nil {
		t.Fatal(err)
	}
	first, second, third := (*calls)[0], (*calls)[1], (*calls)[2]
	if got := third.header.Get(WorkspaceHeader); got != "" {
		t.Errorf("workspace read by uid sent header %q", got)
	}
	if third.variables["workspaceUid"] != "ws-other" {
		t.Errorf("workspace read by uid: variable = %v", third.variables["workspaceUid"])
	}
	if got := first.header.Get("Authorization"); got != "Bearer prdm_cmp_tok" {
		t.Errorf("Authorization = %q", got)
	}
	if got := first.header.Get(WorkspaceHeader); got != "ws-default" {
		t.Errorf("default workspace header = %q", got)
	}
	if first.variables["workspaceUid"] != nil {
		t.Errorf("default workspace variable = %v, want null", first.variables["workspaceUid"])
	}
	if got := second.header.Get(WorkspaceHeader); got != "ws-other" {
		t.Errorf("override workspace header = %q", got)
	}
	if second.variables["workspaceUid"] != "ws-other" {
		t.Errorf("override workspace variable = %v", second.variables["workspaceUid"])
	}
	if got := first.header.Get("User-Agent"); got != "ua/1" {
		t.Errorf("User-Agent = %q", got)
	}
}

func TestLegacyKeyHeaders(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"workspace":null}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APIKey: "key", APISecret: "secret"})
	if _, err := c.GetWorkspace(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	h := (*calls)[0].header
	if h.Get("X-API-KEY") != "key" || h.Get("X-API-SECRET") != "secret" || h.Get("Authorization") != "" {
		t.Errorf("headers = %v", h)
	}
	if h.Get(WorkspaceHeader) != "" {
		t.Errorf("unexpected workspace header %q", h.Get(WorkspaceHeader))
	}
}

func TestTypedErrors(t *testing.T) {
	srv, _ := serve(t, reply(200, `{"data":null,"errors":[{"message":"No such thing","extensions":{"code":"NOT_FOUND","field":["input","slug"]}}]}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	_, err := c.GetWorkspace(context.Background(), "")
	if !IsNotFound(err) {
		t.Fatalf("want NOT_FOUND, got %v", err)
	}
	if got := err.Error(); got != "NOT_FOUND: No such thing (field: input.slug)" {
		t.Errorf("message = %q", got)
	}
}

func TestRetriesRateLimited(t *testing.T) {
	srv, calls := serve(t,
		reply(200, `{"errors":[{"message":"slow down","extensions":{"code":"RATE_LIMITED","retryAfter":2}}]}`),
		reply(429, `too many`, "Retry-After", "0.5"),
		reply(200, `{"data":{"workspace":{"uid":"w","name":"W"}}}`),
	)
	c, slept := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	ws, err := c.GetWorkspace(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if ws.UID != "w" || len(*calls) != 3 {
		t.Errorf("workspace %+v after %d calls", ws, len(*calls))
	}
	want := []time.Duration{2 * time.Second, 500 * time.Millisecond}
	if len(*slept) != 2 || (*slept)[0] != want[0] || (*slept)[1] != want[1] {
		t.Errorf("slept %v, want %v", *slept, want)
	}
}

func TestRateLimitGivesUp(t *testing.T) {
	limited := reply(429, `x`, "Retry-After", "1")
	zero := 1
	srv, calls := serve(t, limited, limited)
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x", MaxRateLimitRetries: &zero})
	_, err := c.GetWorkspace(context.Background(), "")
	if !HasCode(err, CodeRateLimited) || len(*calls) != 2 {
		t.Fatalf("err %v after %d calls", err, len(*calls))
	}

	srv2, calls2 := serve(t, reply(429, `x`, "Retry-After", "3600"))
	c2, _ := newClient(t, Config{Endpoint: srv2.URL, APISecret: "prdm_wsp_x"})
	if _, err := c2.GetWorkspace(context.Background(), ""); !HasCode(err, CodeRateLimited) || len(*calls2) != 1 {
		t.Fatalf("long wait: err %v after %d calls", err, len(*calls2))
	}
}

func TestUnreadableLinksReadNull(t *testing.T) {
	body := `{
		"data": {"workspace": {"environments": {
			"edges": [{"node": {"slug": "agent", "type": "AGENT", "name": "Agent", "deferSchedule": null}}],
			"totalCount": 1, "pageInfo": {"endCursor": "c1", "hasNextPage": false}}}},
		"errors": [{"message": "no", "path": ["workspace", "environments", "edges", 0, "node", "deferSchedule"],
			"extensions": {"code": "MISSING_CAPABILITY"}}]
	}`
	srv, _ := serve(t, reply(200, body))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	envs, err := c.ListEnvironments(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || envs[0].DeferSchedule != nil {
		t.Errorf("environments = %+v", envs)
	}
}

func TestOtherMissingCapabilityFails(t *testing.T) {
	body := `{"data": {"workspace": null}, "errors": [{"message": "no", "path": ["workspace"], "extensions": {"code": "MISSING_CAPABILITY"}}]}`
	srv, _ := serve(t, reply(200, body))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	if _, err := c.ListEnvironments(context.Background(), "", ""); !HasCode(err, CodeMissingCapability) {
		t.Fatalf("got %v", err)
	}
}

func TestPagination(t *testing.T) {
	page := func(slug, cursor string, more bool) func(w http.ResponseWriter) {
		return reply(200, `{"data":{"workspace":{"environments":{"edges":[{"node":{"slug":"`+slug+`","type":"SCHEDULER","name":"N"}}],"totalCount":2,"pageInfo":{"endCursor":"`+cursor+`","hasNextPage":`+map[bool]string{true: "true", false: "false"}[more]+`}}}}}`)
	}
	srv, calls := serve(t, page("a", "c1", true), page("b", "c2", false))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	env, err := c.GetEnvironment(context.Background(), "", "b", "")
	if err != nil {
		t.Fatal(err)
	}
	if env == nil || env.Slug != "b" {
		t.Fatalf("env = %+v", env)
	}
	if (*calls)[0].variables["after"] != nil || (*calls)[1].variables["after"] != "c1" {
		t.Errorf("cursors: %v, %v", (*calls)[0].variables["after"], (*calls)[1].variables["after"])
	}
	if (*calls)[0].variables["first"] != float64(MaxPageSize) {
		t.Errorf("first = %v", (*calls)[0].variables["first"])
	}
}

func TestUpdateSendsNullForClearedFields(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"updateEnvironment":{"environment":{"slug":"s","type":"SCHEDULER","name":"N"}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	name := "N"
	_, err := c.UpdateEnvironment(context.Background(), "", UpdateEnvironmentInput{
		Slug: "s",
		Set:  map[string]*string{"name": &name, "branch": nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := (*calls)[0].variables["input"].(map[string]any)
	if v, ok := input["branch"]; !ok || v != nil {
		t.Errorf("branch = %v (present %v), want null", v, ok)
	}
	if _, ok := input["dbtVersion"]; ok {
		t.Errorf("dbtVersion sent, want left out")
	}
	if !strings.Contains((*calls)[0].query, "mutation adminUpdateEnvironment($input: UpdateEnvironmentInput!)") {
		t.Errorf("query = %s", (*calls)[0].query)
	}
}

func TestRedactsCompanyToken(t *testing.T) {
	if got := RedactEndpoint("https://api.paradime.io/api/v1/secret-company-token/graphql"); got != "https://api.paradime.io/api/v1/***/graphql" {
		t.Errorf("RedactEndpoint = %q", got)
	}

	srv, _ := serve(t, reply(500, `boom at /api/v1/secret-company-token/graphql and secret-company-token`))
	c, _ := newClient(t, Config{Endpoint: srv.URL + "/api/v1/secret-company-token/graphql", APISecret: "prdm_wsp_x"})
	_, err := c.GetWorkspace(context.Background(), "")
	if err == nil || strings.Contains(err.Error(), "secret-company-token") {
		t.Fatalf("error leaks the token: %v", err)
	}

	c2, _ := newClient(t, Config{Endpoint: "http://127.0.0.1:1/api/v1/secret-company-token/graphql", APISecret: "prdm_wsp_x"})
	_, err = c2.GetWorkspace(context.Background(), "")
	var connErr *ConnectionError
	if !errors.As(err, &connErr) || strings.Contains(err.Error(), "secret-company-token") {
		t.Fatalf("connection error leaks the token or has the wrong type: %v", err)
	}
}
