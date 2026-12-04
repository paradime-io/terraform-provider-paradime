package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// actionsTerraform skips a test below Terraform 1.14, the first with actions.
var actionsTerraform = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

// fastBoltRuns polls runs and deploy jobs every few milliseconds for the test.
func fastBoltRuns(t *testing.T) {
	run, deploy := boltRunPollInterval, deployPollInterval
	boltRunPollInterval, deployPollInterval = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { boltRunPollInterval, deployPollInterval = run, deploy })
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

// runs returns ws-1's runs, oldest first; the caller holds the fake's lock.
func (f *fakeAPI) runs() []*fakeRun {
	var runs []*fakeRun
	for _, r := range runsOf(f.workspaces["ws-1"]).runs {
		runs = append(runs, r)
	}
	for i := range runs {
		for j := i + 1; j < len(runs); j++ {
			if runs[j].ID < runs[i].ID {
				runs[i], runs[j] = runs[j], runs[i]
			}
		}
	}
	return runs
}

// checkRuns checks ws-1's runs.
func (f *fakeAPI) checkRuns(check func(runs []*fakeRun) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var err error
		f.do(func() { err = check(f.runs()) })
		return err
	}
}

const runSchedule = `
resource "paradime_bolt_schedule" "daily" {
  slug        = "daily"
  name        = "Daily"
  environment = "production"
  schedule    = "OFF"
  commands    = ["dbt seed", "dbt build"]
}
`

// cloned gives ws-1 a clone of its repository, so its API schedules deploy.
func (f *fakeAPI) cloned() {
	f.do(func() { gitOf(f.workspaces["ws-1"]).Origin = "git@github.com:acme/analytics.git" })
}

func TestBoltRunActionStartsRun(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		TerraformVersionChecks:   actionsTerraform,
		Steps: []resource.TestStep{{
			// A YAML schedule, without waiting: the run is left going.
			Config: api.providerConfig() + invoke("paradime_bolt_run", `    schedule = "nightly"`),
			Check: api.checkRuns(func(runs []*fakeRun) error {
				if len(runs) != 1 {
					return fmt.Errorf("%d runs", len(runs))
				}
				r := runs[0]
				if r.Schedule != "nightly" || r.Reason != "terraform" || r.Branch != "" || r.state != client.BoltRunRunning ||
					strings.Join(r.Commands, ",") != "dbt build" {
					return fmt.Errorf("run = %+v", r)
				}
				return nil
			}),
		}},
	})
}

func TestBoltRunActionWaits(t *testing.T) {
	fastBoltRuns(t)
	api := newFakeAPI(t)
	api.addBoltConnection()
	api.cloned()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		TerraformVersionChecks:   actionsTerraform,
		Steps: []resource.TestStep{
			{Config: api.providerConfig() + runSchedule},
			{
				// By display name, with every override, in the provider's workspace named.
				Config: api.providerConfig() + runSchedule + invoke("paradime_bolt_run", `
    workspace_uid = "ws-1"
    schedule      = paradime_bolt_schedule.daily.name
    commands      = ["dbt seed", "dbt run", "dbt test"]
    branch        = "feature/x"
    reason        = "release"
    wait          = true
    timeout       = "1m"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					api.checkRuns(func(runs []*fakeRun) error {
						if len(runs) != 1 {
							return fmt.Errorf("%d runs", len(runs))
						}
						r := runs[0]
						if r.Schedule != "daily" || r.Reason != "release" || r.Branch != "feature/x" || r.state != client.BoltRunSuccess ||
							strings.Join(r.Commands, ",") != "dbt seed,dbt run,dbt test" {
							return fmt.Errorf("run = %+v", r)
						}
						return nil
					}),
					func(*terraform.State) error {
						var headers []string
						api.do(func() { headers = api.workspaceHeaders["triggerBoltRun"] })
						if len(headers) != 1 || headers[0] != "ws-1" {
							return fmt.Errorf("triggerBoltRun workspace headers = %q", headers)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestBoltRunActionFailures(t *testing.T) {
	fastBoltRuns(t)
	for name, tc := range map[string]struct {
		// setup runs under the fake's lock.
		setup  func(api *fakeAPI)
		config string
		err    string
		check  func(runs []*fakeRun) error
	}{
		"command fails": {
			setup: func(api *fakeAPI) {
				runsOf(api.workspaces["ws-1"]).scripts["daily"] = fakeRunScript{Fail: true, FailAt: 1}
			},
			config: `schedule = "daily"` + "\n wait = true",
			err: `(?s)Bolt run 101 of schedule "daily" ended ERROR: the run completed unsuccessfully.*` +
				"`dbt build` exited with code 1.*" + `\[11 earlier lines left out\]\s+log line 12.*log line 40\s+Database Error in model orders`,
		},
		"run breaks": {
			setup:  func(api *fakeAPI) { runsOf(api.workspaces["ws-1"]).scripts["daily"] = fakeRunScript{Broken: true} },
			config: `schedule = "daily"` + "\n wait = true",
			err:    `ended FAILED: there was an error and the run did not complete\.`,
		},
		"timeout cancels": {
			setup:  func(api *fakeAPI) { runsOf(api.workspaces["ws-1"]).scripts["daily"] = fakeRunScript{Hang: true} },
			config: `schedule = "daily"` + "\n wait = true\n timeout = \"50ms\"",
			err:    `Bolt run 101 of schedule "daily" did not end within 50ms\. It was canceled\.`,
			check: func(runs []*fakeRun) error {
				if runs[0].state != client.BoltRunCanceled {
					return fmt.Errorf("run state = %s", runs[0].state)
				}
				return nil
			},
		},
		"timeout leaves the run": {
			setup:  func(api *fakeAPI) { runsOf(api.workspaces["ws-1"]).scripts["daily"] = fakeRunScript{Hang: true} },
			config: `schedule = "daily"` + "\n wait = true\n timeout = \"50ms\"\n cancel_on_timeout = false",
			err:    `did not end within 50ms\. It keeps running in Paradime\.`,
			check: func(runs []*fakeRun) error {
				if runs[0].state != client.BoltRunRunning {
					return fmt.Errorf("run state = %s", runs[0].state)
				}
				return nil
			},
		},
		"not deployed": {
			setup:  func(api *fakeAPI) { gitOf(api.workspaces["ws-1"]).Origin = "" },
			config: `schedule = "daily"`,
			err:    `Schedule "daily" is saved but Paradime has not deployed it, so it can't run`,
		},
		"not deployed, by name": {
			setup:  func(api *fakeAPI) { gitOf(api.workspaces["ws-1"]).Origin = "" },
			config: `schedule = "Daily"`,
			err:    `Schedule "Daily" is saved but Paradime has not deployed it`,
		},
		"unknown": {
			config: `schedule = "weekly"`,
			err:    `Paradime has no deployed schedule with slug or name "weekly" in this workspace\.`,
		},
		"suspended": {
			setup:  func(api *fakeAPI) { api.bolt().schedules["daily"].Suspended = true },
			config: `schedule = "daily"`,
			err:    `Schedule 'uuid-ws-1-daily' is suspended and cannot be triggered`,
		},
		"already running": {
			setup: func(api *fakeAPI) {
				runsOf(api.workspaces["ws-1"]).runs[50] = &fakeRun{ID: 50, Schedule: "daily", Commands: []string{"dbt build"}, state: client.BoltRunRunning}
			},
			config: `schedule = "daily"`,
			err:    `This schedule already has a run in progress`,
		},
		"bad command": {
			config: `schedule = "daily"` + "\n commands = [\"rm -rf /\"]",
			err:    `Invalid command 'rm -rf /'`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI(t)
			api.addBoltConnection()
			api.cloned()
			steps := []resource.TestStep{
				{Config: api.providerConfig() + runSchedule},
				{
					PreConfig: func() {
						if tc.setup != nil {
							api.do(func() { tc.setup(api) })
						}
					},
					Config: api.providerConfig() + runSchedule + invoke("paradime_bolt_run", tc.config),
					// Terraform wraps the message: any space may be a line break.
					ExpectError: regexp.MustCompile(strings.ReplaceAll(tc.err, " ", `\s+`)),
				},
			}
			if tc.check != nil {
				steps = append(steps, resource.TestStep{
					Config: api.providerConfig() + runSchedule,
					Check:  api.checkRuns(tc.check),
				})
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				TerraformVersionChecks:   actionsTerraform,
				Steps:                    steps,
			})
		})
	}
}

func TestBoltRunActionValidation(t *testing.T) {
	api := newFakeAPI(t)
	for _, tc := range []struct{ config, err string }{
		{`schedule = "daily"` + "\n timeout = \"soon\"", `"soon" must be a positive duration`},
		{`schedule = "daily"` + "\n timeout = \"-1m\"", `"-1m" must be a positive duration`},
		{`schedule = "daily"` + "\n commands = []", `commands list must contain at least 1 elements`},
		{`schedule = ""`, `schedule string length must be at least 1`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testProviderFactories,
			TerraformVersionChecks:   actionsTerraform,
			Steps: []resource.TestStep{{
				Config:      api.providerConfig() + invoke("paradime_bolt_run", tc.config),
				ExpectError: regexp.MustCompile(tc.err),
			}},
		})
	}
}

func TestRunProgress(t *testing.T) {
	heartbeat := boltRunHeartbeat
	t.Cleanup(func() { boltRunHeartbeat = heartbeat })
	boltRunHeartbeat = time.Hour
	var events []string
	p := newRunProgress(7, func(e action.InvokeProgressEvent) { events = append(events, e.Message) })
	code := func(n int) *int { return &n }
	p.seen(&client.BoltRunStatus{State: client.BoltRunRunning})
	p.seen(&client.BoltRunStatus{State: client.BoltRunRunning, Commands: []client.BoltRunCommand{{ID: 1, Command: "dbt seed"}}})
	p.seen(&client.BoltRunStatus{State: client.BoltRunRunning, Commands: []client.BoltRunCommand{{ID: 1, Command: "dbt seed"}}})
	p.seen(&client.BoltRunStatus{State: client.BoltRunRunning, Commands: []client.BoltRunCommand{
		{ID: 1, Command: "dbt seed", ReturnCode: code(0)}, {ID: 2, Command: "dbt build"},
	}})
	boltRunHeartbeat = 0
	p.seen(&client.BoltRunStatus{State: client.BoltRunRunning, Commands: []client.BoltRunCommand{
		{ID: 1, Command: "dbt seed", ReturnCode: code(0)}, {ID: 2, Command: "dbt build"},
	}})
	p.seen(&client.BoltRunStatus{State: client.BoltRunError, Commands: []client.BoltRunCommand{
		{ID: 1, Command: "dbt seed", ReturnCode: code(0)}, {ID: 2, Command: "dbt build", ReturnCode: code(2)},
		{ID: 3, Command: "dbt docs generate", ReturnCode: code(0)},
	}})
	want := []string{
		"Bolt run 7: running `dbt seed`.",
		"Bolt run 7: `dbt seed` exited with code 0.",
		"Bolt run 7: running `dbt build`.",
		"Bolt run 7: running after 0s.",
		"Bolt run 7: `dbt build` exited with code 2.",
		"Bolt run 7: `dbt docs generate` exited with code 0.",
		"Bolt run 7: ended ERROR after 0s.",
	}
	if strings.Join(events, "\n") != strings.Join(want, "\n") {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(events, "\n"), strings.Join(want, "\n"))
	}
}

func TestTailLines(t *testing.T) {
	if got := tailLines("a\r\nb\nc", 5); got != "a\nb\nc" {
		t.Errorf("tailLines = %q", got)
	}
	if got := tailLines("a\nb\nc\nd", 2); got != "[2 earlier lines left out]\nc\nd" {
		t.Errorf("tailLines = %q", got)
	}
}

// TestActionExamples applies the documented action examples against the fake API. They
// are kept out of TestExamples, which runs on Terraform versions without actions.
func TestActionExamples(t *testing.T) {
	fastBoltRuns(t)
	for _, file := range []string{
		"../../examples/actions/paradime_bolt_run/action.tf",
		"../../examples/actions/paradime_deploy_bolt_schedules/action.tf",
	} {
		t.Run(file, func(t *testing.T) {
			api := newFakeAPI(t)
			api.addBoltConnection()
			api.cloned()
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				TerraformVersionChecks:   actionsTerraform,
				Steps:                    []resource.TestStep{{Config: api.providerConfig() + readExample(t, file)}},
				CheckDestroy: func(*terraform.State) error {
					var runs, deploys int
					api.do(func() {
						r := runsOf(api.workspaces["ws-1"])
						for _, run := range r.runs {
							if run.state == client.BoltRunSuccess {
								runs++
							}
						}
						for _, d := range r.jobs {
							if d.job.status == client.JobSucceeded {
								deploys++
							}
						}
					})
					if runs+deploys != 1 {
						return fmt.Errorf("%d successful runs and %d deploys, want one", runs, deploys)
					}
					return nil
				},
			})
		})
	}
}
