package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccBoltActions runs paradime_bolt_run and paradime_deploy_bolt_schedules in a new
// workspace. It has no git repository, so Paradime saves the schedule but never deploys
// it: the run is refused, and the deploy fails.
func TestAccBoltActions(t *testing.T) {
	ws := accName("actions")
	base := accWorkspace(ws) + accBoltConnection + accSchedule("probe", "probe", `
  name     = "Probe"
  schedule = "OFF"
  commands = ["dbt debug"]
`)
	run := func(name, schedule string) string {
		return invokeAs(name, "paradime_bolt_run", `
    workspace_uid = paradime_workspace.acc.id
    schedule      = `+schedule+`
    wait          = true
    timeout       = "10m"
`)
	}
	deploy := invokeAs("deploy", "paradime_deploy_bolt_schedules", `
    workspace_uid = paradime_workspace.acc.id
`)
	// Terraform wraps messages: any space may be a line break.
	wrapped := func(s string) *regexp.Regexp {
		return regexp.MustCompile(regexp.MustCompile(` +`).ReplaceAllString(s, `\s+`))
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		TerraformVersionChecks:   actionsTerraform,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{Config: base},
			{
				Config:      base + run("by_slug", "paradime_bolt_schedule.probe.slug"),
				ExpectError: wrapped(`Schedule "probe" is saved but Paradime has not deployed it, so it can't run`),
			},
			{
				Config:      base + run("by_name", `"Probe"`),
				ExpectError: wrapped(`Schedule "Probe" is saved but Paradime has not deployed it`),
			},
			{
				Config:      base + run("unknown", `"no-such-schedule"`),
				ExpectError: wrapped(`Paradime has no deployed schedule with slug or name "no-such-schedule" in this workspace\.`),
			},
			{
				Config:      base + deploy,
				ExpectError: wrapped(`INTERNAL: The schedules could not be deployed\. Contact support if this persists\.`),
			},
			{
				Config:      base + invokeAs("branch", "paradime_deploy_bolt_schedules", "    workspace_uid = paradime_workspace.acc.id\n    branch = \"no-such-branch\""),
				ExpectError: wrapped(`VALIDATION_FAILED: Schedules deploy from '[^']+', not 'no-such-branch'`),
			},
		},
	})
}
