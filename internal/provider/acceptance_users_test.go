package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The acceptance tests of users, auto-join domains and API keys. They need, besides the
// capabilities acceptance_test.go names, the User access admin and API keys admin
// capabilities.
//
// Invitations go to tf-acc-...@example.com: Paradime sends the email, which no one receives.
// No one accepts them, so the tests can't make a member: changing a member's role and
// deactivating them are tested against the fake only.

// accEmail returns an address no other run uses, at example.com.
func accEmail(name string) string {
	return accName(name) + "@example.com"
}

// accExpiry is a key expiry a week away, in whole hours: earlier than the expiry of the key
// the tests use, which a new key must not outlive.
func accExpiry() string {
	return time.Now().Add(7 * 24 * time.Hour).UTC().Truncate(time.Hour).Format(time.RFC3339)
}

func TestAccUser(t *testing.T) {
	ws, email := accName("user"), accEmail("user")
	config := func(role, extra string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_user" "test" {
  workspace_uid = paradime_workspace.acc.id
  email         = %q
  account_type  = %q
}

data "paradime_users" "invited" {
  workspace_uid = paradime_workspace.acc.id
  statuses      = ["INVITED"]
  depends_on    = [paradime_user.test]
}
`, email, role) + extra
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config("DEVELOPER", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "id", email),
					resource.TestCheckResourceAttr("paradime_user.test", "status", "INVITED"),
					resource.TestCheckResourceAttr("paradime_user.test", "invite_status", "PENDING"),
					resource.TestCheckResourceAttr("paradime_user.test", "account_type", "DEVELOPER"),
					resource.TestCheckNoResourceAttr("paradime_user.test", "uid"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.0.email", email),
					resource.TestCheckResourceAttrSet("data.paradime_users.invited", "users.0.invited_at"),
				),
			},
			{
				ResourceName:      "paradime_user.test",
				ImportState:       true,
				ImportStateIdFunc: importID("%s/" + email),
				ImportStateVerify: true,
			},
			{
				// Paradime can't change a pending invitation: the plan fails.
				Config:      config("ADMIN", ""),
				ExpectError: regexp.MustCompile(`Can't change a pending invitation's role`),
			},
			{
				// A second invitation to the email is refused before Paradime is asked.
				Config: config("DEVELOPER", fmt.Sprintf(`
resource "paradime_user" "twin" {
  workspace_uid = paradime_workspace.acc.id
  email         = %q
  account_type  = "BUSINESS"
  depends_on    = [paradime_user.test]
}
`, email)),
				ExpectError: regexp.MustCompile(`(?s)already has a pending invitation.*terraform import`),
			},
		},
	})
}

func TestAccAutoJoinDomains(t *testing.T) {
	ws := accName("ajd")
	config := func(domains string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_auto_join_domains" "test" {
  workspace_uid = paradime_workspace.acc.id
  domains       = %s
}
`, domains)
	}
	domainsOf := func(s *terraform.State) (string, error) {
		uid := s.RootModule().Resources["paradime_workspace.acc"].Primary.ID
		d, err := accClient(t).GetAutoJoinDomains(context.Background(), uid)
		if err != nil {
			return "", err
		}
		return strings.Join(d.Domains, ","), nil
	}
	expectDomains := func(want string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			got, err := domainsOf(s)
			if err == nil && got != want {
				err = fmt.Errorf("Paradime has %q, want %q", got, want)
			}
			return err
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: config(`["example.com", "example.org"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("paradime_auto_join_domains.test", "id", "paradime_workspace.acc", "id"),
					resource.TestCheckResourceAttr("paradime_auto_join_domains.test", "domains.#", "2"),
					expectDomains("example.com,example.org"),
				),
			},
			{
				Config: config(`["sub.example.net"]`),
				Check:  expectDomains("sub.example.net"),
			},
			{
				ResourceName:      "paradime_auto_join_domains.test",
				ImportState:       true,
				ImportStateIdFunc: importID("%s"),
				ImportStateVerify: true,
			},
			{
				// The provider refuses what Paradime would: here, a host without a domain.
				Config:      config(`["localhost"]`),
				ExpectError: regexp.MustCompile(`must\s+be\s+a\s+domain`),
			},
			{
				// Destroying the resource turns auto-join off.
				Config: accWorkspace(ws),
				Check:  expectDomains(""),
			},
		},
	})
}

// checkKeysRevoked checks, after destroy, that the test's API keys no longer work.
func checkKeysRevoked(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c := accClient(t)
		for name, rs := range s.RootModule().Resources {
			switch rs.Type {
			case "paradime_company_api_key":
				key, err := c.GetCompanyAPIKey(context.Background(), rs.Primary.ID)
				if err != nil || key != nil {
					return fmt.Errorf("%s still works after destroy (%v)", name, err)
				}
			case "paradime_workspace_api_key":
				// Its workspace is deleted too: the key goes with it, or was revoked first.
				key, err := c.GetAPIKey(context.Background(), rs.Primary.Attributes["workspace_uid"], rs.Primary.ID)
				if key != nil {
					return fmt.Errorf("%s still works after destroy (%v)", name, err)
				}
			}
		}
		return checkWorkspacesDeleted(t)(s)
	}
}

func TestAccCompanyAPIKey(t *testing.T) {
	ws, name, expires := accName("ckey"), accName("ckey"), accExpiry()
	config := func(extra string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_company_api_key" "test" {
  name              = %q
  capability_groups = ["VIEW_USAGE", "VIEW_USERS_ADMIN"]
  workspace_uids    = [paradime_workspace.acc.id]
  expires_at        = %q
}
`, name, expires) + extra
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkKeysRevoked(t),
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("paradime_company_api_key.test", "id"),
					resource.TestCheckResourceAttrSet("paradime_company_api_key.test", "token"),
					resource.TestCheckResourceAttr("paradime_company_api_key.test", "expires_at", expires),
					resource.TestCheckTypeSetElemAttr("paradime_company_api_key.test", "capabilities.*", "usage:read"),
					resource.TestCheckTypeSetElemAttr("paradime_company_api_key.test", "capabilities.*", "users:admin:read"),
					resource.TestCheckResourceAttrPair("paradime_company_api_key.test", "workspace_uids.0", "paradime_workspace.acc", "id"),
					resource.TestCheckResourceAttrSet("paradime_company_api_key.test", "created_at"),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources["paradime_company_api_key.test"]
						if !strings.HasPrefix(rs.Primary.Attributes["token"], "prdm_cmp_") {
							return fmt.Errorf("the token is not a company token")
						}
						key, err := accClient(t).GetCompanyAPIKey(context.Background(), rs.Primary.ID)
						if err == nil && (key == nil || key.Name == nil || *key.Name != name) {
							err = fmt.Errorf("Paradime has no key %s named %s", rs.Primary.ID, name)
						}
						return err
					},
				),
			},
			{
				ResourceName:            "paradime_company_api_key.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"token", "capability_groups"},
			},
			{
				// A key gets no more than the calling key: not a workspace it can't reach.
				Config: config(fmt.Sprintf(`
resource "paradime_company_api_key" "refused" {
  name              = %q
  capability_groups = ["VIEW_USAGE"]
  workspace_uids    = ["tf-acc-no-such-workspace"]
  expires_at        = %q
}
`, name+"-refused", expires)),
				ExpectError: regexp.MustCompile(`(?s)MISSING_CAPABILITY.*cannot\s+reach\s+workspace`),
			},
			{
				// Nor a later expiry than the calling key's, nor none when it expires; and an
				// expiry in the past is refused anyway.
				Config: config(fmt.Sprintf(`
resource "paradime_company_api_key" "refused" {
  name              = %q
  capability_groups = ["VIEW_USAGE"]
  workspace_uids    = [paradime_workspace.acc.id]
  expires_at        = "2020-01-01T00:00:00Z"
}
`, name+"-refused")),
				ExpectError: regexp.MustCompile("VALIDATION_FAILED.*`expiresAt` must be in the future"),
			},
			{
				// Names are unique among working keys: the error names the key to import.
				Config: config(fmt.Sprintf(`
resource "paradime_company_api_key" "twin" {
  name              = %q
  capability_groups = ["VIEW_USAGE"]
  workspace_uids    = [paradime_workspace.acc.id]
  expires_at        = %q
  depends_on        = [paradime_company_api_key.test]
}
`, name, expires)),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*terraform import <address> [0-9]+`),
			},
		},
	})
}

func TestAccWorkspaceAPIKey(t *testing.T) {
	ws, expires := accName("wkey"), accExpiry()
	config := func(name string) string {
		return accWorkspace(ws) + fmt.Sprintf(`
resource "paradime_workspace_api_key" "test" {
  workspace_uid     = paradime_workspace.acc.id
  name              = %q
  capability_groups = ["VIEW_USERS_ADMIN"]
  expires_at        = %q
}
`, name, expires)
	}
	var firstID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkKeysRevoked(t),
		Steps: []resource.TestStep{
			{
				Config: config("dbt-ci"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("paradime_workspace_api_key.test", "token"),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "capabilities.#", "1"),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "capabilities.0", "users:admin:read"),
					resource.TestCheckResourceAttr("paradime_workspace_api_key.test", "expires_at", expires),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources["paradime_workspace_api_key.test"]
						firstID = rs.Primary.ID
						if !strings.HasPrefix(rs.Primary.Attributes["token"], "prdm_wsp_") {
							return fmt.Errorf("the token is not a workspace token")
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "paradime_workspace_api_key.test",
				ImportState:             true,
				ImportStateIdFunc:       func(s *terraform.State) (string, error) { return importID("%s/" + firstID)(s) },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"token", "capability_groups"},
			},
			{
				// A new name replaces the key: the old one stops working.
				Config: config("dbt-ci-renamed"),
				Check: func(s *terraform.State) error {
					rs := s.RootModule().Resources["paradime_workspace_api_key.test"]
					if rs.Primary.ID == firstID {
						return fmt.Errorf("the key was not replaced")
					}
					old, err := accClient(t).GetAPIKey(context.Background(), rs.Primary.Attributes["workspace_uid"], firstID)
					if err == nil && old != nil {
						err = fmt.Errorf("the old key %s still works", firstID)
					}
					return err
				},
			},
		},
	})
}
