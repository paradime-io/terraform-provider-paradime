package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Connects no repository: the test can't add the deploy key to one.
func TestAccGitRepository(t *testing.T) {
	ws := accName("git")
	base := accWorkspace(ws) + `
resource "paradime_git_deploy_key" "this" {
  workspace_uid    = paradime_workspace.acc.id
  rotation_trigger = %q
}

data "paradime_setup_status" "this" {
  workspace_uid = paradime_workspace.acc.id
}
`
	repository := func(connection string) string {
		return fmt.Sprintf(base, "1") + `
resource "paradime_git_repository" "this" {
  workspace_uid = paradime_workspace.acc.id
  ` + connection + `
  depends_on = [paradime_git_deploy_key.this]
}
`
	}
	deployKey := func(uri string) string {
		return repository(fmt.Sprintf(`deploy_key = {
    provider = "GITHUB"
    uri      = %q
  }`, uri))
	}
	var first string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { accPreCheck(t) },
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             checkWorkspacesDeleted(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(base, "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("paradime_git_deploy_key.this", "id", "paradime_workspace.acc", "id"),
					resource.TestMatchResourceAttr("paradime_git_deploy_key.this", "public_key", regexp.MustCompile(`^ssh-(rsa|ed25519) \S+`)),
					resource.TestCheckResourceAttr("data.paradime_setup_status.this", "is_complete", "false"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.this", "steps.0.step", "GIT_REPOSITORY"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.this", "steps.0.status", "MISSING"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.this", "steps.0.is_required", "true"),
					resource.TestCheckTypeSetElemAttr("data.paradime_setup_status.this", "products.code_ide.missing.*", "GIT_REPOSITORY"),
					resource.TestCheckTypeSetElemAttr("data.paradime_setup_status.this", "products.bolt.missing.*", "GIT_REPOSITORY"),
					func(s *terraform.State) error {
						first = s.RootModule().Resources["paradime_git_deploy_key.this"].Primary.Attributes["public_key"]
						return nil
					},
				),
			},
			{
				ResourceName:            "paradime_git_deploy_key.this",
				ImportState:             true,
				ImportStateIdFunc:       importID("%s"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rotation_trigger"},
			},
			{
				Config:      deployKey("git@github.com:paradime-io/tf-acc-no-such-repository.git"),
				ExpectError: regexp.MustCompile(`(?s)CONNECTION_TEST_FAILED.*Permission\s+denied\s+\(publickey\)`),
			},
			{
				Config:      deployKey("git@github.com:dbt-labs/jaffle_shop.git"),
				ExpectError: regexp.MustCompile(`(?s)CONNECTION_TEST_FAILED.*Permission\s+denied\s+\(publickey\)`),
			},
			{
				Config:      repository(`github_app = { installation_id = "1", repository_id = "2" }`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED`),
			},
			{
				Config: fmt.Sprintf(base, "1"),
				Check:  resource.TestCheckResourceAttr("data.paradime_setup_status.this", "steps.0.status", "MISSING"),
			},
			{
				Config: fmt.Sprintf(base, "2"),
				Check: func(s *terraform.State) error {
					key := s.RootModule().Resources["paradime_git_deploy_key.this"].Primary.Attributes["public_key"]
					if key == first || key == "" {
						return fmt.Errorf("the key was not rotated: %q", key)
					}
					return nil
				},
			},
		},
	})
}
