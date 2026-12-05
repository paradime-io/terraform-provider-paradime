package provider

import (
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// actionsTerraform skips a test below Terraform 1.14, the first with actions.
var actionsTerraform = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

// fastDeploys polls deploy jobs every few milliseconds for the test.
func fastDeploys(t *testing.T) {
	deploy := deployPollInterval
	deployPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { deployPollInterval = deploy })
}

// invoke declares an action and a terraform_data that invokes it when created, both named
// "this".
func invoke(actionType, body string) string {
	return invokeAs("this", actionType, body)
}

// invokeAs is invoke with another name, for a step that invokes an action again: a
// terraform_data already created invokes nothing.
func invokeAs(name, actionType, body string) string {
	return fmt.Sprintf(`
action %[2]q %[1]q {
  config {
%[3]s
  }
}

resource "terraform_data" %[1]q {
  input = "invoke"
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.%[2]s.%[1]s]
    }
  }
}
`, name, actionType, body)
}

// TestActionExamples applies the documented action examples against the fake API. They
// are kept out of TestExamples, which runs on Terraform versions without actions.
func TestActionExamples(t *testing.T) {
	fastDeploys(t)
	for _, file := range []string{
		"../../examples/actions/paradime_deploy_bolt_schedules/action.tf",
	} {
		t.Run(file, func(t *testing.T) {
			api := newFakeAPI(t)
			api.addBoltConnection()
			api.do(func() { gitOf(api.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git" })
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				TerraformVersionChecks:   actionsTerraform,
				Steps:                    []resource.TestStep{{Config: api.providerConfig() + readExample(t, file)}},
				CheckDestroy: func(*terraform.State) error {
					var deploys int
					api.do(func() {
						for _, d := range deploysOf(api.workspaces["ws-1"]).jobs {
							if d.job.status == client.JobSucceeded {
								deploys++
							}
						}
					})
					if deploys != 1 {
						return fmt.Errorf("%d deploys, want one", deploys)
					}
					return nil
				},
			})
		})
	}
}
