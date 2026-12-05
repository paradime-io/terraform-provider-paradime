package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccDeployBoltSchedules checks that the deploy action surfaces Paradime's refusal of a
// branch the schedules don't deploy from. The deploy's own outcome is tested against the
// fake API.
func TestAccDeployBoltSchedules(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		TerraformVersionChecks:   actionsTerraform,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{{
			Config: accWorkspace(accName("deploy")) + invoke("paradime_deploy_bolt_schedules", `
    workspace_uid = paradime_workspace.acc.id
    branch        = "no-such-branch"
`),
			ExpectError: regexp.MustCompile(`VALIDATION_FAILED:\s+Schedules\s+deploy\s+from\s+'[^']+',\s+not\s+'no-such-branch'`),
		}},
	})
}
