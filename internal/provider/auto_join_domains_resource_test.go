package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func (f *fakeAPI) domains(ws string) string {
	var domains string
	f.do(func() { domains = strings.Join(f.usersOf(f.workspaces[ws]).domains, ",") })
	return domains
}

func TestAutoJoinDomains(t *testing.T) {
	api := newFakeAPI(t)
	config := func(settings string) string {
		return api.providerConfig() + `
resource "paradime_auto_join_domains" "test" {
  ` + settings + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if d := api.domains("ws-1"); d != "" {
				return fmt.Errorf("domains left: %s", d)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`domains = ["example.com", "example.org"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_auto_join_domains.test", "id", "ws-1"),
					resource.TestCheckResourceAttr("paradime_auto_join_domains.test", "domains.#", "2"),
					resource.TestCheckNoResourceAttr("paradime_auto_join_domains.test", "workspace_uid"),
					func(*terraform.State) error {
						if d := api.domains("ws-1"); d != "example.com,example.org" {
							return fmt.Errorf("domains = %s", d)
						}
						return nil
					},
				),
			},
			{
				// Naming the workspace it already manages changes nothing in Paradime.
				Config: config(`
  workspace_uid = "ws-1"
  domains       = ["example.org", "sub.example.net"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_auto_join_domains.test", plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if d := api.domains("ws-1"); d != "example.org,sub.example.net" {
						return fmt.Errorf("domains = %s", d)
					}
					return nil
				},
			},
			{
				ResourceName:      "paradime_auto_join_domains.test",
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
			{
				// Domains changed outside Terraform are set back.
				PreConfig: func() { api.do(func() { api.usersOf(api.workspaces["ws-1"]).domains = []string{"example.com"} }) },
				Config: config(`
  workspace_uid = "ws-1"
  domains       = ["example.org", "sub.example.net"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_auto_join_domains.test", plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if d := api.domains("ws-1"); d != "example.org,sub.example.net" {
						return fmt.Errorf("domains = %s", d)
					}
					return nil
				},
			},
			{
				// An empty set turns auto-join off, and keeps the resource.
				Config: config(`domains = []`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_auto_join_domains.test", "domains.#", "0"),
					func(*terraform.State) error {
						if d := api.domains("ws-1"); d != "" {
							return fmt.Errorf("domains = %s", d)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAutoJoinDomainsWorkspaces(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	config := func(ws string) string {
		return api.providerConfig() + fmt.Sprintf(`
resource "paradime_auto_join_domains" "test" {
  workspace_uid = %q
  domains       = ["example.com"]
}
`, ws)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("ws-2"),
				Check:  resource.TestCheckResourceAttr("paradime_auto_join_domains.test", "id", "ws-2"),
			},
			{
				ResourceName:      "paradime_auto_join_domains.test",
				ImportState:       true,
				ImportStateId:     "ws-2",
				ImportStateVerify: true,
			},
			{
				// Another workspace: the old one's domains are removed, the new one's set.
				Config: config("ws-1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_auto_join_domains.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					if a, b := api.domains("ws-1"), api.domains("ws-2"); a != "example.com" || b != "" {
						return fmt.Errorf("ws-1 %q, ws-2 %q", a, b)
					}
					return nil
				},
			},
			{
				// The workspace is deleted outside Terraform: the domains go with it.
				PreConfig: func() { api.do(func() { api.workspaces["ws-1"].Deleted = true }) },
				Config:    config("ws-1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_auto_join_domains.test", plancheck.ResourceActionCreate)},
				},
				ExpectError: regexp.MustCompile(`MISSING_CAPABILITY`),
			},
			{
				PreConfig: func() { api.do(func() { api.workspaces["ws-1"].Deleted = false }) },
				Config:    config("ws-1"),
			},
		},
	})
}

func TestAutoJoinDomainsValidation(t *testing.T) {
	api := newFakeAPI(t)
	for _, domain := range []string{"Example.com", "localhost", " example.com"} {
		t.Run(domain, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps: []resource.TestStep{{
					Config: api.providerConfig() + fmt.Sprintf(`
resource "paradime_auto_join_domains" "test" {
  domains = [%q]
}
`, domain),
					ExpectError: regexp.MustCompile(`must\s+be\s+a\s+domain\s+such\s+as\s+example.com`),
				}},
			})
		})
	}
	if len(api.requests) != 0 {
		t.Errorf("requests sent: %v", api.requests)
	}
}

// TestAutoJoinDomainRule checks the provider's domain rule against the fake's, which follows
// the backend's normalise_domain.
func TestAutoJoinDomainRule(t *testing.T) {
	for _, domain := range []string{
		"example.com", "a.b.c.example.co.uk", "xn--bcher-kva.example", "1password.com", "example.c0m", "a-b.io",
		"example.123", "localhost", "-a.com", "a-.com", "a..com", ".com", "com.", "a.-", strings.Repeat("a", 63) + ".com",
		strings.Repeat("a", 64) + ".com", "example.-com", "example.c-",
	} {
		_, apiOK := fakeNormaliseDomain(domain)
		ok := validDomain(domain)
		if ok != apiOK {
			t.Errorf("%q: provider takes it %v, Paradime %v", domain, ok, apiOK)
		}
	}
}
