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

func accEmail(name string) string {
	return accName(name) + "@example.com"
}

func accExpiry() string {
	return time.Now().Add(7 * 24 * time.Hour).UTC().Truncate(time.Hour).Format(time.RFC3339)
}

// Needs the User access admin capabilities.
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
				Config:      config("ADMIN", ""),
				ExpectError: regexp.MustCompile(`Can't change a pending invitation's role`),
			},
			{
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

// Needs the User access admin capabilities.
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
				Config:      config(`["localhost"]`),
				ExpectError: regexp.MustCompile(`must\s+be\s+a\s+domain`),
			},
			{
				Config: accWorkspace(ws),
				Check:  expectDomains(""),
			},
		},
	})
}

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
				key, err := c.GetAPIKey(context.Background(), rs.Primary.Attributes["workspace_uid"], rs.Primary.ID)
				if key != nil {
					return fmt.Errorf("%s still works after destroy (%v)", name, err)
				}
			}
		}
		return checkWorkspacesDeleted(t)(s)
	}
}

// Needs the API keys admin capabilities.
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

// Needs the API keys admin capabilities.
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
