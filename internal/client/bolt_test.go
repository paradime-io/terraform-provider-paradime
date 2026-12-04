package client

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestBoltScheduleInputLeavesOutUnsetFields(t *testing.T) {
	srv, calls := serve(t, reply(200, `{"data":{"updateBoltScheduleDefinition":{"schedule":{"slug":"s","name":"N","commands":["dbt run"]}}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	sla, off := int64(600), false
	_, err := c.UpdateBoltSchedule(context.Background(), "", "s", BoltScheduleInput{
		Name:            "N",
		Schedule:        "OFF",
		Environment:     "production",
		Commands:        []string{"dbt run"},
		SLASeconds:      &sla,
		TriggerOnMerge:  &off,
		ScheduleTrigger: &ScheduleTrigger{ScheduleSlug: "nightly"},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := (*calls)[0]
	if !strings.Contains(call.query, "mutation adminUpdateBoltScheduleDefinition($input: UpdateBoltScheduleDefinitionInput!)") {
		t.Errorf("query = %s", call.query)
	}
	input := call.variables["input"].(map[string]any)
	schedule := input["schedule"].(map[string]any)
	if input["slug"] != "s" {
		t.Errorf("slug = %v", input["slug"])
	}
	// Leaving out suspended keeps it; null would be refused for the booleans.
	for _, name := range []string{"suspended", "timezone", "gitBranch", "ownerEmail", "description", "triggerOnWebhook"} {
		if _, ok := schedule[name]; ok {
			t.Errorf("%s sent, want left out", name)
		}
	}
	if schedule["triggerOnMerge"] != false || schedule["slaSeconds"] != float64(600) {
		t.Errorf("schedule = %v", schedule)
	}
	want := map[string]any{"enabled": true, "scheduleName": "nightly", "triggerOn": []any{}}
	if got := schedule["scheduleTrigger"]; !reflect.DeepEqual(got, want) {
		t.Errorf("scheduleTrigger = %v, want %v", got, want)
	}
}

func TestTriggerURLSecretRequired(t *testing.T) {
	srv, _ := serve(t, reply(200, `{"data":{"rotateTriggerUrlSecret":{"triggerUrl":{"publicId":"whk_1","name":"ci"},"secret":""}}}`))
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_x"})
	if _, _, err := c.RotateTriggerURLSecret(context.Background(), "", "whk_1"); err == nil {
		t.Error("want an error for a reply without a secret")
	}
}
