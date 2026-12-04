package client

import (
	"context"
	"fmt"
	"time"
)

// CapabilityGroupManageWorkspaces is the capability group only company API keys can have.
const CapabilityGroupManageWorkspaces = "MANAGE_WORKSPACES"

// CapabilityGroups are the capability groups of ApiKeyCapabilityGroup, as the API names them.
// A company's plan, and the calling key, limit which it can give.
var CapabilityGroups = []string{
	"VIEW_AUDIT_LOGS", "MANAGE_BOLT_SCHEDULES", "MANAGE_BOLT_ADMIN", "METADATA_BOLT_SCHEDULES",
	"MANAGE_CATALOG", "VIEW_DISCOVERY_DATA", "MANAGE_DINOAI_AGENT", "MANAGE_DINOAI",
	"MANAGE_CUSTOM_INTEGRATIONS", "MANAGE_ENV_VARS", "REVEAL_ENV_VARS", "MANAGE_GIT", "MANAGE_USERS",
	"VIEW_USERS", "MANAGE_USERS_ADMIN", "VIEW_USERS_ADMIN", "VIEW_WORKSPACES", CapabilityGroupManageWorkspaces,
	"MANAGE_INTEGRATIONS", "MANAGE_EXTERNAL_SECRETS", "MANAGE_NOTIFICATIONS", "MANAGE_CONNECTIONS",
	"MANAGE_ENVIRONMENTS", "MANAGE_API_KEYS", "VIEW_USAGE",
}

const companyAPIKeyFields = `
	id
	name
	capabilities
	createdAt
	expiresAt
	revokedAt
	workspaces(first: 500) {
		edges {
			node {
				uid
			}
		}
	}
`

const apiKeyFields = `
	id
	name
	capabilities
	createdAt
	expiresAt
`

// CompanyAPIKey is a company API key. Its token is shown only when it is created.
type CompanyAPIKey struct {
	ID           string   `json:"id"`
	Name         *string  `json:"name"`
	Capabilities []string `json:"capabilities"`
	CreatedAt    *string  `json:"createdAt"`
	ExpiresAt    *string  `json:"expiresAt"`
	RevokedAt    *string  `json:"revokedAt"`
	Workspaces   *struct {
		Edges []struct {
			Node struct {
				UID string `json:"uid"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"workspaces"`
}

// WorkspaceUIDs are the uids of the workspaces the key reaches that the calling key reaches
// too, sorted.
func (k *CompanyAPIKey) WorkspaceUIDs() []string {
	uids := []string{}
	if k.Workspaces != nil {
		for _, edge := range k.Workspaces.Edges {
			uids = append(uids, edge.Node.UID)
		}
	}
	return uids
}

// APIKey is a workspace API key. Its token is shown only when it is created.
type APIKey struct {
	ID           string   `json:"id"`
	Name         *string  `json:"name"`
	Capabilities []string `json:"capabilities"`
	CreatedAt    *string  `json:"createdAt"`
	ExpiresAt    *string  `json:"expiresAt"`
}

// APIKeyInput creates an API key. ExpiresAt nil makes a key that never expires, which the
// API refuses when the calling key expires.
type APIKeyInput struct {
	Name             string
	CapabilityGroups []string
	// WorkspaceUIDs are the workspaces a company API key reaches; not sent for a workspace key.
	WorkspaceUIDs []string
	ExpiresAt     *time.Time
}

func (in APIKeyInput) variables(company bool) map[string]any {
	input := map[string]any{"name": in.Name, "capabilityGroups": in.CapabilityGroups}
	if company {
		input["workspaceUids"] = in.WorkspaceUIDs
	}
	if in.ExpiresAt != nil {
		input["expiresAt"] = in.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{"input": input}
}

// ListCompanyAPIKeys reads the company's active company API keys the calling key could
// revoke, oldest first. Needs a company token.
func (c *Client) ListCompanyAPIKeys(ctx context.Context) ([]CompanyAPIKey, error) {
	query := `
		query adminCompanyApiKeys($first: Int, $after: String) {
			companyApiKeys(first: $first, after: $after) {
				edges {
					node {` + companyAPIKeyFields + `}
				}` + connectionFields + `
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[CompanyAPIKey], error) {
		var data struct {
			Keys *Connection[CompanyAPIKey] `json:"companyApiKeys"`
		}
		err := c.Execute(ctx, Request{
			Query:       query,
			Variables:   map[string]any{"first": MaxPageSize, "after": after},
			AccountWide: true,
		}, &data)
		return data.Keys, err
	})
}

// GetCompanyAPIKey finds an active company API key by id; nil when there is none, as once
// it is revoked.
func (c *Client) GetCompanyAPIKey(ctx context.Context, id string) (*CompanyAPIKey, error) {
	keys, err := c.ListCompanyAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}
	return nil, nil
}

// CreateCompanyAPIKey creates a company API key and returns it with its token, which is
// never shown again. The key gets no more than the calling key.
func (c *Client) CreateCompanyAPIKey(ctx context.Context, input APIKeyInput) (*CompanyAPIKey, string, error) {
	var data struct {
		Created *struct {
			Key   *CompanyAPIKey `json:"companyApiKey"`
			Token string         `json:"token"`
		} `json:"createCompanyApiKey"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminCreateCompanyApiKey($input: CreateCompanyApiKeyInput!) {
				createCompanyApiKey(input: $input) {
					companyApiKey {` + companyAPIKeyFields + `}
					token
				}
			}`,
		Variables:   input.variables(true),
		AccountWide: true,
	}, &data)
	if err != nil {
		return nil, "", err
	}
	if data.Created == nil || data.Created.Key == nil {
		return nil, "", fmt.Errorf("the API returned no key for createCompanyApiKey")
	}
	return data.Created.Key, data.Created.Token, nil
}

// RevokeCompanyAPIKey revokes a company API key. Revoking it again is not an error.
func (c *Client) RevokeCompanyAPIKey(ctx context.Context, id string) error {
	return c.Execute(ctx, Request{
		Query: `
			mutation adminRevokeCompanyApiKey($input: RevokeCompanyApiKeyInput!) {
				revokeCompanyApiKey(input: $input) {
					companyApiKey {
						id
					}
				}
			}`,
		Variables:   map[string]any{"input": map[string]any{"id": id}},
		AccountWide: true,
	}, nil)
}

// ListAPIKeys reads a workspace's API keys that still work and that the calling key could
// revoke, oldest first. uid empty reads the key's workspace, or the one a company token
// targets. A workspace that no longer exists is NOT_FOUND.
func (c *Client) ListAPIKeys(ctx context.Context, uid string) ([]APIKey, error) {
	uid = c.Workspace(uid)
	query := `
		query adminApiKeys($workspaceUid: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				apiKeys(first: $first, after: $after) {
					edges {
						node {` + apiKeyFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[APIKey], error) {
		var data struct {
			Workspace *struct {
				APIKeys *Connection[APIKey] `json:"apiKeys"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query:       query,
			Variables:   map[string]any{"workspaceUid": nullable(uid), "first": MaxPageSize, "after": after},
			AccountWide: uid != "",
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.APIKeys, nil
	})
}

// GetAPIKey finds a workspace API key that still works by id; nil when there is none, as
// once it is revoked or expired.
func (c *Client) GetAPIKey(ctx context.Context, workspaceUID, id string) (*APIKey, error) {
	keys, err := c.ListAPIKeys(ctx, workspaceUID)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}
	return nil, nil
}

// CreateAPIKey creates a workspace API key and returns it with its token, which is never
// shown again. The key gets no more than the calling key.
func (c *Client) CreateAPIKey(ctx context.Context, workspaceUID string, input APIKeyInput) (*APIKey, string, error) {
	var data struct {
		Created *struct {
			Key   *APIKey `json:"apiKey"`
			Token string  `json:"token"`
		} `json:"createApiKey"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminCreateApiKey($input: CreateApiKeyInput!) {
				createApiKey(input: $input) {
					apiKey {` + apiKeyFields + `}
					token
				}
			}`,
		Variables:    input.variables(false),
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, "", err
	}
	if data.Created == nil || data.Created.Key == nil {
		return nil, "", fmt.Errorf("the API returned no key for createApiKey")
	}
	return data.Created.Key, data.Created.Token, nil
}

// RevokeAPIKey revokes a workspace API key. Revoking it again is not an error.
func (c *Client) RevokeAPIKey(ctx context.Context, workspaceUID, id string) error {
	return c.Execute(ctx, Request{
		Query: `
			mutation adminRevokeApiKey($input: RevokeApiKeyInput!) {
				revokeApiKey(input: $input) {
					apiKey {
						id
					}
				}
			}`,
		Variables:    map[string]any{"input": map[string]any{"id": id}},
		WorkspaceUID: workspaceUID,
	}, nil)
}

// apiTimeLayouts are the forms the API writes times in: RFC 3339, or, for the times API
// keys hold, UTC without an offset.
var apiTimeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"}

// ParseTime reads a time as the API writes it; one without an offset is UTC.
func ParseTime(s string) (time.Time, error) {
	for _, layout := range apiTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time the API writes", s)
}
