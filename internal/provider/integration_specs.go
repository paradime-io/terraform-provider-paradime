package provider

import (
	"net/url"
	"strings"
)

// The credential-based integrations: one attribute per integration, each an object of the
// integration's fields. The table follows IntegrationConfigInput and the *Settings types
// of the Admin API (gql/admin_api/integrations.py in the backend), and the normalization
// and endpoint rules of core/integration/credentials/<integration>.py.

type integrationFieldKind int

const (
	integrationString integrationFieldKind = iota
	integrationStringSet
)

type integrationField struct {
	// name is the Terraform attribute; gql the field of the input and, unless setting
	// says otherwise, of the settings.
	name, gql string
	kind      integrationFieldKind
	// required fields are non-null in the input.
	required bool
	// secret fields are write-only: the settings return only has, a flag that says whether
	// one is saved.
	secret bool
	has    string
	// hint is the settings field that returns the last characters of a credential that is
	// not a secret in the input but is never returned, such as Fivetran's API key.
	hint string
	// endpoint fields say where the credentials point: Paradime refuses to change one
	// without the secrets sent again.
	endpoint bool
	// normalize returns the value as Paradime saves it.
	normalize func(string) string
	// values are the allowed values of an enum.
	values      []string
	description string
}

type integrationSpec struct {
	// name is the Terraform attribute; gql the field of IntegrationConfigInput; enum the
	// IntegrationName value.
	name, gql, enum string
	description     string
	fields          []integrationField
}

const integrationSecretNote = " Write-only in Paradime: Terraform keeps the value you set, and shows a change only when Paradime reports none saved. Left out, Paradime keeps the saved one, unless an endpoint setting changes. Paradime refuses an empty value and external-secret references."

func integrationEndpoint(name, gql, description string, normalize func(string) string) integrationField {
	return integrationField{name: name, gql: gql, required: true, endpoint: true, normalize: normalize,
		description: description + " Changing it needs the secrets set in the configuration."}
}

func integrationEnum(name, gql, description string, values ...string) integrationField {
	return integrationField{name: name, gql: gql, required: true, endpoint: true, values: values,
		description: description + " Changing it needs the secrets set in the configuration."}
}

func integrationSecret(name, gql, has, description string) integrationField {
	return integrationField{name: name, gql: gql, secret: true, has: has, description: description + "." + integrationSecretNote}
}

var integrationSpecs = []integrationSpec{
	{
		name: "looker", gql: "looker", enum: "LOOKER",
		description: "Looker, through its API.",
		fields: []integrationField{
			integrationEndpoint("base_url", "baseUrl", "The Looker instance, such as `https://acme.cloud.looker.com`. Paradime adds `https://` when left out. It must resolve to a public address.", lookerBaseURL),
			integrationEndpoint("client_id", "clientId", "The API client id.", nil),
			integrationSecret("client_secret", "clientSecret", "hasClientSecret", "The API client secret"),
		},
	},
	{
		name: "fivetran", gql: "fivetran", enum: "FIVETRAN",
		description: "Fivetran.",
		fields: []integrationField{
			{
				name: "api_key", gql: "apiKey", required: true, endpoint: true, hint: "apiKeyHint",
				description: "The API key. Paradime returns only its last characters: Terraform shows a change when they differ from this value's. Changing it needs `api_secret` set in the configuration.",
			},
			integrationSecret("api_secret", "apiSecret", "hasApiSecret", "The API secret"),
		},
	},
	{
		name: "datadog", gql: "datadog", enum: "DATADOG",
		description: "Datadog.",
		fields: []integrationField{
			integrationEnum("site", "site", "The Datadog site of the account: `US1`, `US3`, `US5`, `EU`, `AP1`, `AP2` or `US1_FED`.",
				"US1", "US3", "US5", "EU", "AP1", "AP2", "US1_FED"),
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
			integrationSecret("application_key", "applicationKey", "hasApplicationKey", "The application key"),
		},
	},
	{
		name: "tableau", gql: "tableau", enum: "TABLEAU",
		description: "Tableau, through a personal access token.",
		fields: []integrationField{
			integrationEndpoint("url", "url", "The Tableau site URL, such as `https://prod-uk-a.online.tableau.com/#/site/acme`. Paradime saves it as `https://<host>/#/site/<site>/home`. It must resolve to a public address.", tableauSiteURL),
			integrationEndpoint("pat_name", "patName", "The personal access token name.", nil),
			integrationSecret("pat_secret", "patSecret", "hasPatSecret", "The personal access token secret"),
			{
				name: "project_ids", gql: "projectIds", kind: integrationStringSet,
				description: "The ids of the projects to import. Left out or empty, every project is imported. Paradime refuses an id that is not on the site.",
			},
		},
	},
	{
		name: "power_bi", gql: "powerBi", enum: "POWER_BI",
		description: "Power BI, through a service principal.",
		fields: []integrationField{
			integrationEndpoint("tenant_id", "tenantId", "The Microsoft Entra tenant: its GUID or a domain name, such as `acme.onmicrosoft.com`.", strings.TrimSpace),
			integrationEndpoint("client_id", "clientId", "The service principal's client id.", nil),
			integrationSecret("client_secret", "clientSecret", "hasClientSecret", "The service principal's client secret"),
			{
				name: "workspace_ids", gql: "workspaceIds", kind: integrationStringSet, required: true,
				description: "The ids of the Power BI workspaces to import, at least one. Paradime refuses an id the service principal doesn't reach.",
			},
		},
	},
	{
		name: "datahub", gql: "datahub", enum: "DATAHUB",
		description: "DataHub, through a personal access token.",
		fields: []integrationField{
			integrationEndpoint("gms_url", "gmsUrl", "The DataHub GMS URL, such as `https://acme.acryl.io/gms`. It must resolve to a public address.", trimTrailingSlash),
			integrationSecret("pat_token", "patToken", "hasPatToken", "The personal access token"),
			{
				name: "domain", gql: "domain", normalize: dataHubDomain,
				description: "The DataHub domain assets are added to, as an id or a `urn:li:domain:` URN. Left out, none.",
			},
		},
	},
	{
		name: "sigma", gql: "sigma", enum: "SIGMA",
		description: "Sigma, through an API client.",
		fields: []integrationField{
			integrationEndpoint("host", "host", "The Sigma API host of the organization, such as `aws-api.sigmacomputing.com`. A URL is read for its host. It must resolve to a public address, on port 443.", hostOf),
			integrationEndpoint("client_id", "clientId", "The API client id.", nil),
			integrationSecret("client_secret", "clientSecret", "hasClientSecret", "The API client secret"),
		},
	},
	{
		name: "thoughtspot", gql: "thoughtspot", enum: "THOUGHTSPOT",
		description: "ThoughtSpot, through a user's username and password.",
		fields: []integrationField{
			integrationEndpoint("host", "host", "The ThoughtSpot instance host, such as `acme.thoughtspot.cloud`. A URL is read for its host. It must resolve to a public address, on port 443.", hostOf),
			integrationEndpoint("username", "username", "The ThoughtSpot username.", nil),
			integrationSecret("password", "password", "hasPassword", "The ThoughtSpot password"),
		},
	},
	{
		name: "lightdash", gql: "lightdash", enum: "LIGHTDASH",
		description: "Lightdash, through an API token.",
		fields: []integrationField{
			integrationEndpoint("instance_url", "instanceUrl", "The Lightdash instance URL, such as `https://app.lightdash.cloud`. It must resolve to a public address.", trimTrailingSlash),
			integrationSecret("api_token", "apiToken", "hasApiToken", "The personal access token"),
		},
	},
	{
		name: "omni", gql: "omni", enum: "OMNI",
		description: "Omni, through an API key.",
		fields: []integrationField{
			integrationEndpoint("host", "host", "The Omni instance host, such as `acme.omniapp.co`. A URL is read for its host. It must resolve to a public address, on port 443.", hostOf),
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
		},
	},
	{
		name: "metabase", gql: "metabase", enum: "METABASE",
		description: "Metabase, through an API key.",
		fields: []integrationField{
			integrationEndpoint("host", "host", "The Metabase instance host, such as `metabase.acme.com`. A URL is read for its host. It must resolve to a public address, on port 443.", hostOf),
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
		},
	},
	{
		name: "airbyte", gql: "airbyte", enum: "AIRBYTE",
		description: "Airbyte Cloud, through an application client.",
		fields: []integrationField{
			integrationEndpoint("client_id", "clientId", "The application client id.", nil),
			integrationSecret("client_secret", "clientSecret", "hasClientSecret", "The application client secret"),
		},
	},
	{
		name: "hightouch", gql: "hightouch", enum: "HIGHTOUCH",
		description: "Hightouch, through an API key.",
		fields: []integrationField{
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
		},
	},
	{
		name: "new_relic", gql: "newRelic", enum: "NEW_RELIC",
		description: "New Relic, through a license key. Paradime saves the key without calling New Relic.",
		fields: []integrationField{
			integrationEndpoint("account_id", "accountId", "The New Relic account id.", nil),
			integrationSecret("api_key", "apiKey", "hasApiKey", "The license key"),
		},
	},
	{
		name: "pagerduty", gql: "pagerduty", enum: "PAGERDUTY",
		description: "PagerDuty, through a REST API key.",
		fields: []integrationField{
			integrationEnum("api_region", "apiRegion", "The PagerDuty service region of the account: `US` or `EU`.", "US", "EU"),
			integrationSecret("api_key", "apiKey", "hasApiKey", "The REST API key"),
		},
	},
	{
		name: "incident_io", gql: "incidentIo", enum: "INCIDENT_IO",
		description: "incident.io, through an API key.",
		fields: []integrationField{
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
		},
	},
	{
		name: "rootly", gql: "rootly", enum: "ROOTLY",
		description: "Rootly, through an API key. Paradime saves the key without calling Rootly.",
		fields: []integrationField{
			integrationSecret("api_key", "apiKey", "hasApiKey", "The API key"),
		},
	},
}

// integrationNamed returns the integration whose Terraform name or IntegrationName is name,
// case aside; nil for none.
func integrationNamed(name string) *integrationSpec {
	for i := range integrationSpecs {
		if strings.EqualFold(integrationSpecs[i].name, name) || strings.EqualFold(integrationSpecs[i].enum, name) {
			return &integrationSpecs[i]
		}
	}
	return nil
}

// lookerBaseURL is looker_base_url in the backend: the value with `https://` added when it
// doesn't start with `http`.
func lookerBaseURL(value string) string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "http") {
		return "https://" + value
	}
	return value
}

// tableauSiteURL is how the backend saves a Tableau site URL: its host and site name
// (core/tableau/url.py).
func tableauSiteURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" {
		return value
	}
	site := ""
	if parts := strings.Split(u.Fragment, "/"); len(parts) > 2 && parts[0] == "" && parts[1] == "site" {
		site = parts[2]
	}
	return "https://" + u.Host + "/#/site/" + site + "/home"
}

// hostOf is get_host_from_user_input in the backend: the host of a URL, or of a host with
// `https://` added.
func hostOf(value string) string {
	raw := value
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return value
	}
	return u.Host
}

func trimTrailingSlash(value string) string {
	return strings.TrimRight(value, "/")
}

// dataHubDomain is normalize_domain_urn in the backend: a bare domain id as its URN.
func dataHubDomain(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "urn:li:domain:") {
		return value
	}
	return "urn:li:domain:" + value
}
