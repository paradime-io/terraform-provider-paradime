package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// accBoltConnection gives the new workspace's default Bolt environment a DuckDB connection:
// Paradime refuses dbt commands in a workspace with none.
const accBoltConnection = `
resource "paradime_warehouse_connection" "bolt" {
  workspace_uid    = paradime_workspace.acc.id
  scope            = "SCHEDULER"
  environment_slug = paradime_workspace.acc.default_bolt_environment
  name             = "DuckDB"
  target_name      = "prod"
  threads          = 1
` + accDuckDB + `
}
`

// accSchedule declares paradime_bolt_schedule.<name> in the new workspace.
func accSchedule(name, slug, body string) string {
	return fmt.Sprintf(`
resource "paradime_bolt_schedule" %q {
  workspace_uid = paradime_workspace.acc.id
  slug          = %q
  environment   = paradime_workspace.acc.default_bolt_environment
  depends_on    = [paradime_warehouse_connection.bolt]
%s
}
`, name, slug, body)
}

func accTriggerURL(body string) string {
	return `
resource "paradime_bolt_trigger_url" "ci" {
  workspace_uid = paradime_workspace.acc.id
  schedule_slug = paradime_bolt_schedule.daily.slug
  name          = "ci"
` + body + `
}
`
}

// TestAccBoltSchedule creates, changes, imports and replaces a schedule, its Trigger URL
// and a schedule it runs after, in a new workspace with no git repository: Paradime saves
// and deploys API schedules without one.
func TestAccBoltSchedule(t *testing.T) {
	ws := accName("bolt")
	const (
		schedule = "paradime_bolt_schedule.daily"
		url      = "paradime_bolt_trigger_url.ci"
	)
	parent := accSchedule("nightly", "nightly", `
  name     = "Nightly"
  schedule = "0 2 * * *"
  commands = ["dbt build"]
`)
	daily := func(slug, body string) string {
		return accSchedule("daily", slug, body)
	}
	first := `
  name               = "Daily"
  schedule           = "30 6 * * 1-5"
  timezone           = "Europe/London"
  commands           = ["dbt seed", "dbt build --select tag:daily"]
  git_branch         = "develop"
  owner_email        = "data-team@example.com"
  description        = "Builds the daily models."
  sla_seconds        = 3600
  trigger_on_webhook = true
  trigger_after = {
    schedule_slug = paradime_bolt_schedule.nightly.slug
    on            = ["passed", "failed"]
  }
`
	second := `
  name               = "Daily (renamed)"
  schedule           = "OFF"
  commands           = ["dbt build"]
  trigger_on_webhook = true
  suspended          = true
`
	list := `
data "paradime_bolt_schedules" "all" {
  workspace_uid = paradime_workspace.acc.id
  depends_on    = [paradime_bolt_schedule.daily, paradime_bolt_schedule.nightly]
}
`
	var secret string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily", first) + accTriggerURL("") + list,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schedule, "id", "daily"),
					resource.TestCheckResourceAttrPair(schedule, "environment", "paradime_workspace.acc", "default_bolt_environment"),
					resource.TestCheckResourceAttr(schedule, "timezone", "Europe/London"),
					resource.TestCheckResourceAttr(schedule, "commands.#", "2"),
					resource.TestCheckResourceAttr(schedule, "owner_email", "data-team@example.com"),
					resource.TestCheckResourceAttr(schedule, "sla_seconds", "3600"),
					resource.TestCheckResourceAttr(schedule, "suspended", "false"),
					resource.TestCheckResourceAttr(schedule, "trigger_on_merge", "false"),
					resource.TestCheckResourceAttrSet(schedule, "updated_at"),
					resource.TestCheckResourceAttr(url, "paused", "false"),
					resource.TestCheckResourceAttrSet(url, "url"),
					resource.TestCheckResourceAttrWith(url, "id", func(v string) error {
						if !regexp.MustCompile(`^whk_`).MatchString(v) {
							return fmt.Errorf("id = %q", v)
						}
						return nil
					}),
					resource.TestCheckResourceAttrWith(url, "secret", func(v string) error {
						if v == "" {
							return fmt.Errorf("no secret")
						}
						secret = v
						return nil
					}),
					resource.TestCheckResourceAttr("data.paradime_bolt_schedules.all", "schedules.#", "2"),
					resource.TestCheckResourceAttr("data.paradime_bolt_schedules.all", "schedules.0.slug", "daily"),
					resource.TestCheckResourceAttr("data.paradime_bolt_schedules.all", "schedules.1.slug", "nightly"),
				),
			},
			{
				// Change the schedule in place, pause the Trigger URL and rotate its secret.
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily", second) + accTriggerURL(`
  paused = true
  rotate_when_changed = {
    rotated = "1"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(schedule, plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction(url, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schedule, "name", "Daily (renamed)"),
					resource.TestCheckResourceAttr(schedule, "schedule", "OFF"),
					resource.TestCheckResourceAttr(schedule, "suspended", "true"),
					resource.TestCheckNoResourceAttr(schedule, "timezone"),
					resource.TestCheckNoResourceAttr(schedule, "sla_seconds"),
					resource.TestCheckResourceAttr(url, "paused", "true"),
					resource.TestCheckResourceAttrWith(url, "secret", func(v string) error {
						if v == "" || v == secret {
							return fmt.Errorf("the secret was not rotated")
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      schedule,
				ImportState:       true,
				ImportStateIdFunc: importID("%s/daily"),
				ImportStateVerify: true,
			},
			{
				ResourceName: url,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					ws := s.RootModule().Resources["paradime_workspace.acc"].Primary.ID
					return ws + "/daily/" + s.RootModule().Resources[url].Primary.ID, nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret", "rotate_when_changed"},
			},
			{
				// Resume the Trigger URL, and leave suspended out: the schedule stays paused.
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily", `
  name               = "Daily (renamed)"
  schedule           = "OFF"
  commands           = ["dbt build"]
  trigger_on_webhook = true
`) + accTriggerURL(`
  rotate_when_changed = {
    rotated = "1"
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schedule, "suspended", "true"),
					resource.TestCheckResourceAttr(url, "paused", "false"),
				),
			},
			{
				// A new slug is a new schedule, and so a new Trigger URL.
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily-v2", second) + accTriggerURL(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(schedule, plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction(url, plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr(schedule, "id", "daily-v2"),
			},
			{
				// Paradime never reuses a deleted schedule's slug.
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily-v2", second) + accTriggerURL("") +
					accSchedule("reused", "daily", `
  name     = "Reused"
  schedule = "OFF"
  commands = ["dbt build"]
`),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT: A deleted schedule had slug 'daily'.*never reuses the slug`),
			},
			{
				// A Trigger URL name is unique among the schedule's: the error says how to
				// import the one that has it.
				Config: accWorkspace(ws) + accBoltConnection + parent + daily("daily-v2", second) + accTriggerURL("") + `
resource "paradime_bolt_trigger_url" "twin" {
  workspace_uid = paradime_workspace.acc.id
  schedule_slug = paradime_bolt_schedule.daily.slug
  name          = "ci"
  depends_on    = [paradime_bolt_trigger_url.ci]
}
`,
				ExpectError: regexp.MustCompile(`(?s)CONFLICT: This schedule already has a Trigger URL with this\s+name.*terraform import`),
			},
		},
	})
}

// TestAccBoltScheduleErrors checks what Paradime refuses: dbt commands in a workspace with no
// warehouse connection, an environment the workspace doesn't have, and a schedule set up
// differently under a slug in use.
func TestAccBoltScheduleErrors(t *testing.T) {
	ws := accName("bolt-err")
	noConnection := `
resource "paradime_bolt_schedule" "test" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "test"
  name          = "Test"
  environment   = paradime_workspace.acc.default_bolt_environment
  schedule      = "OFF"
  commands      = ["dbt run"]
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config:      accWorkspace(ws) + noConnection,
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: This workspace has no data warehouse\s+connection`),
			},
			{
				Config: accWorkspace(ws) + accBoltConnection + accSchedule("test", "test", `
  name     = "Test"
  schedule = "OFF"
  commands = ["dbt run"]
`) + `
resource "paradime_bolt_schedule" "unknown_environment" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "unknown-environment"
  name          = "Unknown environment"
  environment   = "not-an-environment"
  schedule      = "OFF"
  commands      = ["dbt run"]
  depends_on    = [paradime_warehouse_connection.bolt]
}
`,
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED: .*Environment 'not-an-environment'`),
			},
			{
				Config: accWorkspace(ws) + accBoltConnection + accSchedule("test", "test", `
  name     = "Test"
  schedule = "OFF"
  commands = ["dbt run"]
`) + `
resource "paradime_bolt_schedule" "twin" {
  workspace_uid = paradime_workspace.acc.id
  slug          = "test"
  name          = "Twin"
  environment   = paradime_workspace.acc.default_bolt_environment
  schedule      = "OFF"
  commands      = ["dbt run"]
  depends_on    = [paradime_bolt_schedule.test]
}
`,
				ExpectError: regexp.MustCompile(`(?s)CONFLICT: A schedule with slug 'test' already exists with other\s+settings.*import it`),
			},
		},
	})
}
