package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestDeployBoltSchedulesAction(t *testing.T) {
	fastDeploys(t)
	for name, tc := range map[string]struct {
		// setup runs under the fake's lock.
		setup  func(api *fakeAPI)
		config string
		err    string
		// jobs is how many deploys Paradime started.
		jobs int
	}{
		"deploys": {
			setup:  func(api *fakeAPI) { gitOf(api.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git" },
			config: `branch = "origin/main"`,
			jobs:   1,
		},
		// With no repository there is no YAML to read: the API schedules deploy alone.
		"no repository": {
			jobs: 1,
		},
		"YAML error": {
			setup: func(api *fakeAPI) {
				gitOf(api.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git"
				deploysOf(api.workspaces["ws-1"]).yamlError = "paradime_schedules.yml: schedules[0].schedule: invalid cron"
			},
			err:  `VALIDATION_FAILED: paradime_schedules.yml: schedules\[0\].schedule: invalid cron`,
			jobs: 1,
		},
		"schedules left out": {
			setup: func(api *fakeAPI) {
				gitOf(api.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git"
				deploysOf(api.workspaces["ws-1"]).scheduleErrors["hourly"] = "Environment 'staging' does not exist."
			},
			err:  `Paradime left out 1 of the 2 schedules it read: - hourly: Environment 'staging' does not exist.`,
			jobs: 1,
		},
		"other branch": {
			config: `branch = "develop"`,
			err:    "VALIDATION_FAILED: Schedules deploy from 'main', not 'develop'.",
		},
		"timeout": {
			setup: func(api *fakeAPI) {
				gitOf(api.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git"
				deploysOf(api.workspaces["ws-1"]).deployHangs = true
			},
			config: `timeout = "50ms"`,
			err:    `The deploy \(job job-1\) did not finish within 50ms. It may still finish in Paradime.`,
			jobs:   1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI(t)
			if tc.setup != nil {
				api.do(func() { tc.setup(api) })
			}
			step := resource.TestStep{Config: api.providerConfig() + invoke("paradime_deploy_bolt_schedules", tc.config)}
			if tc.err != "" {
				// Terraform wraps the message: any space may be a line break.
				step.ExpectError = regexp.MustCompile(strings.ReplaceAll(tc.err, " ", `\s+`))
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				TerraformVersionChecks:   actionsTerraform,
				Steps:                    []resource.TestStep{step},
				CheckDestroy: func(*terraform.State) error {
					var n int
					api.do(func() { n = len(deploysOf(api.workspaces["ws-1"]).jobs) })
					if n != tc.jobs {
						return fmt.Errorf("%d deploys, want %d", n, tc.jobs)
					}
					return nil
				},
			})
		})
	}
}
