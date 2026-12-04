package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestGitDeployKey(t *testing.T) {
	api := newFakeAPI(t)
	const name = "paradime_git_deploy_key.this"
	config := func(trigger string) string {
		return api.providerConfig() + `
resource "paradime_git_deploy_key" "this" {
  ` + trigger + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			// Paradime can't delete a deploy key: it stays.
			api.do(func() {
				if api.git("ws-1").Key != "ssh-rsa AAAAFAKE3 ssh@paradime.io-ws-1" {
					t.Errorf("key after destroy: %q", api.git("ws-1").Key)
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Creating it takes the workspace's key, creating the first one; a trigger
				// set at create doesn't rotate it.
				Config: config(`rotation_trigger = "1"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "ws-1"),
					resource.TestCheckNoResourceAttr(name, "workspace_uid"),
					resource.TestCheckResourceAttr(name, "public_key", "ssh-rsa AAAAFAKE1 ssh@paradime.io-ws-1"),
				),
			},
			{
				// Rotated out of band: the new key reads back, with no change planned.
				PreConfig: func() { api.do(func() { api.git("ws-1").Key = "ssh-rsa OTHER" }) },
				Config:    config(`rotation_trigger = "1"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop),
				}},
				Check: resource.TestCheckResourceAttr(name, "public_key", "ssh-rsa OTHER"),
			},
			{
				Config: config(`rotation_trigger = "2"`),
				Check:  resource.TestCheckResourceAttr(name, "public_key", "ssh-rsa AAAAFAKE2 ssh@paradime.io-ws-1"),
			},
			{
				// Removing the trigger rotates it too.
				Config: config(``),
				Check:  resource.TestCheckResourceAttr(name, "public_key", "ssh-rsa AAAAFAKE3 ssh@paradime.io-ws-1"),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
		},
	})
}
