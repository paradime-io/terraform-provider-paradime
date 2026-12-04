package client

import (
	"context"
	"fmt"
)

// External secret managers, by their name in the API.
const (
	SecretsProviderAWS   = "AWS"
	SecretsProviderAzure = "AZURE"
	SecretsProviderGCP   = "GCP"
)

const externalSecretsProviderFields = `
	name
	lastValidatedAt
	settings {
		__typename
		... on AwsSecretsManagerSettings {
			accessKeyIdHint
			roleArn
			region
			hasSecretAccessKey
		}
		... on AzureKeyVaultSettings {
			tenantId
			clientId
			defaultVaultUrl
			hasClientSecret
		}
		... on GcpSecretManagerSettings {
			defaultProject
			hasServiceAccountJson
		}
	}
`

// ExternalSecretsProviderSettings is a secret manager's saved settings: the fields of its
// provider are set. Secrets are never returned: a has<Secret> flag says whether each is
// saved, and the AWS access key id shows only as a hint of its last characters.
type ExternalSecretsProviderSettings struct {
	TypeName string `json:"__typename"`

	AccessKeyIDHint    *string `json:"accessKeyIdHint"`
	RoleARN            *string `json:"roleArn"`
	Region             *string `json:"region"`
	HasSecretAccessKey *bool   `json:"hasSecretAccessKey"`

	TenantID        *string `json:"tenantId"`
	ClientID        *string `json:"clientId"`
	DefaultVaultURL *string `json:"defaultVaultUrl"`
	HasClientSecret *bool   `json:"hasClientSecret"`

	DefaultProject        *string `json:"defaultProject"`
	HasServiceAccountJSON *bool   `json:"hasServiceAccountJson"`
}

// ExternalSecretsProvider is a secret manager a workspace reads secrets from.
type ExternalSecretsProvider struct {
	Name string `json:"name"`
	// LastValidatedAt is when a test reference was last read with the saved settings; nil
	// when they were saved without one.
	LastValidatedAt *string                          `json:"lastValidatedAt"`
	Settings        *ExternalSecretsProviderSettings `json:"settings"`
}

// SecretHint is how Paradime shows a secret it keeps: its last four characters, masked, or
// only the mask for a value of 8 characters or fewer (secret_hint in the backend).
func SecretHint(value string) string {
	if len(value) > 8 {
		return "****" + value[len(value)-4:]
	}
	return "****"
}

// ListExternalSecretsProviders reads a workspace's secret managers, ordered by name.
// PLAN_UPGRADE_REQUIRED when external secret managers are not enabled for the account.
func (c *Client) ListExternalSecretsProviders(ctx context.Context, workspaceUID string) ([]ExternalSecretsProvider, error) {
	query := `
		query adminExternalSecretsProviders($workspaceUid: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				externalSecretsProviders(first: $first, after: $after) {
					edges {
						node {` + externalSecretsProviderFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[ExternalSecretsProvider], error) {
		var data struct {
			Workspace *struct {
				ExternalSecretsProviders *Connection[ExternalSecretsProvider] `json:"externalSecretsProviders"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query:        query,
			Variables:    map[string]any{"workspaceUid": nullable(workspaceUID), "first": MaxPageSize, "after": after},
			WorkspaceUID: workspaceUID,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.ExternalSecretsProviders, nil
	})
}

// GetExternalSecretsProvider reads one of a workspace's secret managers; nil when it has
// none of that name.
func (c *Client) GetExternalSecretsProvider(ctx context.Context, workspaceUID, name string) (*ExternalSecretsProvider, error) {
	providers, err := c.ListExternalSecretsProviders(ctx, workspaceUID)
	if err != nil {
		return nil, err
	}
	for i := range providers {
		if providers[i].Name == name {
			return &providers[i], nil
		}
	}
	return nil, nil
}

// SetExternalSecretsProvider saves a secret manager's credentials, replacing the saved ones.
// provider holds one provider's input, keyed by "aws", "azure" or "gcp"; a secret left out
// keeps the saved one. With a testReference, Paradime reads it with the new credentials
// first: a failed read is CONNECTION_TEST_FAILED and saves nothing.
func (c *Client) SetExternalSecretsProvider(ctx context.Context, workspaceUID string, provider map[string]any, testReference *string) (*ExternalSecretsProvider, error) {
	input := map[string]any{"provider": provider}
	if testReference != nil {
		input["testReference"] = *testReference
	}
	var data struct {
		SetExternalSecretsProvider *struct {
			Provider *ExternalSecretsProvider `json:"provider"`
		} `json:"setExternalSecretsProvider"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminSetExternalSecretsProvider($input: SetExternalSecretsProviderInput!) {
				setExternalSecretsProvider(input: $input) {
					provider {` + externalSecretsProviderFields + `}
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.SetExternalSecretsProvider == nil || data.SetExternalSecretsProvider.Provider == nil {
		return nil, fmt.Errorf("the API returned no provider for setExternalSecretsProvider")
	}
	return data.SetExternalSecretsProvider.Provider, nil
}

// DeleteExternalSecretsProvider removes a secret manager's saved settings. Removing it again
// is not an error.
func (c *Client) DeleteExternalSecretsProvider(ctx context.Context, workspaceUID, name string) error {
	return c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteExternalSecretsProvider($input: DeleteExternalSecretsProviderInput!) {
				deleteExternalSecretsProvider(input: $input) {
					name
				}
			}`,
		Variables:    map[string]any{"input": map[string]any{"name": name}},
		WorkspaceUID: workspaceUID,
	}, nil)
}
