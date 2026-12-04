package provider

import (
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The acceptance tests run against a real Paradime workspace. They run only with TF_ACC=1,
// PARADIME_API_ENDPOINT and PARADIME_API_SECRET set (and PARADIME_WORKSPACE_UID for a
// company token).
//
// They create and delete environments whose slugs start with tf-acc-, and read the
// workspace's other environments, but never change them: no test moves a default or
// changes the production environment, so they are safe in a workspace others use.

// accSlug returns a slug no other run uses, so runs in parallel don't collide.
func accSlug(name string) string {
	return fmt.Sprintf("tf-acc-%s-%d", name, time.Now().UnixNano()%1_000_000_000)
}

func TestAccEnvironment(t *testing.T) {
	slug := accSlug("env")
	config := func(name, settings string) string {
		return fmt.Sprintf(`
data "paradime_workspace" "this" {}

resource "paradime_environment" "test" {
  slug = %q
  type = "SCHEDULER"
  name = %q
  %s
}
`, slug, name, settings)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("Terraform acceptance", `
  branch      = "tf-acc-branch"
  dbt_version = data.paradime_workspace.this.supported_dbt_versions[0]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.test", "slug", slug),
					resource.TestCheckResourceAttr("paradime_environment.test", "branch", "tf-acc-branch"),
					resource.TestCheckResourceAttrPair("paradime_environment.test", "dbt_version", "data.paradime_workspace.this", "supported_dbt_versions.0"),
					resource.TestCheckResourceAttr("paradime_environment.test", "is_default", "false"),
					resource.TestCheckResourceAttrSet("paradime_environment.test", "created_at"),
					resource.TestCheckNoResourceAttr("paradime_environment.test", "defer_to_environment"),
				),
			},
			{
				// Removing branch and dbt_version falls back to the workspace's: the API reads null.
				Config: config("Terraform acceptance (renamed)", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.test", "name", "Terraform acceptance (renamed)"),
					resource.TestCheckNoResourceAttr("paradime_environment.test", "branch"),
					resource.TestCheckNoResourceAttr("paradime_environment.test", "dbt_version"),
				),
			},
			{
				ResourceName:      "paradime_environment.test",
				ImportState:       true,
				ImportStateId:     slug,
				ImportStateVerify: true,
			},
			{
				// Delete it, then create it again with the same slug.
				Config: `data "paradime_workspace" "this" {}`,
			},
			{
				Config: config("Terraform acceptance (again)", ""),
				Check:  resource.TestCheckResourceAttr("paradime_environment.test", "slug", slug),
			},
		},
	})
}

func TestAccAgentEnvironment(t *testing.T) {
	bolt, agent := accSlug("bolt"), accSlug("agent")
	config := func(deferTo string, withBolt bool) string {
		c := fmt.Sprintf(`
data "paradime_environments" "bolt" {
  type = "SCHEDULER"
}

resource "paradime_environment" "agent" {
  slug = %q
  type = "AGENT"
  name = "Terraform acceptance agent"
  %s
}
`, agent, deferTo)
		if withBolt {
			c += fmt.Sprintf(`
resource "paradime_environment" "bolt" {
  slug = %q
  type = "SCHEDULER"
  name = "Terraform acceptance Bolt"

  # The agent defers to it: Terraform updates the agent before deleting it.
  lifecycle {
    create_before_destroy = true
  }
}
`, bolt)
		}
		return c
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Left out, Paradime picks the defer target: the default Bolt environment.
				// The test framework checks the next plan is empty.
				Config: config("", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("paradime_environment.agent", "defer_to_environment"),
					resource.TestCheckNoResourceAttr("paradime_environment.agent", "defer_to_schedule"),
					checkDefaultBolt("paradime_environment.agent", "data.paradime_environments.bolt"),
				),
			},
			{
				Config: config(`defer_to_environment = paradime_environment.bolt.slug`, true),
				Check:  resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", bolt),
			},
			{
				// Paradime refuses to delete a Bolt environment an agent defers to. Point the
				// agent back and remove the Bolt environment in one apply: create_before_destroy
				// makes Terraform update the agent first.
				Config: config(`defer_to_environment = "production"`, false),
				Check:  resource.TestCheckResourceAttr("paradime_environment.agent", "defer_to_environment", "production"),
			},
			{
				Config:      config(`defer_to_schedule = "tf-acc-no-such-schedule"`, false),
				ExpectError: regexp.MustCompile(`NOT_FOUND`),
			},
		},
	})
}

// checkDefaultBolt checks that the agent defers to the default Bolt environment.
func checkDefaultBolt(agent, environments string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		env := s.RootModule().Resources[environments].Primary.Attributes
		for i := 0; env[fmt.Sprintf("environments.%d.slug", i)] != ""; i++ {
			if env[fmt.Sprintf("environments.%d.is_default", i)] == "true" {
				return resource.TestCheckResourceAttr(agent, "defer_to_environment", env[fmt.Sprintf("environments.%d.slug", i)])(s)
			}
		}
		return fmt.Errorf("no default Bolt environment in %s", environments)
	}
}

// TestAccProductionEnvironment imports the built-in production environment and checks it
// reads back as the API holds it. It changes nothing: destroying it only removes it from
// the state.
func TestAccProductionEnvironment(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "production"
}
`,
				ResourceName:  "paradime_environment.production",
				ImportState:   true,
				ImportStateId: "production",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources", len(states))
					}
					attrs := states[0].Attributes
					for name, want := range map[string]string{"slug": "production", "type": "SCHEDULER", "is_default": "true"} {
						if attrs[name] != want {
							return fmt.Errorf("%s = %q, want %q", name, attrs[name], want)
						}
					}
					return nil
				},
			},
			{
				// Creating it is refused before any API call.
				Config: `
resource "paradime_environment" "production" {
  slug = "production"
  type = "SCHEDULER"
  name = "production"
}
`,
				ExpectError: regexp.MustCompile(`Import it to manage it`),
			},
		},
	})
}

func TestAccEnvironmentErrors(t *testing.T) {
	slug := accSlug("err")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "paradime_environment" "test" {
  slug        = %q
  type        = "SCHEDULER"
  name        = "Terraform acceptance"
  dbt_version = "0.0-not-a-version"
}
`, slug),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED`),
			},
			{
				// Two resources with one slug and different settings: the second is a
				// CONFLICT, and the error suggests an import.
				Config: fmt.Sprintf(`
resource "paradime_environment" "first" {
  slug = %[1]q
  type = "SCHEDULER"
  name = "First"
}

resource "paradime_environment" "second" {
  slug       = %[1]q
  type       = "SCHEDULER"
  name       = "Second"
  depends_on = [paradime_environment.first]
}
`, slug),
				ExpectError: regexp.MustCompile(`(?s)CONFLICT.*import it`),
			},
		},
	})
}

func accPreCheck(t *testing.T) {
	for _, env := range []string{envEndpoint, envAPISecret} {
		if os.Getenv(env) == "" {
			t.Fatalf("%s must be set for acceptance tests", env)
		}
	}
}
