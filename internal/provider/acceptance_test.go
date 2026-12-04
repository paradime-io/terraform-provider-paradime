package provider

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccEnvironment runs against a real Paradime workspace. It runs only with TF_ACC=1,
// PARADIME_API_ENDPOINT and PARADIME_API_SECRET set (and PARADIME_WORKSPACE_UID for a
// company token). It creates and deletes environments: use a test workspace.
//
// Deleted environment slugs may not be reusable, so every run uses a new slug.
func TestAccEnvironment(t *testing.T) {
	slug := fmt.Sprintf("tf-acc-%d", time.Now().Unix())

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: accEnvironmentConfig(slug, "Terraform acceptance"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_environment.test", "slug", slug),
					resource.TestCheckResourceAttrSet("paradime_environment.test", "created_at"),
					resource.TestCheckResourceAttrSet("data.paradime_workspace.this", "uid"),
				),
			},
			{
				Config: accEnvironmentConfig(slug, "Terraform acceptance (renamed)"),
				Check:  resource.TestCheckResourceAttr("paradime_environment.test", "name", "Terraform acceptance (renamed)"),
			},
			{
				ResourceName:      "paradime_environment.test",
				ImportState:       true,
				ImportStateId:     slug,
				ImportStateVerify: true,
			},
		},
	})
}

func accEnvironmentConfig(slug, name string) string {
	return fmt.Sprintf(`
data "paradime_workspace" "this" {}

resource "paradime_environment" "test" {
  slug = %q
  type = "SCHEDULER"
  name = %q
}
`, slug, name)
}

func accPreCheck(t *testing.T) {
	for _, env := range []string{envEndpoint, envAPISecret} {
		if os.Getenv(env) == "" {
			t.Fatalf("%s must be set for acceptance tests", env)
		}
	}
}
