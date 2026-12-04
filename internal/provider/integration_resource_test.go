package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func integrationConfig(api *fakeAPI, body string) string {
	return api.providerConfig() + `
resource "paradime_integration" "main" {
` + body + `
}
`
}

// connected returns the integration name's saved credentials in the fake's workspace uid.
func (f *fakeAPI) integration(uid, name string) *fakeIntegration {
	var saved *fakeIntegration
	f.do(func() { saved = fakeIntegrations(f.workspaces[uid])[name] })
	return saved
}

func expectNoIntegrations(t *testing.T, api *fakeAPI) func(*terraform.State) error {
	return func(*terraform.State) error {
		api.do(func() {
			for uid, ws := range api.workspaces {
				if n := len(fakeIntegrations(ws)); n != 0 && !ws.Deleted {
					t.Errorf("%s: %d integrations still connected after destroy", uid, n)
				}
			}
		})
		return nil
	}
}

func TestIntegrationLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_integration.main"
	looker := func(clientID, secret string) string {
		return integrationConfig(api, `
  looker = {
    base_url      = "acme.cloud.looker.com"
    client_id     = "`+clientID+`"
    client_secret = "`+secret+`"
  }
`)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{
				// Paradime saves the base URL with https:// added: the configured value stays.
				Config: looker("client-1", "secret-1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "looker"),
					resource.TestCheckResourceAttr(addr, "status", "CONNECTED"),
					resource.TestCheckResourceAttrSet(addr, "updated_at"),
					resource.TestCheckResourceAttr(addr, "looker.base_url", "acme.cloud.looker.com"),
					resource.TestCheckResourceAttr(addr, "looker.client_secret", "secret-1"),
					func(*terraform.State) error {
						if saved := api.integration("ws-1", "LOOKER"); saved == nil || saved.Settings["baseUrl"] != "https://acme.cloud.looker.com" {
							t.Errorf("saved = %+v", saved)
						}
						return nil
					},
				),
			},
			{
				// New credentials: an update in place.
				Config: looker("client-2", "secret-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if saved := api.integration("ws-1", "LOOKER"); saved.Settings["clientId"] != "client-2" || saved.Secrets["clientSecret"] != "secret-2" {
						t.Errorf("saved = %+v", saved)
					}
					return nil
				},
			},
			{
				// Secrets can't be read back; the base URL imports as Paradime saved it.
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "looker",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"looker.client_secret", "looker.base_url"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["looker.base_url"]; got != "https://acme.cloud.looker.com" {
						t.Errorf("imported base_url = %q", got)
					}
					return nil
				},
			},
			{
				// The secret was removed in Paradime: Terraform sets it again.
				PreConfig: func() {
					api.do(func() { delete(fakeIntegrations(api.workspaces["ws-1"])["LOOKER"].Secrets, "clientSecret") })
				},
				Config: looker("client-2", "secret-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if saved := api.integration("ws-1", "LOOKER"); saved.Secrets["clientSecret"] != "secret-2" {
						t.Errorf("secret not set again: %+v", saved)
					}
					return nil
				},
			},
			{
				// The client id was changed in Paradime: Terraform sets it back.
				PreConfig: func() {
					api.do(func() { fakeIntegrations(api.workspaces["ws-1"])["LOOKER"].Settings["clientId"] = "someone-else" })
				},
				Config: looker("client-2", "secret-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if saved := api.integration("ws-1", "LOOKER"); saved.Settings["clientId"] != "client-2" {
						t.Errorf("client id not set back: %+v", saved)
					}
					return nil
				},
			},
			{
				// Disconnected in Paradime: Terraform connects it again.
				PreConfig: func() {
					api.do(func() { delete(fakeIntegrations(api.workspaces["ws-1"]), "LOOKER") })
				},
				Config: looker("client-2", "secret-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
			},
			{
				// Another integration is another object: the resource is replaced, and Looker
				// disconnected.
				Config: integrationConfig(api, `
  fivetran = {
    api_key    = "fivetran-key-1234"
    api_secret = "fivetran-secret"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "fivetran"),
					resource.TestCheckNoResourceAttr(addr, "looker"),
					func(*terraform.State) error {
						if api.integration("ws-1", "LOOKER") != nil || api.integration("ws-1", "FIVETRAN") == nil {
							t.Errorf("Looker still connected, or Fivetran not")
						}
						return nil
					},
				),
			},
		},
	})
}

// Fivetran returns only the last characters of its API key: a different key shows a change.
func TestIntegrationKeyHint(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_integration.main"
	config := integrationConfig(api, `
  fivetran = {
    api_key    = "fivetran-key-1234"
    api_secret = "fivetran-secret"
  }
`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{Config: config},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "FIVETRAN",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"fivetran.api_key", "fivetran.api_secret"},
			},
			{
				PreConfig: func() {
					api.do(func() { fakeIntegrations(api.workspaces["ws-1"])["FIVETRAN"].Settings["apiKey"] = "another-key-9999" })
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if saved := api.integration("ws-1", "FIVETRAN"); saved.Settings["apiKey"] != "fivetran-key-1234" {
						t.Errorf("api key not set back: %+v", saved)
					}
					return nil
				},
			},
		},
	})
}

// Values Paradime saves in another form keep the configured form; sets ignore order.
func TestIntegrationNormalizedSettings(t *testing.T) {
	api := newFakeAPI(t)
	const addr = "paradime_integration.main"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{
				Config: integrationConfig(api, `
  tableau = {
    url         = "https://prod-uk-a.online.tableau.com/#/site/acme/projects"
    pat_name    = "terraform"
    pat_secret  = "tableau-secret"
    project_ids = ["p2", "p1"]
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "tableau.url", "https://prod-uk-a.online.tableau.com/#/site/acme/projects"),
					resource.TestCheckTypeSetElemAttr(addr, "tableau.project_ids.*", "p1"),
					func(*terraform.State) error {
						if saved := api.integration("ws-1", "TABLEAU"); saved.Settings["url"] != "https://prod-uk-a.online.tableau.com/#/site/acme/home" {
							t.Errorf("saved = %+v", saved)
						}
						return nil
					},
				),
			},
			{
				// Left out, every project is imported: Paradime reads an empty list.
				Config: integrationConfig(api, `
  tableau = {
    url        = "https://prod-uk-a.online.tableau.com/#/site/acme/projects"
    pat_name   = "terraform"
    pat_secret = "tableau-secret"
  }
`),
				Check: resource.TestCheckNoResourceAttr(addr, "tableau.project_ids"),
			},
			{
				Config: integrationConfig(api, `
  datahub = {
    gms_url   = "https://acme.acryl.io/gms/"
    pat_token = "datahub-token"
    domain    = "marketing"
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "datahub.domain", "marketing"),
					resource.TestCheckResourceAttr(addr, "datahub.gms_url", "https://acme.acryl.io/gms/"),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "datahub",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"datahub.pat_token", "datahub.domain", "datahub.gms_url"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["datahub.domain"]; got != "urn:li:domain:marketing" {
						t.Errorf("imported domain = %q", got)
					}
					return nil
				},
			},
			{
				Config: integrationConfig(api, `
  sigma = {
    host          = "https://aws-api.sigmacomputing.com/v2"
    client_id     = "sigma-client"
    client_secret = "sigma-secret"
  }
`),
				Check: resource.TestCheckResourceAttr(addr, "sigma.host", "https://aws-api.sigmacomputing.com/v2"),
			},
		},
	})
}

func TestIntegrationErrors(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{
				Config:      integrationConfig(api, ``),
				ExpectError: regexp.MustCompile(`Missing integration`),
			},
			{
				Config: integrationConfig(api, `
  rootly    = { api_key = "a" }
  hightouch = { api_key = "b" }
`),
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: integrationConfig(api, `
  datadog = {
    site            = "US2"
    api_key         = "a"
    application_key = "b"
  }
`),
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
			{
				Config: integrationConfig(api, `
  power_bi = {
    tenant_id     = "acme.onmicrosoft.com"
    client_id     = "c"
    client_secret = "s"
    workspace_ids = []
  }
`),
				ExpectError: regexp.MustCompile(`at least 1`),
			},
			{
				Config: integrationConfig(api, `
  looker = {
    base_url  = "https://acme.cloud.looker.com"
    client_id = "c"
  }
`),
				ExpectError: regexp.MustCompile(`(?s)VALIDATION_FAILED.*none is saved`),
			},
			{
				Config: integrationConfig(api, `
  looker = {
    base_url      = "https://127.0.0.1"
    client_id     = "c"
    client_secret = "s"
  }
`),
				ExpectError: regexp.MustCompile(`non-public address`),
			},
			{
				// Refused credentials save nothing.
				Config: integrationConfig(api, `
  hightouch = {
    api_key = "refused-key"
  }
`),
				ExpectError: regexp.MustCompile(`CONNECTION_TEST_FAILED`),
			},
			{
				// An integration connected outside Terraform is not taken over.
				PreConfig: func() {
					if api.integration("ws-1", "HIGHTOUCH") != nil {
						t.Errorf("refused credentials were saved")
					}
					api.do(func() {
						fakeIntegrations(api.workspaces["ws-1"])["ROOTLY"] = &fakeIntegration{Settings: map[string]any{}, Secrets: map[string]string{"apiKey": "theirs"}}
					})
				},
				Config: integrationConfig(api, `
  rootly = {
    api_key = "mine"
  }
`),
				ExpectError: regexp.MustCompile(`(?s)already connected.*terraform\s+import\s+<address>\s+rootly`),
			},
			{
				ResourceName:  "paradime_integration.main",
				Config:        integrationConfig(api, `rootly = { api_key = "mine" }`),
				ImportState:   true,
				ImportStateId: "no-such-integration",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
			{
				// Clean up the integration connected outside Terraform.
				PreConfig: func() {
					api.do(func() { delete(fakeIntegrations(api.workspaces["ws-1"]), "ROOTLY") })
				},
				Config: api.providerConfig(),
			},
		},
	})
}

// An imported integration has no secrets in the configuration: Paradime refuses to change
// an endpoint setting until they are set.
func TestIntegrationEndpointNeedsSecrets(t *testing.T) {
	api := newFakeAPI(t)
	api.do(func() {
		fakeIntegrations(api.workspaces["ws-1"])["NEW_RELIC"] = &fakeIntegration{
			Settings: map[string]any{"accountId": "123"}, Secrets: map[string]string{"apiKey": "theirs"}, UpdatedAt: "2026-12-01T00:00:00",
		}
	})
	newRelic := func(accountID, key string) string {
		return integrationConfig(api, `
  new_relic = {
    account_id = "`+accountID+`"
    `+key+`
  }
`)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{
				Config:             newRelic("123", ""),
				ResourceName:       "paradime_integration.main",
				ImportState:        true,
				ImportStateId:      "new_relic",
				ImportStatePersist: true,
			},
			{
				// Nothing to change: the saved key is kept.
				Config:   newRelic("123", ""),
				PlanOnly: true,
			},
			{
				Config:      newRelic("456", ""),
				ExpectError: regexp.MustCompile(`Send this secret again`),
			},
			{
				Config: newRelic("456", `api_key = "mine"`),
				Check: func(*terraform.State) error {
					if saved := api.integration("ws-1", "NEW_RELIC"); saved.Settings["accountId"] != "456" || saved.Secrets["apiKey"] != "mine" {
						t.Errorf("saved = %+v", saved)
					}
					return nil
				},
			},
		},
	})
}

// A company token manages another workspace's integrations through workspace_uid.
func TestIntegrationOtherWorkspace(t *testing.T) {
	api := newFakeAPI(t)
	api.addWorkspace("ws-2")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy:             expectNoIntegrations(t, api),
		Steps: []resource.TestStep{
			{
				Config: integrationConfig(api, `
  workspace_uid = "ws-2"
  pagerduty = {
    api_region = "EU"
    api_key    = "pd-key"
  }
`),
				Check: func(*terraform.State) error {
					if api.integration("ws-2", "PAGERDUTY") == nil || api.integration("ws-1", "PAGERDUTY") != nil {
						t.Errorf("connected in the wrong workspace")
					}
					return nil
				},
			},
			{
				ResourceName:            "paradime_integration.main",
				ImportState:             true,
				ImportStateId:           "ws-2/pagerduty",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"pagerduty.api_key"},
			},
			{
				// The workspace was deleted, and the integration with it: Paradime answers
				// MISSING_CAPABILITY for it, and the provider reads it as gone.
				PreConfig: func() {
					api.do(func() { api.workspaces["ws-2"].Deleted = true })
				},
				Config: integrationConfig(api, `
  workspace_uid = "ws-2"
  pagerduty = {
    api_region = "EU"
    api_key    = "pd-key"
  }
`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: api.providerConfig(),
			},
		},
	})
}

func TestIntegrationNormalizers(t *testing.T) {
	for _, tc := range []struct {
		fn       func(string) string
		in, want string
	}{
		{lookerBaseURL, " acme.cloud.looker.com ", "https://acme.cloud.looker.com"},
		{lookerBaseURL, "http://acme.example.com/", "http://acme.example.com/"},
		{tableauSiteURL, "https://prod-uk-a.online.tableau.com/#/site/acme/views", "https://prod-uk-a.online.tableau.com/#/site/acme/home"},
		{tableauSiteURL, "https://tableau.acme.com/", "https://tableau.acme.com/#/site//home"},
		{hostOf, "acme.thoughtspot.cloud", "acme.thoughtspot.cloud"},
		{hostOf, "https://acme.thoughtspot.cloud/#/pinboard/42", "acme.thoughtspot.cloud"},
		{hostOf, "metabase.acme.com/", "metabase.acme.com"},
		{trimTrailingSlash, "https://acme.acryl.io/gms//", "https://acme.acryl.io/gms"},
		{dataHubDomain, " marketing ", "urn:li:domain:marketing"},
		{dataHubDomain, "urn:li:domain:abc", "urn:li:domain:abc"},
		{dataHubDomain, "", ""},
	} {
		if got := tc.fn(tc.in); got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.in, got, tc.want)
		}
	}
	for in, want := range map[string]string{"short": "****", "fivetran-key-1234": "****1234"} {
		if got := secretHint(in); got != want {
			t.Errorf("secretHint(%q) = %q, want %q", in, got, want)
		}
	}
}
