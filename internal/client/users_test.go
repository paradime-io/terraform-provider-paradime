package client

import (
	"context"
	"testing"
	"time"
)

func TestFindUserPrefersMembers(t *testing.T) {
	srv, _ := serve(t, reply(200, `{"data":{"users":{"edges":[
		{"node":{"email":"ada@example.com","uid":"u-old","status":"DEACTIVATED","accountType":"ADMIN"}},
		{"node":{"email":"ada@example.com","uid":null,"status":"INVITED","inviteStatus":"EXPIRED","accountType":"BUSINESS"}},
		{"node":{"email":"ada@example.com","uid":null,"status":"INVITED","inviteStatus":"PENDING","accountType":"DEVELOPER"}},
		{"node":{"email":null,"uid":"u-ghost","status":"ACTIVE"}},
		{"node":{"email":"bob@example.com","uid":"u-bob","status":"ACTIVE","accountType":"ADMIN"}}
	],"pageInfo":{"hasNextPage":false}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_tok"})
	u, err := c.FindUser(context.Background(), "", "Ada@Example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.InviteStatus == nil || *u.InviteStatus != InviteStatusPending {
		t.Fatalf("found %+v, want the pending invitation", u)
	}
	expired := User{Status: UserStatusInvited, InviteStatus: ptrTo(InviteStatusExpired)}
	if expired.HoldsEmail() {
		t.Errorf("an expired invitation holds its email")
	}
}

func TestAPIKeyRequests(t *testing.T) {
	created := `{"data":{"createCompanyApiKey":{"companyApiKey":{"id":"7","name":"ci","workspaces":{"edges":[{"node":{"uid":"ws-b"}}]}},"token":"t"}}}`
	srv, calls := serve(t,
		reply(200, created),
		reply(200, `{"data":{"createApiKey":{"apiKey":{"id":"8"},"token":"t"}}}`),
		reply(200, `{"data":{"workspace":{"apiKeys":{"edges":[{"node":{"id":"8"}}],"pageInfo":{"hasNextPage":false}}}}}`),
	)
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-default"})
	expires := time.Date(2027, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	key, token, err := c.CreateCompanyAPIKey(context.Background(), APIKeyInput{Name: "ci", CapabilityGroups: []string{"VIEW_USAGE"}, WorkspaceUIDs: []string{"ws-b"}, ExpiresAt: &expires})
	if err != nil || token != "t" || key.ID != "7" || len(key.WorkspaceUIDs()) != 1 {
		t.Fatalf("key %+v, err %v", key, err)
	}
	if _, _, err := c.CreateAPIKey(context.Background(), "ws-a", APIKeyInput{Name: "ci", CapabilityGroups: []string{"VIEW_USAGE"}}); err != nil {
		t.Fatal(err)
	}
	if k, err := c.GetAPIKey(context.Background(), "", "8"); err != nil || k == nil {
		t.Fatalf("key %+v, err %v", k, err)
	}

	company, workspace, list := (*calls)[0], (*calls)[1], (*calls)[2]
	if h := company.header.Get(WorkspaceHeader); h != "" {
		t.Errorf("createCompanyApiKey sent workspace %q", h)
	}
	input := company.variables["input"].(map[string]any)
	if input["expiresAt"] != "2027-01-02T02:04:05Z" || input["workspaceUids"] == nil {
		t.Errorf("company input = %v", input)
	}
	if h := workspace.header.Get(WorkspaceHeader); h != "ws-a" {
		t.Errorf("createApiKey sent workspace %q", h)
	}
	input = workspace.variables["input"].(map[string]any)
	if _, ok := input["workspaceUids"]; ok {
		t.Errorf("workspace key input = %v", input)
	}
	if _, ok := input["expiresAt"]; ok {
		t.Errorf("workspace key input = %v", input)
	}
	// Reads name the workspace in the query, so a deleted one is NOT_FOUND.
	if h := list.header.Get(WorkspaceHeader); h != "" || list.variables["workspaceUid"] != "ws-default" {
		t.Errorf("apiKeys read: header %q, variable %v", h, list.variables["workspaceUid"])
	}
}

func TestParseTime(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-19T23:00:00":            "2026-12-19T23:00:00Z",
		"2026-12-04T21:10:50.223513":     "2026-12-04T21:10:50.223513Z",
		"2026-12-04T21:10:11.9385+00:00": "2026-12-04T21:10:11.9385Z",
		"2026-12-20T00:00:00+01:00":      "2026-12-19T23:00:00Z",
	} {
		got, err := ParseTime(in)
		if err != nil || got.UTC().Format(time.RFC3339Nano) != want {
			t.Errorf("ParseTime(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	if _, err := ParseTime("tomorrow"); err == nil {
		t.Errorf("ParseTime took a word")
	}
}

func ptrTo[T any](v T) *T { return &v }
