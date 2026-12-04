package provider

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// expectAlerts checks where the fake sends ws's alerts.
func (f *fakeAPI) expectAlerts(t *testing.T, ws string, slack []string, admins bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.do(func() {
			targets := alertTargets(f.workspaces[ws])
			if strings.Join(targets.Slack, ",") != strings.Join(slack, ",") || targets.WorkspaceAdmins != admins {
				t.Errorf("%s: alerts go to Slack %v and admins %v, want %v and %v", ws, targets.Slack, targets.WorkspaceAdmins, slack, admins)
			}
		})
		return nil
	}
}

func TestAlertNotificationsLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_alert_notifications.this"
	config := func(body string) string {
		return api.providerConfig() + `
resource "paradime_alert_notifications" "this" {
` + body + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Destroying it resets Paradime's defaults.
		CheckDestroy: api.expectAlerts(t, "ws-1", nil, false),
		Steps: []resource.TestStep{
			{
				Config: config(`email_workspace_admins = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "ws-1"),
					resource.TestCheckResourceAttr(addr, "email_workspace_admins", "true"),
					resource.TestCheckResourceAttr(addr, "slack_channel_ids.#", "0"),
					resource.TestCheckResourceAttr(addr, "slack_user_ids.#", "0"),
					api.expectAlerts(t, "ws-1", nil, true),
				),
			},
			{
				// Slack isn't connected: Paradime refuses Slack ids.
				PreConfig:   func() { api.do(func() { api.account().slackDisconnected = true }) },
				Config:      config(`slack_channel_ids = ["C0123456789"]`),
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*Slack\s+is\s+not\s+connected`),
			},
			{
				PreConfig: func() { api.do(func() { api.account().slackDisconnected = false }) },
				Config: config(`
  slack_channel_ids = ["C0123456789", "G0123456789"]
  slack_user_ids    = ["U0123456789"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "email_workspace_admins", "false"),
					resource.TestCheckTypeSetElemAttr(addr, "slack_channel_ids.*", "G0123456789"),
					resource.TestCheckResourceAttr(addr, "slack_user_ids.#", "1"),
					api.expectAlerts(t, "ws-1", []string{"C0123456789", "G0123456789", "U0123456789"}, false),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
			{
				// Changed outside Terraform: set back.
				PreConfig: func() {
					api.do(func() { alertTargets(api.workspaces["ws-1"]).Slack = []string{"C999"} })
				},
				Config: config(`
  slack_channel_ids = ["C0123456789", "G0123456789"]
  slack_user_ids    = ["U0123456789"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: api.expectAlerts(t, "ws-1", []string{"C0123456789", "G0123456789", "U0123456789"}, false),
			},
			{
				// Teams destinations, set in Paradime, rule out Slack ones.
				PreConfig: func() {
					api.do(func() { alertTargets(api.workspaces["ws-1"]).Teams = []string{"alerts"} })
				},
				Config: config(`
  slack_channel_ids = ["C0123456789"]
`),
				ExpectError: regexp.MustCompile(`Slack\s+or\s+Microsoft\s+Teams,\s+not\s+both`),
			},
			{
				// Without Slack destinations, it works.
				Config: config(`email_workspace_admins = true`),
				Check:  api.expectAlerts(t, "ws-1", []string{}, true),
			},
		},
	})
}

// For a company token, the resource can target another workspace, and is imported by its uid.
func TestAlertNotificationsOtherWorkspace(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-other")
	config := api.providerConfig() + `
resource "paradime_alert_notifications" "other" {
  workspace_uid          = "ws-other"
  email_workspace_admins = true
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectAlerts(t, "ws-other", nil, false),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_alert_notifications.other", "id", "ws-other"),
					api.expectAlerts(t, "ws-other", nil, true),
					api.expectAlerts(t, "ws-1", nil, false),
				),
			},
			{
				ResourceName:      "paradime_alert_notifications.other",
				ImportState:       true,
				ImportStateId:     "ws-other",
				ImportStateVerify: true,
			},
			{
				ResourceName:  "paradime_alert_notifications.other",
				ImportState:   true,
				ImportStateId: "ws-other/BOLT_SYSTEM",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

func TestAlertNotificationsValidation(t *testing.T) {
	api := newFakeAPI(t)
	for _, tc := range []struct{ body, err string }{
		{`slack_channel_ids = ["U0123456789"]`, `is a Slack user id`},
		{`slack_user_ids = ["C0123456789"]`, `is not a Slack user id`},
		{`slack_channel_ids = [" C0123456789"]`, `blank or starts or ends with whitespace`},
		{`slack_channel_ids = [""]`, `blank`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testProviderFactories,
			Steps: []resource.TestStep{{
				Config: api.providerConfig() + `
resource "paradime_alert_notifications" "this" {
  ` + tc.body + `
}
`,
				ExpectError: regexp.MustCompile(tc.err),
			}},
		})
	}
}
