package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func boltSchedule(name, body string) string {
	return `
resource "paradime_bolt_schedule" "` + name + `" {
  environment = "production"
` + body + `
}
`
}

func (f *fakeAPI) expectNoSchedules(t *testing.T) func(*terraform.State) error {
	return func(*terraform.State) error {
		f.do(func() {
			if n := len(f.bolt().schedules); n != 0 {
				t.Errorf("%d schedules left after destroy", n)
			}
		})
		return nil
	}
}

func (f *fakeAPI) storedSchedule(slug string, check func(s *fakeSchedule) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var err error
		f.do(func() {
			s := f.bolt().schedules[slug]
			if s == nil {
				err = fmt.Errorf("no schedule %q", slug)
				return
			}
			err = check(s)
		})
		return err
	}
}

func TestBoltScheduleLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "paradime_bolt_schedule.daily"
	parent := boltSchedule("nightly", `
  slug     = "parent"
  name     = "Nightly"
  schedule = "0 2 * * *"
  commands = ["dbt build"]
`)
	daily := func(slug, body string) string {
		return api.providerConfig() + parent + boltSchedule("daily", `
  slug = "`+slug+`"
`+body)
	}
	first := `
  name               = "Daily"
  schedule           = "0 6 * * *"
  timezone           = "Europe/London"
  commands           = ["dbt seed", "dbt build --select tag:daily"]
  git_branch         = "develop"
  owner_email        = "data@example.com"
  description        = "Builds the daily models."
  sla_seconds        = 3600
  trigger_on_webhook = true
  trigger_after = {
    schedule_slug = paradime_bolt_schedule.nightly.slug
    on            = ["passed"]
  }
`
	second := `
  name      = "Daily (renamed)"
  schedule  = "OFF"
  commands  = ["dbt build"]
  suspended = true
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSchedules(t),
		Steps: []resource.TestStep{
			{
				Config: daily("daily", first),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "daily"),
					resource.TestCheckResourceAttr(addr, "environment", "production"),
					resource.TestCheckResourceAttr(addr, "commands.#", "2"),
					resource.TestCheckResourceAttr(addr, "commands.1", "dbt build --select tag:daily"),
					resource.TestCheckResourceAttr(addr, "timezone", "Europe/London"),
					resource.TestCheckResourceAttr(addr, "sla_seconds", "3600"),
					resource.TestCheckResourceAttr(addr, "trigger_on_merge", "false"),
					resource.TestCheckResourceAttr(addr, "trigger_on_webhook", "true"),
					resource.TestCheckResourceAttr(addr, "suspended", "false"),
					resource.TestCheckResourceAttr(addr, "trigger_after.schedule_slug", "parent"),
					resource.TestCheckResourceAttrSet(addr, "updated_at"),
					api.storedSchedule("daily", func(s *fakeSchedule) error {
						trigger, _ := s.Settings["scheduleTrigger"].(map[string]any)
						if trigger["scheduleName"] != "parent" {
							return fmt.Errorf("scheduleTrigger = %v", s.Settings["scheduleTrigger"])
						}
						return nil
					}),
				),
			},
			{
				Config: daily("daily", second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "Daily (renamed)"),
					resource.TestCheckResourceAttr(addr, "schedule", "OFF"),
					resource.TestCheckResourceAttr(addr, "suspended", "true"),
					resource.TestCheckResourceAttr(addr, "trigger_on_webhook", "false"),
					resource.TestCheckNoResourceAttr(addr, "timezone"),
					resource.TestCheckNoResourceAttr(addr, "sla_seconds"),
					resource.TestCheckNoResourceAttr(addr, "trigger_after"),
					api.storedSchedule("daily", func(s *fakeSchedule) error {
						if s.Settings["scheduleTrigger"] != nil || s.Settings["timezone"] != nil || !s.Suspended {
							return fmt.Errorf("stored = %v, suspended %v", s.Settings, s.Suspended)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "daily",
				ImportStateVerify: true,
			},
			{
				PreConfig: func() {
					api.do(func() { api.bolt().schedules["daily"].Settings["name"] = "Changed in the UI" })
				},
				Config: daily("daily", second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "name", "Daily (renamed)"),
			},
			{
				PreConfig: func() {
					api.do(func() { api.bolt().schedules["daily"].Suspended = false })
				},
				Config: daily("daily", `
  name     = "Daily (renamed)"
  schedule = "OFF"
  commands = ["dbt build"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(addr, "suspended", "false"),
			},
			{
				Config: daily("daily-v2", second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "daily-v2"),
					func(*terraform.State) error {
						api.do(func() {
							if !api.bolt().deleted["daily"] {
								t.Error("the old schedule was not deleted")
							}
						})
						return nil
					},
				),
			},
		},
	})
}

func TestBoltScheduleMintedSlug(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "paradime_bolt_schedule.minted"
	config := func(name string) string {
		return api.providerConfig() + boltSchedule("minted", `
  name     = "`+name+`"
  schedule = "@daily"
  commands = ["dbt run"]
`)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSchedules(t),
		Steps: []resource.TestStep{
			{
				Config: config("Minted"),
				Check:  resource.TestCheckResourceAttr(addr, "slug", "minted-1"),
			},
			{
				Config: config("Minted (renamed)"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "slug", "minted-1"),
			},
		},
	})
}

// Paradime never reuses a deleted schedule's slug.
func TestBoltScheduleDeletedOutside(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	config := func(slug string) string {
		return api.providerConfig() + boltSchedule("main", `
  slug     = "`+slug+`"
  name     = "Main"
  schedule = "0 6 * * *"
  commands = ["dbt run"]
`)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSchedules(t),
		Steps: []resource.TestStep{
			{Config: config("main")},
			{
				PreConfig: func() {
					api.do(func() {
						delete(api.bolt().schedules, "main")
						api.bolt().deleted["main"] = true
					})
				},
				Config:      config("main"),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT: A deleted schedule had slug 'main'.*never reuses the slug of a deleted schedule`),
			},
			{Config: config("main-2")},
		},
	})
}

func TestBoltScheduleErrors(t *testing.T) {
	api := newFakeAPI(t)
	config := func(body string) string {
		return api.providerConfig() + boltSchedule("bad", body)
	}
	valid := `
  name     = "Bad"
  schedule = "0 6 * * *"
`
	planOnly := func(body, want string) resource.TestStep {
		return resource.TestStep{Config: config(body), PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			planOnly(valid+`  slug = "Bad_Slug"
  commands = ["dbt run"]`, `lowercase letters and digits`),
			planOnly(`  name = "Bad"
  schedule = "every day"
  commands = ["dbt run"]`, `five-field cron expression`),
			planOnly(valid+`  commands = []`, `at least 1`),
			planOnly(`  name = "Two\nlines"
  schedule = "OFF"
  commands = ["dbt run"]`, `must be one line`),
			planOnly(valid+`  commands = ["dbt run"]
  trigger_after = {
    schedule_slug = "nightly"
    on            = ["succeeded"]
  }`, `value must be one of`),
			planOnly(valid+`  commands = ["dbt run"]
  sla_seconds = 0`, `at least 1`),
			{
				Config:      config(valid + `  commands = ["dbt run"]`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED: This workspace has no data warehouse connection`),
			},
			{
				PreConfig:   api.addBoltConnection,
				Config:      config(valid + `  commands = ["dbt run"]` + "\n" + `  timezone = "Mars/Olympus"`),
				ExpectError: regexp.MustCompile(`Timezone 'Mars/Olympus' is not supported`),
			},
			{
				Config: api.providerConfig() + `
resource "paradime_bolt_schedule" "bad" {
  environment = "nope"
  name        = "Bad"
  schedule    = "OFF"
  commands    = ["dbt run"]
}
`,
				ExpectError: regexp.MustCompile(`Environment 'nope' does not match any Bolt\s+environment`),
			},
		},
	})
}

func TestBoltScheduleConflicts(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	api.do(func() {
		api.bolt().schedules["existing"] = &fakeSchedule{Slug: "existing", Settings: map[string]any{
			"name": "Existing", "schedule": "OFF", "environment": "production", "commands": []any{"dbt run"},
			"triggerOnMerge": false, "triggerOnWebhook": false,
		}}
		api.bolt().yaml["from-yaml"] = true
	})
	config := func(slug string) string {
		return api.providerConfig() + boltSchedule("main", `
  slug     = "`+slug+`"
  name     = "Mine"
  schedule = "0 6 * * *"
  commands = ["dbt run"]
`)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("existing"),
				ExpectError: regexp.MustCompile(`(?s)already exists with other settings.*terraform import <address> existing`),
			},
			{
				Config:      config("from-yaml"),
				ExpectError: regexp.MustCompile(`(?s)is defined in YAML.*paradime_schedules.yml.\s+Terraform manages only schedules`),
			},
			{
				Config:        config("from-yaml"),
				ResourceName:  "paradime_bolt_schedule.main",
				ImportState:   true,
				ImportStateId: "from-yaml",
				ExpectError:   regexp.MustCompile(`(?s)Schedules defined in the repository's\s+paradime_schedules.yml can't be imported`),
			},
			{
				Config: config("mine"),
			},
			{
				PreConfig: func() {
					api.do(func() {
						delete(api.bolt().schedules, "mine")
						api.bolt().yaml["mine"] = true
					})
				},
				Config:      config("mine"),
				ExpectError: regexp.MustCompile(`(?s)"mine" is a schedule defined in the repository's paradime_schedules.yml`),
			},
			{
				PreConfig: func() {
					api.do(func() {
						delete(api.bolt().yaml, "mine")
					})
				},
				Config: config("mine"),
			},
		},
	})
}

func TestBoltSchedulesDataSource(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "data.paradime_bolt_schedules.all"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + boltSchedule("b", `
  slug        = "b-schedule"
  name        = "B"
  schedule    = "0 6 * * *"
  commands    = ["dbt run", "dbt test"]
  sla_seconds = 600
`) + boltSchedule("a", `
  slug      = "a-schedule"
  name      = "A"
  schedule  = "OFF"
  commands  = ["dbt build"]
  suspended = true
`) + `
data "paradime_bolt_schedules" "all" {
  depends_on = [paradime_bolt_schedule.a, paradime_bolt_schedule.b]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "schedules.#", "2"),
				resource.TestCheckResourceAttr(addr, "schedules.0.slug", "a-schedule"),
				resource.TestCheckResourceAttr(addr, "schedules.0.suspended", "true"),
				resource.TestCheckResourceAttr(addr, "schedules.0.environment", "production"),
				resource.TestCheckResourceAttr(addr, "schedules.1.slug", "b-schedule"),
				resource.TestCheckResourceAttr(addr, "schedules.1.commands.1", "dbt test"),
				resource.TestCheckResourceAttr(addr, "schedules.1.sla_seconds", "600"),
				resource.TestCheckNoResourceAttr(addr, "schedules.1.timezone"),
			),
		}},
	})
}

func TestBoltScheduleNotifications(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "paradime_bolt_schedule.notify"
	config := func(body string) string {
		return api.providerConfig() + boltSchedule("notify", `
  slug     = "notify"
  name     = "Notify"
  schedule = "0 6 * * *"
  commands = ["dbt build"]
`+body)
	}
	all := `
  email_notifications = [{ address = "oncall@example.com", events = ["failed", "sla"] }]
  slack_notifications = [{ channel = "#data", events = ["failed"], template_slug = "short" }]
  teams_notifications = [
    { channel = "alerts", events = ["failed"] },
    { channel = "General", team = "Data", events = ["passed"] },
  ]
`
	stored := func(want map[string]int) resource.TestCheckFunc {
		return api.storedSchedule("notify", func(s *fakeSchedule) error {
			notifications, _ := s.Settings["notifications"].(map[string]any)
			for key, n := range want {
				if got := len(notifications[key].([]any)); got != n {
					return fmt.Errorf("%s has %d entries, want %d: %v", key, got, n, notifications)
				}
			}
			return nil
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSchedules(t),
		Steps: []resource.TestStep{
			{
				Config: config(all),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "email_notifications.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs(addr, "slack_notifications.*", map[string]string{
						"channel": "#data", "template_slug": "short", "events.#": "1",
					}),
					resource.TestCheckTypeSetElemNestedAttrs(addr, "teams_notifications.*", map[string]string{
						"channel": "General", "team": "Data",
					}),
					stored(map[string]int{"emailNotifications": 1, "slackNotifications": 1, "teamsNotifications": 2}),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "notify",
				ImportStateVerify: true,
			},
			{
				PreConfig: func() {
					api.do(func() {
						n := api.bolt().schedules["notify"].Settings["notifications"].(map[string]any)
						n["emailNotifications"] = append(n["emailNotifications"].([]any), map[string]any{
							"channel": "added@example.com", "events": []string{"failed"}, "templateSlug": nil, "team": nil,
						})
					})
				},
				Config: config(all),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: stored(map[string]int{"emailNotifications": 1}),
			},
			{
				Config: config(`
  slack_notifications = [{ channel = "#data", events = ["passed", "failed"] }]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "email_notifications.#", "0"),
					resource.TestCheckResourceAttr(addr, "teams_notifications.#", "0"),
					resource.TestCheckResourceAttr(addr, "slack_notifications.0.events.#", "2"),
					stored(map[string]int{"emailNotifications": 0, "slackNotifications": 1, "teamsNotifications": 0}),
				),
			},
			{
				Config:      config(`  email_notifications = [{ address = "oncall@example.com", events = ["succeeded"] }]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
			{
				Config:      config(`  slack_notifications = [{ channel = "#data", events = [] }]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`at least 1`),
			},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: stored(map[string]int{"emailNotifications": 0, "slackNotifications": 0, "teamsNotifications": 0}),
			},
		},
	})
}
