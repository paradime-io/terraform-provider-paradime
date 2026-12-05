package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The tests in this file run against the provider's own workspace, PARADIME_WORKSPACE_UID,
// as it is set up: a connected repository, connected integrations, members. They cover what
// a new workspace can't. Each one leaves the workspace as it found it, but some change it
// on the way, so they run only with PARADIME_ACC_EXISTING_WORKSPACE=1.
//
// TestAccExistingMember also needs PARADIME_ACC_MEMBER_EMAIL: an active member of the
// workspace, not yourself, whose role it changes, and whom it deactivates and reactivates.

const (
	envExisting    = "PARADIME_ACC_EXISTING_WORKSPACE"
	envMemberEmail = "PARADIME_ACC_MEMBER_EMAIL"
)

func existingPreCheck(t *testing.T) {
	accPreCheck(t)
	if os.Getenv(envExisting) != "1" {
		t.Skipf("%s=1 runs the tests that use the provider's workspace", envExisting)
	}
}

// existingCheck runs existingPreCheck before the test case is built, which reads the
// workspace.
func existingCheck(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("%s must be set for acceptance tests", resource.EnvTfAcc)
	}
	existingPreCheck(t)
}

// TestAccExistingGitRepository imports the workspace's connected repository and deploy key,
// and checks Terraform reads them as configured: no change is planned. Destroying them
// only removes them from the state.
func TestAccExistingGitRepository(t *testing.T) {
	existingCheck(t)
	ws := os.Getenv(envWorkspaceUID)
	repo, err := accClient(t).GetGitRepository(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if repo == nil || repo.State != "CONNECTED" || repo.Mode != "SSH_DEPLOY_KEY" || repo.URI == nil || repo.Provider == nil {
		t.Skipf("the workspace has no repository connected with a deploy key")
	}
	dir := ""
	if repo.DbtProjectDir != nil {
		dir = fmt.Sprintf("\n    dbt_project_dir = %q", *repo.DbtProjectDir)
	}
	config := fmt.Sprintf(`
import {
  to = paradime_git_repository.this
  id = %[1]q
}

import {
  to = paradime_git_deploy_key.this
  id = %[1]q
}

resource "paradime_git_deploy_key" "this" {}

resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = %[2]q
    uri      = %[3]q%[4]s
  }
}

data "paradime_setup_status" "this" {}
`, ws, *repo.Provider, *repo.URI, dir)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { existingPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_git_repository.this", plancheck.ResourceActionNoop),
						plancheck.ExpectResourceAction("paradime_git_deploy_key.this", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_git_repository.this", "state", "CONNECTED"),
					resource.TestCheckResourceAttr("paradime_git_repository.this", "uri", *repo.URI),
					resource.TestMatchResourceAttr("paradime_git_deploy_key.this", "public_key", regexp.MustCompile(`^ssh-`)),
					checkSetupStep("data.paradime_setup_status.this", "GIT_REPOSITORY", "DONE"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			after, err := accClient(t).GetGitRepository(context.Background(), ws)
			if err != nil {
				return err
			}
			if after == nil || after.State != "CONNECTED" || after.URI == nil || *after.URI != *repo.URI {
				return fmt.Errorf("the repository changed: %+v", after)
			}
			return nil
		},
	})
}

// checkSetupStep checks the status of a step of a paradime_setup_status data source.
func checkSetupStep(name, step, status string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs := s.RootModule().Resources[name]
		if rs == nil {
			return fmt.Errorf("no %s in the state", name)
		}
		for k, v := range rs.Primary.Attributes {
			if strings.HasPrefix(k, "steps.") && strings.HasSuffix(k, ".step") && v == step {
				prefix := strings.TrimSuffix(k, "step")
				if got := rs.Primary.Attributes[prefix+"status"]; got != status {
					return fmt.Errorf("%s is %s, want %s", step, got, status)
				}
				return nil
			}
		}
		return fmt.Errorf("no step %s", step)
	}
}

// TestAccExistingDeployBoltSchedules deploys the workspace's schedules from its repository.
// The deploy must finish; schedules Paradime leaves out fail the action, naming each one,
// and pass the test, since a workspace's schedules may well have mistakes in them.
func TestAccExistingDeployBoltSchedules(t *testing.T) {
	leftOut := regexp.MustCompile(`Paradime\s+left\s+out\s+\d+\s+of\s+the\s+\d+\s+schedules\s+it\s+read`)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { existingPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		TerraformVersionChecks:   actionsTerraform,
		ErrorCheck: func(err error) error {
			if err != nil && leftOut.MatchString(err.Error()) {
				t.Logf("the deploy finished, and left schedules out: %v", err)
				return nil
			}
			return err
		},
		Steps: []resource.TestStep{{
			Config: invoke("paradime_deploy_bolt_schedules", `
    timeout = "15m"
`),
		}},
	})
}

// TestAccExistingIntegrations imports every integration connected to the workspace, and
// checks the settings Terraform reads are Paradime's.
func TestAccExistingIntegrations(t *testing.T) {
	existingCheck(t)
	ws := os.Getenv(envWorkspaceUID)
	integrations, err := accClient(t).ListIntegrations(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	var steps []resource.TestStep
	for _, in := range integrations {
		spec := integrationByEnum(in.Name)
		if spec == nil || !in.Connected() {
			continue
		}
		name := "paradime_integration." + spec.name
		steps = append(steps, resource.TestStep{
			Config:        fmt.Sprintf("resource \"paradime_integration\" %q {\n%s\n}\n", spec.name, placeholderIntegration(spec)),
			ResourceName:  name,
			ImportState:   true,
			ImportStateId: ws + "/" + spec.name,
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if len(states) != 1 {
					return fmt.Errorf("%d resources imported", len(states))
				}
				got := states[0].Attributes
				for _, f := range spec.fields {
					key := spec.name + "." + f.name
					switch {
					case f.secret:
						if got[key] != "" {
							return fmt.Errorf("%s: secret %s imported as %q", spec.name, f.name, got[key])
						}
					case f.hint != "" || f.kind == integrationStringSet:
					default:
						want, _ := in.Settings[f.gql].(string)
						if got[key] != want {
							return fmt.Errorf("%s: %s is %q, Paradime has %q", spec.name, f.name, got[key], want)
						}
					}
				}
				return nil
			},
		})
	}
	if len(steps) == 0 {
		t.Skip("no integration is connected to the workspace")
	}
	t.Logf("importing %d integrations", len(steps))
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { existingPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps:                    steps,
	})
}

func integrationByEnum(enum string) *integrationSpec {
	for i := range integrationSpecs {
		if integrationSpecs[i].enum == enum {
			return &integrationSpecs[i]
		}
	}
	return nil
}

// placeholderIntegration sets an integration's required fields to placeholders, enough for
// the configuration an import needs to be valid.
func placeholderIntegration(spec *integrationSpec) string {
	var lines []string
	for _, f := range spec.fields {
		if !f.required {
			continue
		}
		value := `"placeholder"`
		switch {
		case f.kind == integrationStringSet:
			value = `["placeholder"]`
		case len(f.values) > 0:
			value = fmt.Sprintf("%q", f.values[0])
		}
		lines = append(lines, fmt.Sprintf("    %s = %s", f.name, value))
	}
	return fmt.Sprintf("  %s = {\n%s\n  }", spec.name, strings.Join(lines, "\n"))
}

// TestAccExistingMember changes a member's role and back, then deactivates and reactivates
// them, and leaves them as they were.
func TestAccExistingMember(t *testing.T) {
	existingCheck(t)
	email := strings.ToLower(os.Getenv(envMemberEmail))
	if email == "" {
		t.Skipf("%s names the member to change", envMemberEmail)
	}
	ws := os.Getenv(envWorkspaceUID)
	c := accClient(t)
	member, err := c.FindUser(context.Background(), ws, email)
	if err != nil {
		t.Fatal(err)
	}
	if member == nil || member.Status != "ACTIVE" || member.AccountType == nil {
		t.Fatalf("%s is not an active member of the workspace", email)
	}
	role := *member.AccountType
	other := "DEVELOPER"
	if role == other {
		other = "BUSINESS"
	}
	user := func(accountType string) string {
		return fmt.Sprintf(`
resource "paradime_user" "member" {
  email        = %q
  account_type = %q
}
`, email, accountType)
	}
	status := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			u, err := c.FindUser(context.Background(), ws, email)
			if err != nil {
				return err
			}
			if u == nil || u.Status != want {
				return fmt.Errorf("%s is %+v, want %s", email, u, want)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { existingPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		// removed blocks came in Terraform 1.7.
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_7_0)},
		Steps: []resource.TestStep{
			{
				// Take over the member as they are.
				Config: fmt.Sprintf("import {\n  to = paradime_user.member\n  id = %q\n}\n", email) + user(role),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.member", plancheck.ResourceActionNoop)},
				},
				Check: resource.TestCheckResourceAttr("paradime_user.member", "status", "ACTIVE"),
			},
			{
				Config: user(other),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_user.member", plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr("paradime_user.member", "account_type", other),
			},
			{
				Config: user(role),
				Check:  resource.TestCheckResourceAttr("paradime_user.member", "account_type", role),
			},
			{
				// Destroying deactivates them.
				Config: providerOnly,
				Check:  status("DEACTIVATED"),
			},
			{
				// Creating reactivates them, with the role.
				Config: user(role),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_user.member", "status", "ACTIVE"),
					resource.TestCheckResourceAttr("paradime_user.member", "account_type", role),
				),
			},
			{
				// Forget them rather than deactivate them again.
				Config: "removed {\n  from = paradime_user.member\n  lifecycle {\n    destroy = false\n  }\n}\n",
				Check:  status("ACTIVE"),
			},
		},
	})
}

// providerOnly is a configuration with no resources.
const providerOnly = "# nothing\n"

// TestAccExistingPlatformBudget creates, changes, imports and deletes the company's budget.
// Paradime takes it only from a company API key granted every active workspace, so it runs
// only with PARADIME_ACC_PLATFORM_BUDGET=1. It skips when the company already has one.
func TestAccExistingPlatformBudget(t *testing.T) {
	existingCheck(t)
	if os.Getenv("PARADIME_ACC_PLATFORM_BUDGET") != "1" {
		t.Skip("PARADIME_ACC_PLATFORM_BUDGET=1 runs it, with a key granted every workspace")
	}
	c := accClient(t)
	existing, err := c.GetConsumptionBudget(context.Background(), "DINOAI_CREDITS", client.BudgetTarget{Scope: "PLATFORM"})
	if err != nil {
		t.Fatal(err)
	}
	if existing != nil {
		t.Skip("the company has a budget; the test would replace it")
	}
	budget := func(allowance string) string {
		return fmt.Sprintf(`
resource "paradime_consumption_budget" "company" {
  scope             = "PLATFORM"
  monthly_allowance = %s
}
`, allowance)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { existingPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			b, err := c.GetConsumptionBudget(context.Background(), "DINOAI_CREDITS", client.BudgetTarget{Scope: "PLATFORM"})
			if err != nil {
				return err
			}
			if b != nil {
				return fmt.Errorf("the company's budget was not deleted")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: budget("1000000000000"),
				Check:  resource.TestCheckResourceAttr("paradime_consumption_budget.company", "monthly_allowance", "1000000000000"),
			},
			{
				Config: budget("1000000000001"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("paradime_consumption_budget.company", plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:      "paradime_consumption_budget.company",
				ImportState:       true,
				ImportStateId:     "PLATFORM",
				ImportStateVerify: true,
			},
		},
	})
}
