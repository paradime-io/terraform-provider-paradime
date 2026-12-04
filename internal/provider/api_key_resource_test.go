package provider

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// inDays is a time some days from now, in whole seconds, written with a +02:00 offset as a
// user might.
func inDays(days int) string {
	return time.Now().Add(time.Duration(days) * 24 * time.Hour).Truncate(time.Second).In(time.FixedZone("CEST", 2*3600)).Format(time.RFC3339)
}

func (f *fakeAPI) companyKey(id string) *fakeAPIKey {
	var key *fakeAPIKey
	f.do(func() {
		if k := f.keys().company[id]; k != nil {
			copied := *k
			key = &copied
		}
	})
	return key
}

func (f *fakeAPI) workspaceKey(id string) *fakeAPIKey {
	var key *fakeAPIKey
	f.do(func() {
		if k := f.keys().workspace[id]; k != nil {
			copied := *k
			key = &copied
		}
	})
	return key
}

func companyKeyConfig(api *fakeAPI, name, settings string) string {
	return api.providerConfig() + fmt.Sprintf(`
resource "paradime_company_api_key" "test" {
  name = %q
  %s
}
`, name, settings)
}

func TestCompanyAPIKey(t *testing.T) {
	api := newFakeAPI(t)
	expires := inDays(3)
	settings := func(groups, workspaces string) string {
		return fmt.Sprintf(`
  capability_groups = %s
  workspace_uids    = %s
  expires_at        = %q
`, groups, workspaces, expires)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			var active []string
			api.do(func() {
				for id, k := range api.keys().company {
					if k.RevokedAt == nil {
						active = append(active, id)
					}
				}
			})
			if len(active) > 0 {
				return fmt.Errorf("keys not revoked: %v", active)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: companyKeyConfig(api, "ci", settings(`["VIEW_USAGE", "MANAGE_USERS_ADMIN"]`, `["ws-1"]`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "1"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "token", "prdm_cmp_fake-secret-1"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "expires_at", expires),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "capabilities.#", "3"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "capabilities.0", "usage:read"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "created_at", "2026-12-04T10:00:00Z"),
					func(*terraform.State) error {
						key := api.companyKey("1")
						if key == nil || len(key.Groups) != 2 || fmt.Sprint(key.Workspaces) != "[ws-1]" || key.ExpiresAt == nil {
							return fmt.Errorf("key = %+v", key)
						}
						if want, _ := time.Parse(time.RFC3339, expires); !key.ExpiresAt.Equal(want) {
							return fmt.Errorf("expires at %s, want %s", key.ExpiresAt, want)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "paradime_company_api_key.test",
				ImportState:             true,
				ImportStateId:           "1",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"token", "capability_groups", "expires_at"},
			},
			{
				// Another workspace replaces the key: the old one is revoked.
				PreConfig: func() { api.addWorkspace("ws-2") },
				Config:    companyKeyConfig(api, "ci", settings(`["VIEW_USAGE", "MANAGE_USERS_ADMIN"]`, `["ws-1", "ws-2"]`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "2"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "token", "prdm_cmp_fake-secret-2"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "workspace_uids.#", "2"),
					func(*terraform.State) error {
						if k := api.companyKey("1"); k.RevokedAt == nil {
							return fmt.Errorf("key 1 not revoked")
						}
						return nil
					},
				),
			},
			{
				// Other groups replace it too.
				Config: companyKeyConfig(api, "ci", settings(`["VIEW_USAGE"]`, `["ws-1", "ws-2"]`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_company_api_key.test", "capabilities.#", "1"),
			},
			{
				// A key revoked outside Terraform is created again.
				PreConfig: func() { api.do(func() { api.keys().company["3"].RevokedAt = ptr(time.Now()) }) },
				Config:    companyKeyConfig(api, "ci", settings(`["VIEW_USAGE"]`, `["ws-1", "ws-2"]`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "4"),
			},
			{
				// A workspace the key reached was deleted: the key is replaced.
				PreConfig: func() { api.do(func() { api.workspaces["ws-2"].Deleted = true }) },
				Config:    companyKeyConfig(api, "ci", settings(`["VIEW_USAGE"]`, `["ws-1"]`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "5"),
			},
		},
	})
}

func TestCompanyAPIKeyImported(t *testing.T) {
	api := newFakeAPI(t)
	expires := inDays(2)
	utc, _ := time.Parse(time.RFC3339, expires)
	api.do(func() {
		_, _, _ = api.createKey(map[string]any{
			"name": "existing", "capabilityGroups": []any{"VIEW_USAGE"}, "workspaceUids": []any{"ws-1"},
			"expiresAt": utc.UTC().Format(time.RFC3339),
		}, "")
	})
	config := api.providerConfig() + fmt.Sprintf(`
import {
  to = paradime_company_api_key.test
  id = "1"
}

resource "paradime_company_api_key" "test" {
  name              = "existing"
  capability_groups = ["VIEW_USAGE"]
  workspace_uids    = ["ws-1"]
  expires_at        = %q
}
`, expires)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Paradime doesn't report a key's groups: an imported key takes the configured
				// ones, without being replaced; it has no token. Its expiry, read in UTC, is the
				// configured time written another way: it stays.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "1"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "capability_groups.#", "1"),
					resource.TestCheckNoResourceAttr("paradime_company_api_key.test", "token"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "expires_at", expires),
				),
			},
			{
				// Then a change of groups replaces it.
				Config: api.providerConfig() + `
resource "paradime_company_api_key" "test" {
  name              = "existing"
  capability_groups = ["VIEW_USAGE", "VIEW_USERS_ADMIN"]
  workspace_uids    = ["ws-1"]
  expires_at        = "` + expires + `"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.TestCheckResourceAttrSet("paradime_company_api_key.test", "token"),
			},
		},
	})
	if n := api.requests["adminCreateCompanyApiKey"]; n != 1 {
		t.Errorf("createCompanyApiKey called %d times, want 1", n)
	}
}

func TestCompanyAPIKeyRefused(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		_, _, _ = api.createKey(map[string]any{"name": "taken", "capabilityGroups": []any{"VIEW_USAGE"}, "workspaceUids": []any{"ws-1"}}, "")
	})
	for _, c := range []struct{ name, settings, err string }{
		// A key gets no more than the calling key.
		{"lacking", `capability_groups = ["VIEW_AUDIT_LOGS"]
  workspace_uids = ["ws-1"]`, `(?s)MISSING_CAPABILITY: This API key does not hold the\s+'view_audit_logs'`},
		{"unreachable", `capability_groups = ["VIEW_USAGE"]
  workspace_uids = ["ws-9"]`, `(?s)MISSING_CAPABILITY: This API key cannot reach workspace\s+'ws-9'`},
		{"past", `capability_groups = ["VIEW_USAGE"]
  workspace_uids = ["ws-1"]
  expires_at = "2020-01-01T00:00:00Z"`, "VALIDATION_FAILED: `expiresAt` must be in the future"},
		{"taken", `capability_groups = ["VIEW_USAGE"]
  workspace_uids = ["ws-1"]`, `(?s)CONFLICT: An active company API key already has this name.*terraform import <address> 1`},
		// Refused before any request.
		{"bad-group", `capability_groups = ["ADMIN"]
  workspace_uids = ["ws-1"]`, `value must be one of`},
		{"no-group", `capability_groups = []
  workspace_uids = ["ws-1"]`, `set must contain at least 1 elements`},
		{"bad-time", `capability_groups = ["VIEW_USAGE"]
  workspace_uids = ["ws-1"]
  expires_at = "2027-01-01"`, `must be an RFC 3339 time`},
	} {
		t.Run(c.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps:                    []resource.TestStep{{Config: companyKeyConfig(api, c.name, c.settings), ExpectError: regexp.MustCompile(c.err)}},
			})
		})
	}
}

func TestCompanyAPIKeyExpiry(t *testing.T) {
	api := newFakeAPI(t)
	limit := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	api.do(func() { api.keys().callerExpiry = &limit })
	config := func(expires string) string {
		return companyKeyConfig(api, "short", `
  capability_groups = ["VIEW_USAGE"]
  workspace_uids    = ["ws-1"]
  `+expires)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// The calling key expires: a key it creates must expire no later.
				Config:      config(""),
				ExpectError: regexp.MustCompile(`(?s)This API key expires at .*must expire no\s+later`),
			},
			{
				Config:      config(fmt.Sprintf("expires_at = %q", inDays(3))),
				ExpectError: regexp.MustCompile(`must expire no\s+later`),
			},
			{
				Config: config(fmt.Sprintf("expires_at = %q", limit.Format(time.RFC3339))),
				Check:  resource.TestCheckResourceAttr("paradime_company_api_key.test", "expires_at", limit.Format(time.RFC3339)),
			},
			{
				// Once it expires, the key is planned to be created again.
				PreConfig: func() { api.do(func() { api.keys().company["1"].ExpiresAt = ptr(time.Now().Add(-time.Minute)) }) },
				Config:    config(fmt.Sprintf("expires_at = %q", limit.Format(time.RFC3339))),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_company_api_key.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_company_api_key.test", "id", "2"),
			},
		},
	})
}

func workspaceKeyConfig(api *fakeAPI, body string) string {
	return api.providerConfig() + `
resource "paradime_workspace" "new" {
  name = "Keys"
}

resource "paradime_workspace_api_key" "test" {
  workspace_uid = paradime_workspace.new.id
` + body + `
}
`
}

func TestWorkspaceAPIKey(t *testing.T) {
	api := newFakeAPI(t)
	expires := inDays(5)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			api.do(func() {
				for id, k := range api.keys().workspace {
					if k.ExpiresAt == nil || k.ExpiresAt.After(time.Now()) {
						t.Errorf("key %s not revoked", id)
					}
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: workspaceKeyConfig(api, fmt.Sprintf(`
  name              = "dbt-ci"
  capability_groups = ["MANAGE_USERS_ADMIN"]
  expires_at        = %q
`, expires)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "id", "1"),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "token", "prdm_wsp_fake-secret-1"),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "expires_at", expires),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "capabilities.#", "2"),
					func(*terraform.State) error {
						if k := api.workspaceKey("1"); k == nil || k.Workspace != "ws-new-1" {
							return fmt.Errorf("key = %+v", k)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "paradime_workspace_api_key.test",
				ImportState:             true,
				ImportStateId:           "ws-new-1/1",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"token", "capability_groups", "expires_at"},
			},
			{
				// A new name replaces the key.
				Config: workspaceKeyConfig(api, fmt.Sprintf(`
  name              = "dbt-ci-2"
  capability_groups = ["MANAGE_USERS_ADMIN"]
  expires_at        = %q
`, expires)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_workspace_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "id", "2"),
					func(*terraform.State) error {
						if k := api.workspaceKey("1"); k.ExpiresAt.After(time.Now()) {
							return fmt.Errorf("key 1 not revoked")
						}
						return nil
					},
				),
			},
			{
				// Paradime refuses a second working key with the same name, and the error
				// says how to import it.
				Config: workspaceKeyConfig(api, fmt.Sprintf(`
  name              = "dbt-ci-2"
  capability_groups = ["MANAGE_USERS_ADMIN"]
  expires_at        = %q
`, expires)) + `
resource "paradime_workspace_api_key" "twin" {
  workspace_uid     = paradime_workspace.new.id
  name              = "dbt-ci-2"
  capability_groups = ["VIEW_USAGE"]
  depends_on        = [paradime_workspace_api_key.test]
}
`,
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*terraform import <address> ws-new-1/2`),
			},
		},
	})
}

func TestWorkspaceAPIKeyRefused(t *testing.T) {
	api := newFakeAPI(t)
	for _, c := range []struct{ name, body, err string }{
		{"company-only", `capability_groups = ["MANAGE_WORKSPACES"]`, `value must be one of`},
		{"lacking", `capability_groups = ["VIEW_AUDIT_LOGS"]`, `(?s)MISSING_CAPABILITY: This API key does not hold`},
		{"blank-name", `name = " "
  capability_groups = ["VIEW_USAGE"]`, `must not be blank`},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := c.body
			if c.name != "blank-name" {
				body = `name = "` + c.name + `"
  ` + body
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps: []resource.TestStep{{
					Config:      api.providerConfig() + "resource \"paradime_workspace_api_key\" \"test\" {\n  " + body + "\n}\n",
					ExpectError: regexp.MustCompile(c.err),
				}},
			})
		})
	}
}

func TestWorkspaceAPIKeyWorkspaceDeleted(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	config := api.providerConfig() + `
resource "paradime_workspace_api_key" "test" {
  workspace_uid     = "ws-2"
  name              = "doomed"
  capability_groups = ["VIEW_USAGE"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// The workspace and its keys go outside Terraform: the key leaves the state,
				// and creating it again fails.
				PreConfig: func() { api.do(func() { api.workspaces["ws-2"].Deleted = true }) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_workspace_api_key.test", plancheck.ResourceActionCreate)},
				},
				ExpectError: regexp.MustCompile(`MISSING_CAPABILITY`),
			},
		},
	})
}
