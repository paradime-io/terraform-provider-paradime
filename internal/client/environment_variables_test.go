package client

import (
	"context"
	"testing"
)

func TestEnvironmentVariableScopes(t *testing.T) {
	empty := `{"data":{"workspace":{"environmentVariables":{"edges":[],"totalCount":0,"pageInfo":{"hasNextPage":false}}}}}`
	srv, calls := serve(t,
		reply(200, empty),
		reply(200, empty),
		reply(200, `{"data":{"setEnvironmentVariables":{"changedNames":["A"]}}}`),
		reply(200, `{"data":{"deleteEnvironmentVariables":{"deletedNames":[]}}}`),
	)
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	ctx := context.Background()
	if _, err := c.ListEnvironmentVariables(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListEnvironmentVariables(ctx, "", "ci"); err != nil {
		t.Fatal(err)
	}
	changed, err := c.SetEnvironmentVariables(ctx, "", "", map[string]string{"A": "1"}, VariableModeMerge)
	if err != nil || len(changed) != 1 || changed[0] != "A" {
		t.Fatalf("set: %v, %v", changed, err)
	}
	if _, err := c.DeleteEnvironmentVariables(ctx, "", "ci", []string{"A"}); err != nil {
		t.Fatal(err)
	}

	// The workspace's variables send no environment slug: Paradime refuses one.
	workspace, environment := (*calls)[0].variables, (*calls)[1].variables
	if workspace["scope"] != VariableScopeWorkspace || workspace["environmentSlug"] != nil {
		t.Errorf("workspace list: %v", workspace)
	}
	if environment["scope"] != VariableScopeEnvironment || environment["environmentSlug"] != "ci" {
		t.Errorf("environment list: %v", environment)
	}
	set := (*calls)[2].variables["input"].(map[string]any)
	if _, ok := set["environmentSlug"]; ok || set["scope"] != VariableScopeWorkspace || set["mode"] != VariableModeMerge {
		t.Errorf("set input: %v", set)
	}
	del := (*calls)[3].variables["input"].(map[string]any)
	if del["scope"] != VariableScopeEnvironment || del["environmentSlug"] != "ci" {
		t.Errorf("delete input: %v", del)
	}
}

func TestSetAlertNotificationsSendsEmptyLists(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"setAlertNotifications":{"alertNotifications":{"category":"BOLT_SYSTEM"}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	off := false
	_, err := c.SetAlertNotifications(context.Background(), "", SetAlertNotificationsInput{
		Category: AlertCategoryBoltSystem, Slack: &SlackAlertDestination{}, Email: &off,
	})
	if err != nil {
		t.Fatal(err)
	}
	slack := (*calls)[0].variables["input"].(map[string]any)["slack"].(map[string]any)
	for _, field := range []string{"channelIds", "userIds"} {
		if list, ok := slack[field].([]any); !ok || len(list) != 0 {
			t.Errorf("%s = %v, want []", field, slack[field])
		}
	}
}

func TestSecretHint(t *testing.T) {
	for value, want := range map[string]string{
		"AKIAEXAMPLE00001234": "****1234",
		"123456789":           "****6789",
		"12345678":            "****",
		"":                    "****",
	} {
		if got := SecretHint(value); got != want {
			t.Errorf("SecretHint(%q) = %q, want %q", value, got, want)
		}
	}
}
