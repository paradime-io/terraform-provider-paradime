package provider

import (
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func init() {
	// The secret the paradime_external_secrets_provider example reads from a variable, for
	// TestExamples.
	_ = os.Setenv("TF_VAR_aws_secret_access_key", "example-secret")
}

// secretsProvider returns the fake's provider of ws-1, by lowercase name.
func (f *fakeAPI) secretsProvider(name string) *fakeSecretsProvider {
	f.mu.Lock()
	defer f.mu.Unlock()
	return secretsProviders(f.workspaces["ws-1"])[name]
}

func (f *fakeAPI) expectNoSecretsProviders(t *testing.T) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.do(func() {
			if providers := secretsProviders(f.workspaces["ws-1"]); len(providers) != 0 {
				t.Errorf("secret managers left after destroy: %v", providers)
			}
		})
		return nil
	}
}

func awsProvider(body string) string {
	return `
resource "paradime_external_secrets_provider" "this" {
` + body + `
}
`
}

const awsCredentials = `
  aws = {
    access_key_id     = "AKIAEXAMPLE00001234"
    secret_access_key = "secret"
    role_arn          = "arn:aws:iam::123456789012:role/paradime"
    region            = "eu-west-1"
  }
`

func TestExternalSecretsProviderLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_external_secrets_provider.this"
	const testRef = `test_reference = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:dbt"`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSecretsProviders(t),
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + awsProvider(awsCredentials+testRef),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "AWS"),
					resource.TestCheckResourceAttr(addr, "aws.access_key_id", "AKIAEXAMPLE00001234"),
					resource.TestCheckResourceAttr(addr, "aws.region", "eu-west-1"),
					resource.TestCheckResourceAttrSet(addr, "last_validated_at"),
					func(*terraform.State) error {
						if p := api.secretsProvider("aws"); p == nil || p.Secret != "secret" {
							t.Errorf("aws provider not saved with its secret: %+v", p)
						}
						return nil
					},
				),
			},
			{
				// A new region, without a test: saved in place, and lastValidatedAt cleared.
				Config: api.providerConfig() + awsProvider(`
  aws = {
    access_key_id     = "AKIAEXAMPLE00001234"
    secret_access_key = "secret"
    role_arn          = "arn:aws:iam::123456789012:role/paradime"
    region            = "us-east-1"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "aws.region", "us-east-1"),
					resource.TestCheckNoResourceAttr(addr, "last_validated_at"),
				),
			},
			{
				// Credentials can't be read back: the access key id imports as its hint.
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "AWS",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"aws.access_key_id", "aws.secret_access_key"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["aws.access_key_id"]; got != "****1234" {
						t.Errorf("imported access_key_id = %q, want the hint", got)
					}
					return nil
				},
			},
			{
				// The secret removed and the access key changed outside Terraform: set again.
				PreConfig: func() {
					api.do(func() {
						p := secretsProviders(api.workspaces["ws-1"])["aws"]
						p.Secret, p.Settings["accessKeyId"] = "", "AKIAOTHERKEY00009999"
					})
				},
				Config: api.providerConfig() + awsProvider(`
  aws = {
    access_key_id     = "AKIAEXAMPLE00001234"
    secret_access_key = "secret"
    role_arn          = "arn:aws:iam::123456789012:role/paradime"
    region            = "us-east-1"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if p := api.secretsProvider("aws"); p.Secret != "secret" || p.Settings["accessKeyId"] != "AKIAEXAMPLE00001234" {
						t.Errorf("aws provider not set again: %+v", p)
					}
					return nil
				},
			},
			{
				// The secret left out: Paradime keeps the saved one.
				Config: api.providerConfig() + awsProvider(`
  aws = {
    access_key_id = "AKIAEXAMPLE00001234"
    role_arn      = "arn:aws:iam::123456789012:role/paradime"
    region        = "eu-west-1"
  }
`),
				Check: func(*terraform.State) error {
					if p := api.secretsProvider("aws"); p.Secret != "secret" || p.Settings["region"] != "eu-west-1" {
						t.Errorf("aws provider: %+v", p)
					}
					return nil
				},
			},
			{
				// Another account without its secret: Paradime refuses.
				Config: api.providerConfig() + awsProvider(`
  aws = {
    access_key_id = "AKIAANOTHERACCOUNT01"
    role_arn      = "arn:aws:iam::123456789012:role/paradime"
    region        = "eu-west-1"
  }
`),
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*Send this secret again`),
			},
			{
				// Another provider: a replacement.
				Config: api.providerConfig() + awsProvider(`
  gcp = {
    service_account_json = jsonencode({ type = "service_account" })
    default_project      = "analytics"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "GCP"),
					resource.TestCheckResourceAttr(addr, "gcp.default_project", "analytics"),
					func(*terraform.State) error {
						if api.secretsProvider("aws") != nil || api.secretsProvider("gcp") == nil {
							t.Errorf("aws not replaced by gcp")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestExternalSecretsProviderAzure(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_external_secrets_provider.this"
	config := api.providerConfig() + awsProvider(`
  azure = {
    tenant_id         = "00000000-0000-0000-0000-000000000001"
    client_id         = "00000000-0000-0000-0000-000000000002"
    client_secret     = "secret"
    default_vault_url = "https://acme.vault.azure.net"
  }
  test_reference = "https://acme.vault.azure.net/secrets/dbt"
`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             api.expectNoSecretsProviders(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "AZURE"),
					resource.TestCheckResourceAttr(addr, "azure.default_vault_url", "https://acme.vault.azure.net"),
					resource.TestCheckResourceAttrSet(addr, "last_validated_at"),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "AZURE",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"azure.client_secret", "test_reference"},
			},
		},
	})
}

func TestExternalSecretsProviderErrors(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      api.providerConfig() + awsProvider(``),
				ExpectError: regexp.MustCompile(`Exactly one of these attributes must be configured`),
			},
			{
				Config: api.providerConfig() + awsProvider(awsCredentials+`
  gcp = {
    service_account_json = "{}"
  }
`),
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: api.providerConfig() + awsProvider(`
  gcp = {
    service_account_json = "not json"
  }
`),
				ExpectError: regexp.MustCompile(`Paradime refuses a service account key that is not JSON`),
			},
			{
				// The test reference can't be read: nothing is saved.
				Config:      api.providerConfig() + awsProvider(awsCredentials+`test_reference = "arn:aws:secretsmanager:eu-west-1:123456789012:secret:denied"`),
				ExpectError: regexp.MustCompile(`CONNECTION_TEST_FAILED`),
			},
			{
				Config:      api.providerConfig() + awsProvider(awsCredentials+`test_reference = "projects/p/secrets/s"`),
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*gcp\s+reference`),
			},
			{
				// A provider the workspace already has is not taken over.
				PreConfig: func() {
					api.do(func() {
						secretsProviders(api.workspaces["ws-1"])["aws"] = &fakeSecretsProvider{Name: "aws", Settings: map[string]string{}, Secret: "x"}
					})
				},
				Config:      api.providerConfig() + awsProvider(awsCredentials),
				ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+AWS.*terraform import <address> AWS`),
			},
			{
				// Not enabled for the account.
				PreConfig: func() {
					api.do(func() {
						delete(secretsProviders(api.workspaces["ws-1"]), "aws")
						api.account().secretsDisabled = true
					})
				},
				Config:      api.providerConfig() + awsProvider(awsCredentials),
				ExpectError: regexp.MustCompile(`PLAN_UPGRADE_REQUIRED`),
			},
			{
				PreConfig:     func() { api.do(func() { api.account().secretsDisabled = false }) },
				Config:        api.providerConfig() + awsProvider(awsCredentials),
				ResourceName:  "paradime_external_secrets_provider.this",
				ImportState:   true,
				ImportStateId: "VAULT",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}
