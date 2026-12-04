package client

import (
	"context"
	"fmt"
)

// Integration statuses.
const (
	IntegrationNotConnected = "NOT_CONNECTED"
	IntegrationConnected    = "CONNECTED"
	IntegrationSyncing      = "SYNCING"
)

// integrationFields selects what WORKSPACE_INTEGRATION_FIELDS selects in the SDK
// (paradime/apis/admin/integrations/types.py).
const integrationFields = `
	name
	status
	syncProgress
	updatedAt
	settings {
		__typename
		... on LookerSettings { baseUrl clientId hasClientSecret }
		... on FivetranSettings { apiKeyHint hasApiSecret }
		... on DatadogSettings { site hasApiKey hasApplicationKey }
		... on TableauSettings { url patName hasPatSecret projectIds }
		... on PowerBiSettings { tenantId clientId hasClientSecret workspaceIds }
		... on DataHubSettings { gmsUrl domain hasPatToken }
		... on SigmaSettings { host clientId hasClientSecret }
		... on ThoughtSpotSettings { host username hasPassword }
		... on LightdashSettings { instanceUrl hasApiToken }
		... on OmniSettings { host hasApiKey }
		... on MetabaseSettings { host hasApiKey }
		... on AirbyteSettings { clientId hasClientSecret }
		... on HightouchSettings { hasApiKey }
		... on NewRelicSettings { accountId hasApiKey }
		... on PagerDutySettings { apiRegion hasApiKey }
		... on IncidentIoSettings { hasApiKey }
		... on RootlySettings { hasApiKey }
	}
`

// Integration is a credential-based integration of a workspace, such as Looker or
// Fivetran. Settings holds its saved settings by GraphQL name; secrets are never returned:
// a has<Secret> flag, or a hint, says whether each is saved. Settings is nil when the
// integration is not connected.
type Integration struct {
	// Name is the IntegrationName enum value, such as LOOKER or POWER_BI.
	Name         string         `json:"name"`
	Status       string         `json:"status"`
	SyncProgress *float64       `json:"syncProgress"`
	UpdatedAt    *string        `json:"updatedAt"`
	Settings     map[string]any `json:"settings"`
}

// Connected reports whether the integration has credentials saved.
func (i *Integration) Connected() bool {
	return i.Status != IntegrationNotConnected
}

// ListIntegrations reads every credential-based integration of a workspace, connected or
// not, ordered by name.
func (c *Client) ListIntegrations(ctx context.Context, workspaceUID string) ([]Integration, error) {
	query := `
		query adminIntegrations($workspaceUid: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				integrations(first: $first, after: $after) {
					edges {
						node {` + integrationFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[Integration], error) {
		var data struct {
			Workspace *struct {
				Integrations *Connection[Integration] `json:"integrations"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query: query,
			Variables: map[string]any{
				"workspaceUid": nullable(workspaceUID),
				"first":        MaxPageSize,
				"after":        after,
			},
			WorkspaceUID: workspaceUID,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.Integrations, nil
	})
}

// GetIntegration reads one integration by its IntegrationName, such as LOOKER; nil when the
// API lists none by that name.
func (c *Client) GetIntegration(ctx context.Context, workspaceUID, name string) (*Integration, error) {
	integrations, err := c.ListIntegrations(ctx, workspaceUID)
	if err != nil {
		return nil, err
	}
	for i := range integrations {
		if integrations[i].Name == name {
			return &integrations[i], nil
		}
	}
	return nil, nil
}

// SetIntegration tests credentials, then saves them. Config holds exactly one
// integration's settings, keyed by its field of IntegrationConfigInput: {"looker": {...}}.
// A secret left out keeps the saved one, unless an endpoint setting, such as the host,
// changes. Refused credentials are CONNECTION_TEST_FAILED and save nothing; credentials
// equal to the saved ones are tested and not saved again.
func (c *Client) SetIntegration(ctx context.Context, workspaceUID string, config map[string]any) (*Integration, error) {
	return c.mutateIntegration(ctx, workspaceUID, "setIntegration", map[string]any{"config": config})
}

// DisconnectIntegration clears an integration's credentials. Disconnecting it again is not
// an error.
func (c *Client) DisconnectIntegration(ctx context.Context, workspaceUID, name string) (*Integration, error) {
	return c.mutateIntegration(ctx, workspaceUID, "disconnectIntegration", map[string]any{"name": name})
}

// IntegrationTest is the result of a passed TestIntegration.
type IntegrationTest struct {
	Name     string `json:"name"`
	TestedAt string `json:"testedAt"`
}

// TestIntegration tests credentials without saving them. Secrets left out are taken from
// the saved ones. Refused credentials are CONNECTION_TEST_FAILED.
func (c *Client) TestIntegration(ctx context.Context, workspaceUID string, config map[string]any) (*IntegrationTest, error) {
	var data struct {
		TestIntegration *IntegrationTest `json:"testIntegration"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminTestIntegration($input: TestIntegrationInput!) {
				testIntegration(input: $input) { name testedAt }
			}`,
		Variables:    map[string]any{"input": map[string]any{"config": config}},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.TestIntegration == nil {
		return nil, fmt.Errorf("the API returned no result for testIntegration")
	}
	return data.TestIntegration, nil
}

func (c *Client) mutateIntegration(ctx context.Context, workspaceUID, mutation string, input map[string]any) (*Integration, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				integration {%[3]s}
			}
		}`, upperFirst(mutation), mutation, integrationFields)
	var data map[string]*struct {
		Integration *Integration `json:"integration"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].Integration == nil {
		return nil, fmt.Errorf("the API returned no integration for %s", mutation)
	}
	return data[mutation].Integration, nil
}
