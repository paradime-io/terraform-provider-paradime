package client

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// An update sends the whole definition: false writes and empty tool lists are sent, and
// unset fields are left out, which clears them.
func TestUpdateDinoAIAgentSendsTheDefinition(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"updateDinoAiAgentDefinition":{"dinoAiAgentDefinition":{
		"slug":"a","name":"A","source":"UI","environment":null,
		"agentsSquad":{"totalCount":2,"edges":[{"node":{"slug":"b"}},{"node":{"slug":"c"}}]}}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	slug, no := "a", false
	agent, err := c.UpdateDinoAIAgent(context.Background(), "", DinoAIAgentInput{
		Slug: &slug,
		Name: "A",
		Spec: DinoAIAgentSpec{
			Role: "r", Goal: "g", Backstory: "b",
			McpTools:  &DinoAIToolGate{Mode: "DENYLIST", Names: []string{}},
			GitWrites: &DinoAIGitWrites{Comment: &no},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if agent.FromCode() || !reflect.DeepEqual(agent.Squad(), []string{"b", "c"}) {
		t.Errorf("agent = %+v, squad %v", agent, agent.Squad())
	}
	call := (*calls)[0]
	if !strings.Contains(call.query, "mutation adminUpdateDinoAiAgentDefinition($input: UpdateDinoAiAgentDefinitionInput!)") {
		t.Errorf("query = %s", call.query)
	}
	input := call.variables["input"].(map[string]any)
	for _, field := range []string{"slackBotName", "slackBotIconUrl"} {
		if _, ok := input[field]; ok {
			t.Errorf("%s sent, want left out", field)
		}
	}
	spec := input["spec"].(map[string]any)
	want := map[string]any{
		"role": "r", "goal": "g", "backstory": "b",
		"mcpTools":  map[string]any{"mode": "DENYLIST", "names": []any{}},
		"gitWrites": map[string]any{"comment": false},
	}
	if !reflect.DeepEqual(spec, want) {
		t.Errorf("spec = %v, want %v", spec, want)
	}
}

func TestUpdateDinoAIAgentNeedsASlug(t *testing.T) {
	c, _ := newClient(t, Config{Endpoint: "http://127.0.0.1:1", APISecret: "prdm_wsp_x"})
	if _, err := c.UpdateDinoAIAgent(context.Background(), "", DinoAIAgentInput{Name: "A"}); err == nil {
		t.Error("no error without a slug")
	}
}
