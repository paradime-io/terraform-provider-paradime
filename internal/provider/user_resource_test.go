package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

func userConfig(api *fakeAPI, email, role string) string {
	return api.providerConfig() + fmt.Sprintf(`
resource "paradime_user" "test" {
  email        = %q
  account_type = %q
}
`, email, role)
}

func TestUserLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	email := "tf-acc-1@example.com"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if u := api.user("ws-1", email); u == nil || u.Status != client.UserStatusDeactivated {
				return fmt.Errorf("user not deactivated: %+v", u)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: userConfig(api, email, "DEVELOPER"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "id", email),
					resource.TestCheckResourceAttr("paradime_user.test", "status", "INVITED"),
					resource.TestCheckResourceAttr("paradime_user.test", "invite_status", "PENDING"),
					resource.TestCheckNoResourceAttr("paradime_user.test", "uid"),
					resource.TestCheckNoResourceAttr("paradime_user.test", "workspace_uid"),
				),
			},
			{
				// Paradime can't change a pending invitation: the plan fails.
				Config:      userConfig(api, email, "ADMIN"),
				ExpectError: regexp.MustCompile(`(?s)Can't change a pending invitation's role.*Keep account_type =\s+"DEVELOPER"`),
			},
			{
				// Once they join, the refresh reads them as a member, and the role changes in place.
				PreConfig: func() { api.acceptInvite("ws-1", email) },
				Config:    userConfig(api, email, "ADMIN"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "status", "ACTIVE"),
					resource.TestCheckResourceAttr("paradime_user.test", "uid", "user-1"),
					resource.TestCheckResourceAttr("paradime_user.test", "account_type", "ADMIN"),
					resource.TestCheckResourceAttr("paradime_user.test", "full_name", "User user-1"),
					resource.TestCheckNoResourceAttr("paradime_user.test", "invite_status"),
					func(*terraform.State) error {
						if u := api.user("ws-1", email); u.AccountType != "ADMIN" {
							return fmt.Errorf("role = %s", u.AccountType)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "paradime_user.test",
				ImportState:       true,
				ImportStateId:     email,
				ImportStateVerify: true,
			},
			{
				// A role changed outside Terraform is set back.
				PreConfig: func() { api.setUser(email, func(u *fakeUser) { u.AccountType = "BUSINESS" }) },
				Config:    userConfig(api, email, "ADMIN"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.test", plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if u := api.user("ws-1", email); u.AccountType != "ADMIN" {
						return fmt.Errorf("role = %s", u.AccountType)
					}
					return nil
				},
			},
			{
				// A member deactivated outside Terraform is created again: reactivated, with
				// the configured role.
				PreConfig: func() {
					api.setUser(email, func(u *fakeUser) { u.Status, u.AccountType = client.UserStatusDeactivated, "BUSINESS" })
				},
				Config: userConfig(api, email, "ADMIN"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "status", "ACTIVE"),
					resource.TestCheckResourceAttr("paradime_user.test", "account_type", "ADMIN"),
					func(*terraform.State) error {
						if u := api.user("ws-1", email); u.Status != client.UserStatusActive || u.AccountType != "ADMIN" {
							return fmt.Errorf("user = %+v", u)
						}
						return nil
					},
				),
			},
		},
	})
	if n := api.requests["adminCreateUser"]; n != 1 {
		t.Errorf("createUser called %d times, want 1", n)
	}
}

func TestUserInvitation(t *testing.T) {
	api := newFakeAPI(t)
	email := "tf-acc-2@example.com"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			// Paradime can't revoke an invitation: destroying leaves it pending.
			if u := api.user("ws-1", email); u == nil || u.Status != client.UserStatusInvited || u.InviteStatus != client.InviteStatusPending {
				return fmt.Errorf("invitation = %+v", u)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: userConfig(api, email, "DEVELOPER")},
			{
				// An expired invitation is sent again with the new role: a replacement.
				PreConfig: func() {
					api.setUser(email, func(u *fakeUser) { u.InviteStatus = client.InviteStatusExpired })
				},
				Config: userConfig(api, email, "ANALYST"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "invite_status", "PENDING"),
					resource.TestCheckResourceAttr("paradime_user.test", "account_type", "ANALYST"),
				),
			},
		},
	})
	if n := api.requests["adminCreateUser"]; n != 2 {
		t.Errorf("createUser called %d times, want 2", n)
	}
}

func TestUserAlreadyThere(t *testing.T) {
	api := newFakeAPI(t)
	api.addMember("ws-1", "member@example.com", "DEVELOPER")
	api.do(func() {
		_, _ = api.usersOf(api.workspaces["ws-1"]).create(map[string]any{"email": "invited@example.com", "accountType": "BUSINESS"})
	})
	api.addMember("ws-1", "former@example.com", "DEVELOPER")
	api.setUser("former@example.com", func(u *fakeUser) { u.Status = client.UserStatusDeactivated })

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if u := api.user("ws-1", "former@example.com"); u.Status != client.UserStatusDeactivated {
				return fmt.Errorf("former member not deactivated again: %+v", u)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      userConfig(api, "member@example.com", "DEVELOPER"),
				ExpectError: regexp.MustCompile(`(?s)already a member of the workspace.*terraform import <address> member@example.com`),
			},
			{
				Config:      userConfig(api, "invited@example.com", "BUSINESS"),
				ExpectError: regexp.MustCompile(`(?s)already has a pending invitation.*terraform import <address>\s+invited@example.com`),
			},
			{
				// A former member is reactivated, with the configured role.
				Config: userConfig(api, "former@example.com", "ANALYST"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "status", "ACTIVE"),
					resource.TestCheckResourceAttr("paradime_user.test", "account_type", "ANALYST"),
					resource.TestCheckResourceAttr("paradime_user.test", "uid", "user-2"),
				),
			},
		},
	})
	if n := api.requests["adminCreateUser"]; n != 0 {
		t.Errorf("createUser called %d times", n)
	}
}

func TestUserInWorkspace(t *testing.T) {
	api := newFakeAPI(t)
	config := api.providerConfig() + `
resource "paradime_workspace" "new" {
  name = "Users"
}

resource "paradime_user" "test" {
  workspace_uid = paradime_workspace.new.id
  email         = "tf-acc-3@example.com"
  account_type  = "BUSINESS"
}

data "paradime_users" "invited" {
  workspace_uid = paradime_workspace.new.id
  statuses      = ["INVITED"]
  depends_on    = [paradime_user.test]
}

data "paradime_users" "provider" {
  statuses = ["ACTIVE", "DEACTIVATED"]
}
`
	api.addMember("ws-1", "ada@example.com", "ADMIN")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.test", "workspace_uid", "ws-new-1"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.0.email", "tf-acc-3@example.com"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.0.status", "INVITED"),
					resource.TestCheckResourceAttr("data.paradime_users.invited", "users.0.invite_status", "PENDING"),
					resource.TestCheckResourceAttr("data.paradime_users.provider", "users.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_users.provider", "users.0.uid", "user-1"),
					resource.TestCheckResourceAttr("data.paradime_users.provider", "users.0.account_type", "ADMIN"),
					func(*terraform.State) error {
						if api.user("ws-new-1", "tf-acc-3@example.com") == nil || api.user("ws-1", "tf-acc-3@example.com") != nil {
							return fmt.Errorf("invited in the wrong workspace")
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "paradime_user.test",
				ImportState:       true,
				ImportStateId:     "ws-new-1/tf-acc-3@example.com",
				ImportStateVerify: true,
			},
		},
	})
}

func TestUserValidation(t *testing.T) {
	api := newFakeAPI(t)
	for _, c := range []struct{ email, role, err string }{
		{"Ada@Example.com", "ADMIN", `must be an email such as name@example.com, in lowercase`},
		{"ada", "ADMIN", `must be an email`},
		{"ada@example..com", "ADMIN", `must be an email`},
		{"ada@localhost.x", "ADMIN", `must be an email`},
		{"ada@example.com", "SANDBOX_USER", `value must be one of`},
		{"ada@example.com", "OWNER", `value must be one of`},
	} {
		t.Run(c.email+"/"+c.role, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps:                    []resource.TestStep{{Config: userConfig(api, c.email, c.role), ExpectError: regexp.MustCompile(c.err)}},
			})
		})
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config:        userConfig(api, "ada@example.com", "ADMIN"),
			ResourceName:  "paradime_user.test",
			ImportState:   true,
			ImportStateId: "ws-1/",
			ExpectError:   regexp.MustCompile(`Expected <email> or <workspace_uid>/<email>`),
		}},
	})
	if len(api.requests) != 0 {
		t.Errorf("requests sent: %v", api.requests)
	}
}

func TestUserWorkspaceDeleted(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	config := api.providerConfig() + `
resource "paradime_user" "test" {
  workspace_uid = "ws-2"
  email         = "tf-acc-4@example.com"
  account_type  = "DEVELOPER"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// The workspace is deleted outside Terraform: the user goes from the state, and
				// creating it again fails with the API's error.
				PreConfig:   func() { api.do(func() { api.workspaces["ws-2"].Deleted = true }) },
				Config:      config,
				ExpectError: regexp.MustCompile(`MISSING_CAPABILITY`),
			},
		},
	})
}
