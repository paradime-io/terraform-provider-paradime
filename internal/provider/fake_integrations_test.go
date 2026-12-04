package provider

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's credential-based integrations. Their rules follow
// business_logic/external_api/admin/integrations.py and core/integration/credentials/ in
// the backend: credentials are tested before they are saved, a secret left out keeps the
// saved one unless an endpoint setting changes, and the same input again saves nothing.
//
// The fake's integrations refuse any value containing "refused", as the integration would
// refuse bad credentials.

type fakeIntegration struct {
	// Settings holds the non-secret settings as saved, Secrets the secrets, by GraphQL name.
	Settings  map[string]any
	Secrets   map[string]string
	UpdatedAt string
}

// fakeIntegrations returns ws's connected integrations, by IntegrationName.
func fakeIntegrations(ws *fakeWorkspace) map[string]*fakeIntegration {
	return extState(ws, "integrations", func() map[string]*fakeIntegration { return map[string]*fakeIntegration{} })
}

// fakeIntegrationSaves counts the saves, to name each save's updatedAt.
var fakeIntegrationSaves int

func init() {
	// The examples read their secrets from variables.
	for name, value := range map[string]string{
		"TF_VAR_looker_client_secret": "looker-secret",
		"TF_VAR_datadog_api_key":      "datadog-api-key",
		"TF_VAR_datadog_app_key":      "datadog-app-key",
		"TF_VAR_tableau_pat_secret":   "tableau-secret",
		"TF_VAR_pagerduty_api_key":    "pagerduty-key",
	} {
		if os.Getenv(name) == "" {
			_ = os.Setenv(name, value)
		}
	}

	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, func(f *fakeAPI, ws *fakeWorkspace, op string, variables map[string]any) (any, *fakeError, bool) {
		input, _ := variables["input"].(map[string]any)
		switch op {
		case "adminIntegrations":
			edges := []any{}
			for _, spec := range fakeIntegrationsByEnum() {
				edges = append(edges, map[string]any{"node": fakeIntegrationNode(ws, spec)})
			}
			return map[string]any{"workspace": map[string]any{"integrations": map[string]any{
				"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
			}}}, nil, true
		case "adminSetIntegration", "adminTestIntegration":
			config, _ := input["config"].(map[string]any)
			spec, complete, ferr := fakeCheckIntegration(ws, config)
			if ferr != nil {
				return nil, ferr, true
			}
			if op == "adminTestIntegration" {
				return map[string]any{"testIntegration": map[string]any{"name": spec.enum, "testedAt": "2026-12-04T10:00:00+00:00"}}, nil, true
			}
			saved := fakeIntegrations(ws)[spec.enum]
			if saved == nil || fmt.Sprint(saved.Settings) != fmt.Sprint(complete.Settings) || fmt.Sprint(saved.Secrets) != fmt.Sprint(complete.Secrets) {
				fakeIntegrationSaves++
				complete.UpdatedAt = fmt.Sprintf("2026-12-04T10:%02d:00", fakeIntegrationSaves%60)
				fakeIntegrations(ws)[spec.enum] = complete
			}
			return map[string]any{"setIntegration": map[string]any{"integration": fakeIntegrationNode(ws, *spec)}}, nil, true
		case "adminDisconnectIntegration":
			name, _ := input["name"].(string)
			spec := integrationNamed(name)
			if spec == nil || spec.enum != name {
				return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("No integration %q.", name)}, true
			}
			delete(fakeIntegrations(ws), name)
			return map[string]any{"disconnectIntegration": map[string]any{"integration": fakeIntegrationNode(ws, *spec)}}, nil, true
		}
		return nil, nil, false
	})
}

func fakeIntegrationsByEnum() []integrationSpec {
	specs := append([]integrationSpec(nil), integrationSpecs...)
	sort.Slice(specs, func(i, j int) bool { return specs[i].enum < specs[j].enum })
	return specs
}

// fakeCheckIntegration validates and tests config as _checked does in the backend, and
// returns the complete credentials, with omitted secrets kept from the saved ones.
func fakeCheckIntegration(ws *fakeWorkspace, config map[string]any) (*integrationSpec, *fakeIntegration, *fakeError) {
	if len(config) != 1 {
		return nil, nil, &fakeError{client.CodeValidationFailed, "Set exactly one of: looker, fivetran, datadog, tableau, power_bi, datahub, sigma, thoughtspot, lightdash, omni, metabase, airbyte, hightouch, new_relic, pagerduty, incident_io, rootly."}
	}
	var spec *integrationSpec
	var raw map[string]any
	for key, value := range config {
		for i := range integrationSpecs {
			if integrationSpecs[i].gql == key {
				spec = &integrationSpecs[i]
			}
		}
		raw, _ = value.(map[string]any)
	}
	if spec == nil {
		return nil, nil, &fakeError{client.CodeValidationFailed, "Unknown integration."}
	}
	invalid := func(field, message string) *fakeError {
		return &fakeError{client.CodeValidationFailed, fmt.Sprintf("%s (field: input.config.%s.%s)", message, spec.gql, field)}
	}
	saved := fakeIntegrations(ws)[spec.enum]
	complete := &fakeIntegration{Settings: map[string]any{}, Secrets: map[string]string{}}
	var omitted []string
	endpointChanged := false
	for _, f := range spec.fields {
		value, given := raw[f.gql]
		if f.required && !given {
			return nil, nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("Field '%s' of required type was not provided.", f.gql)}
		}
		switch {
		case f.secret:
			s, _ := value.(string)
			switch {
			case !given:
				omitted = append(omitted, f.gql)
				if saved == nil || saved.Secrets[f.gql] == "" {
					return nil, nil, invalid(f.gql, "This secret is required: none is saved.")
				}
				complete.Secrets[f.gql] = saved.Secrets[f.gql]
			case s == "":
				return nil, nil, invalid(f.gql, "This secret can't be empty.")
			case strings.HasPrefix(s, "arn:aws:secretsmanager:"):
				return nil, nil, invalid(f.gql, "This integration reads its credentials as values; external-secret references are not resolved for it.")
			default:
				complete.Secrets[f.gql] = s
			}
		case f.kind == integrationStringSet:
			var ids []string
			list, _ := value.([]any)
			for _, v := range list {
				ids = append(ids, fmt.Sprint(v))
			}
			sort.Strings(ids)
			if f.required && len(ids) == 0 {
				return nil, nil, invalid(f.gql, "Select at least one Power BI workspace to import.")
			}
			out := make([]any, 0, len(ids))
			for _, id := range ids {
				out = append(out, id)
			}
			complete.Settings[f.gql] = out
		case given:
			s := normalized(f, fmt.Sprint(value))
			complete.Settings[f.gql] = s
			host := hostOf(s)
			if f.normalize != nil && (strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "10.") || host == "localhost") {
				return nil, nil, invalid(f.gql, "The URL resolves to a non-public address and cannot be fetched")
			}
			if f.normalize != nil && strings.Contains(host, ":") && !strings.HasSuffix(host, ":443") && f.name == "host" {
				return nil, nil, invalid(f.gql, "Give the host without a port: the integration is called on port 443.")
			}
		default:
			if f.normalize != nil {
				complete.Settings[f.gql] = ""
			}
		}
		if f.endpoint && saved != nil && fmt.Sprint(saved.Settings[f.gql]) != fmt.Sprint(complete.Settings[f.gql]) {
			endpointChanged = true
		}
	}
	if endpointChanged && len(omitted) > 0 {
		return nil, nil, invalid(omitted[0], "Send this secret again: the credentials point somewhere other than the saved ones.")
	}
	for k, v := range complete.Settings {
		if strings.Contains(fmt.Sprint(v), "refused") {
			return nil, nil, &fakeError{client.CodeConnectionTestFailed, fmt.Sprintf("%s refused the credentials (%s), or could not be reached.", spec.description, k)}
		}
	}
	for _, v := range complete.Secrets {
		if strings.Contains(v, "refused") {
			return nil, nil, &fakeError{client.CodeConnectionTestFailed, fmt.Sprintf("%s refused the credentials, or could not be reached.", spec.description)}
		}
	}
	return spec, complete, nil
}

// fakeIntegrationNode renders an integration as the API does.
func fakeIntegrationNode(ws *fakeWorkspace, spec integrationSpec) map[string]any {
	saved := fakeIntegrations(ws)[spec.enum]
	if saved == nil {
		return map[string]any{"name": spec.enum, "status": client.IntegrationNotConnected, "syncProgress": nil, "updatedAt": nil, "settings": nil}
	}
	settings := map[string]any{"__typename": fakeSettingsTypename(spec)}
	for _, f := range spec.fields {
		switch {
		case f.secret:
			settings[f.has] = saved.Secrets[f.gql] != ""
		case f.hint != "":
			settings[f.hint] = secretHint(fmt.Sprint(saved.Settings[f.gql]))
		default:
			settings[f.gql] = saved.Settings[f.gql]
		}
	}
	return map[string]any{"name": spec.enum, "status": client.IntegrationConnected, "syncProgress": nil, "updatedAt": saved.UpdatedAt, "settings": settings}
}

func fakeSettingsTypename(spec integrationSpec) string {
	return map[string]string{
		"looker": "LookerSettings", "fivetran": "FivetranSettings", "datadog": "DatadogSettings",
		"tableau": "TableauSettings", "powerBi": "PowerBiSettings", "datahub": "DataHubSettings",
		"sigma": "SigmaSettings", "thoughtspot": "ThoughtSpotSettings", "lightdash": "LightdashSettings",
		"omni": "OmniSettings", "metabase": "MetabaseSettings", "airbyte": "AirbyteSettings",
		"hightouch": "HightouchSettings", "newRelic": "NewRelicSettings", "pagerduty": "PagerDutySettings",
		"incidentIo": "IncidentIoSettings", "rootly": "RootlySettings",
	}[spec.gql]
}
