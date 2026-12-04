package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const triggerURLSchedule = `
resource "paradime_bolt_schedule" "main" {
  slug               = "main"
  name               = "Main"
  environment        = "production"
  schedule           = "OFF"
  commands           = ["dbt build"]
  trigger_on_webhook = true
}
`

func triggerURL(name, body string) string {
	return `
resource "paradime_bolt_trigger_url" "` + name + `" {
  schedule_slug = paradime_bolt_schedule.main.slug
` + body + `
}
`
}

// storedTriggerURL checks the fake's Trigger URL with the id the state holds for addr.
func (f *fakeAPI) storedTriggerURL(addr string, check func(u *fakeTriggerURL) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs := s.RootModule().Resources[addr]
		if rs == nil {
			return fmt.Errorf("no %s in the state", addr)
		}
		var err error
		f.do(func() {
			u := f.bolt().urls[rs.Primary.ID]
			if u == nil {
				err = fmt.Errorf("no Trigger URL %q", rs.Primary.ID)
				return
			}
			err = check(u)
		})
		return err
	}
}

func TestBoltTriggerURLLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "paradime_bolt_trigger_url.ci"
	config := func(body string) string {
		return api.providerConfig() + triggerURLSchedule + triggerURL("ci", body)
	}
	var firstID, firstURL string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			api.do(func() {
				if n := len(api.bolt().urls); n != 0 {
					t.Errorf("%d Trigger URLs left after destroy", n)
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`  name = "ci"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error { firstID = v; return nil }),
					resource.TestCheckResourceAttrWith(addr, "url", func(v string) error { firstURL = v; return nil }),
					resource.TestCheckResourceAttr(addr, "paused", "false"),
					resource.TestCheckResourceAttr(addr, "schedule_slug", "main"),
					resource.TestCheckResourceAttrWith(addr, "secret", func(v string) error {
						if v != "secret-"+firstID+"-1" {
							return fmt.Errorf("secret = %q", v)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(addr, "secret_updated_at", "2026-12-04T11:00:01Z"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
				),
			},
			{
				// Pause it in place.
				Config: config(`
  name   = "ci"
  paused = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "paused", "true"),
					api.storedTriggerURL(addr, func(u *fakeTriggerURL) error {
						if u.Enabled {
							return fmt.Errorf("the Trigger URL is not paused")
						}
						return nil
					}),
				),
			},
			{
				// Rotate the secret: the URL stays.
				Config: config(`
  name   = "ci"
  paused = true
  rotate_when_changed = {
    rotated = "2026-12-04"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("secret")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v != firstID {
							return fmt.Errorf("id = %q, want %q", v, firstID)
						}
						return nil
					}),
					resource.TestCheckResourceAttrWith(addr, "url", func(v string) error {
						if v != firstURL {
							return fmt.Errorf("url = %q, want %q", v, firstURL)
						}
						return nil
					}),
					resource.TestCheckResourceAttrWith(addr, "secret", func(v string) error {
						if v != "secret-"+firstID+"-2" {
							return fmt.Errorf("secret = %q", v)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(addr, "secret_updated_at", "2026-12-04T11:00:02Z"),
					resource.TestCheckResourceAttr(addr, "paused", "true"),
				),
			},
			{
				// Paradime never shows the secret again: an import has none.
				ResourceName: addr,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return "main/" + s.RootModule().Resources[addr].Primary.ID, nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret", "rotate_when_changed"},
			},
			{
				// Resumed outside Terraform: Terraform pauses it again.
				PreConfig: func() {
					api.do(func() { api.bolt().urls[firstID].Enabled = true })
				},
				Config: config(`
  name   = "ci"
  paused = true
  rotate_when_changed = {
    rotated = "2026-12-04"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(addr, "paused", "true"),
			},
			{
				// Paradime can't rename a Trigger URL: a new name is a new URL and secret.
				Config: config(`  name = "deploys"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "deploys"),
					resource.TestCheckResourceAttr(addr, "paused", "false"),
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v == firstID {
							return fmt.Errorf("id unchanged")
						}
						return nil
					}),
				),
			},
			{
				// Deleted outside Terraform: Terraform creates it again.
				PreConfig: func() {
					api.do(func() {
						for id := range api.bolt().urls {
							delete(api.bolt().urls, id)
						}
					})
				},
				Config: config(`  name = "deploys"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttrSet(addr, "secret"),
			},
		},
	})
}

// A Trigger URL created paused is paused right after its create.
func TestBoltTriggerURLCreatedPaused(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	const addr = "paradime_bolt_trigger_url.paused"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + triggerURLSchedule + triggerURL("paused", `
  name   = "paused"
  paused = true
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "paused", "true"),
				resource.TestCheckResourceAttrSet(addr, "secret"),
				api.storedTriggerURL(addr, func(u *fakeTriggerURL) error {
					if u.Enabled {
						return fmt.Errorf("the Trigger URL is not paused")
					}
					return nil
				}),
			),
		}},
	})
}

// A Trigger URL can start a schedule defined in YAML, which Terraform doesn't manage.
func TestBoltTriggerURLForYAMLSchedule(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "paradime_bolt_trigger_url" "yaml" {
  schedule_slug = "hourly"
  name          = "ci"
}
`,
			Check: resource.TestCheckResourceAttrSet("paradime_bolt_trigger_url.yaml", "secret"),
		}},
	})
}

func TestBoltTriggerURLErrors(t *testing.T) {
	api := newFakeAPI(t)
	api.addBoltConnection()
	api.do(func() {
		api.bolt().schedules["main"] = &fakeSchedule{Slug: "main", Settings: map[string]any{
			"name": "Main", "schedule": "OFF", "environment": "production", "commands": []any{"dbt build"},
			"triggerOnMerge": false, "triggerOnWebhook": true,
		}}
		api.bolt().urls["whk_99"] = &fakeTriggerURL{PublicID: "whk_99", Name: "ci", ScheduleSlug: "main", Enabled: true, Order: 99, SecretVersion: 1, Secret: "s"}
	})
	config := func(slug, name string) string {
		return api.providerConfig() + `
resource "paradime_bolt_trigger_url" "bad" {
  schedule_slug = "` + slug + `"
  name          = "` + name + `"
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("main", " ci"), PlanOnly: true, ExpectError: regexp.MustCompile(`must not be blank, or start or end with whitespace`)},
			{Config: config("main", "ci"), ExpectError: regexp.MustCompile(`(?s)CONFLICT: This schedule already has a Trigger URL with this name.*terraform import <address>\s+main/whk_99`)},
			{Config: config("nope", "ci"), ExpectError: regexp.MustCompile(`NOT_FOUND: No schedule with slug 'nope'`)},
			{
				Config:        config("main", "ci"),
				ResourceName:  "paradime_bolt_trigger_url.bad",
				ImportState:   true,
				ImportStateId: "main/whk_1",
				ExpectError:   regexp.MustCompile(`The schedule "main" has no Trigger URL with the public id "whk_1"`),
			},
			{
				Config:        config("main", "ci"),
				ResourceName:  "paradime_bolt_trigger_url.bad",
				ImportState:   true,
				ImportStateId: "whk_1",
				ExpectError:   regexp.MustCompile(`Expected <schedule_slug>/<public_id>`),
			},
		},
	})
}
