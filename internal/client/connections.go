package client

import (
	"context"
	"fmt"
)

// Connection scopes: who uses a warehouse connection.
const (
	ScopeScheduler         = "SCHEDULER"
	ScopeAgent             = "AGENT"
	ScopeDevelopmentShared = "DEVELOPMENT_SHARED"
	ScopeCost              = "COST"
)

// DefaultConnectionID is the id of an environment's first connection, and of every COST
// connection.
const DefaultConnectionID = "default"

// ScopeHasEnvironment reports whether connections of scope belong to an environment.
func ScopeHasEnvironment(scope string) bool {
	return scope == ScopeScheduler || scope == ScopeAgent
}

// warehouseConnectionFields selects what WAREHOUSE_CONNECTION_FIELDS selects in the SDK.
// The connectionType fields of BigQuery and DuckDB settings have different enum types, so
// they are read under aliases.
const warehouseConnectionFields = `
	scope
	environment {` + linkFields + `}
	connectionId
	type
	isDefault
	name
	targetName
	threads
	updatedAt
	settings {
		__typename
		... on SnowflakeConnectionSettings {
			account role database warehouse schema username useKeyPairAuth useSso clientId
			hasPassword hasPrivateKey hasPrivateKeyPassphrase hasClientSecret hasProfile
		}
		... on BigQueryConnectionSettings {
			bigqueryConnectionType: connectionType
			location datasetName executionProject projectId clientId costGcsBucketName
			costProjectIds hasServiceAccountJson hasClientSecret hasProfile
		}
		... on DatabricksConnectionSettings {
			host httpPath catalog schema hasToken hasProfile
		}
		... on RedshiftConnectionSettings {
			hostName port database schema username hasPassword hasProfile
		}
		... on DuckDbConnectionSettings {
			duckdbConnectionType: connectionType
			schema hasProfile
		}
		... on FireboltConnectionSettings {
			hostName accountName database engineName schema username hasPassword hasProfile
		}
		... on ProfileConnectionSettings {
			warehouseType schema hasProfile
		}
	}
`

var warehouseConnectionLinks = []string{"environment"}

// WarehouseConnection is a warehouse connection. Settings holds the warehouse settings as
// the API returns them, keyed by GraphQL name, with connectionType under its own name.
// Secrets are never returned: a has<Secret> flag says whether each is set.
type WarehouseConnection struct {
	Scope        string         `json:"scope"`
	Environment  *Link          `json:"environment"`
	ConnectionID string         `json:"connectionId"`
	Type         string         `json:"type"`
	IsDefault    *bool          `json:"isDefault"`
	Name         *string        `json:"name"`
	TargetName   *string        `json:"targetName"`
	Threads      *int64         `json:"threads"`
	UpdatedAt    *string        `json:"updatedAt"`
	Settings     map[string]any `json:"settings"`
}

// EnvironmentSlug is the slug of the connection's environment; empty for a workspace-level
// connection.
func (w *WarehouseConnection) EnvironmentSlug() string {
	if w.Environment == nil {
		return ""
	}
	return w.Environment.Slug
}

func (w *WarehouseConnection) normalize() {
	for _, alias := range []string{"bigqueryConnectionType", "duckdbConnectionType"} {
		if v, ok := w.Settings[alias]; ok {
			w.Settings["connectionType"] = v
			delete(w.Settings, alias)
		}
	}
}

// ConnectionKey names a connection: its scope, its environment (for SCHEDULER and AGENT)
// and its id within the environment.
type ConnectionKey struct {
	Scope           string
	EnvironmentSlug string
	ConnectionID    string
}

func (k ConnectionKey) input() map[string]any {
	input := map[string]any{"scope": k.Scope, "connectionId": k.ConnectionID}
	if k.EnvironmentSlug != "" {
		input["environmentSlug"] = k.EnvironmentSlug
	}
	return input
}

// ListWarehouseConnections reads a workspace's connections, of scope when not empty.
func (c *Client) ListWarehouseConnections(ctx context.Context, workspaceUID, scope string) ([]WarehouseConnection, error) {
	query := `
		query adminWarehouseConnections($workspaceUid: String, $scope: ConnectionScope, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				warehouseConnections(scope: $scope, first: $first, after: $after) {
					edges {
						node {` + warehouseConnectionFields + `}
					}` + connectionFields + `
				}
			}
		}`
	connections, err := collect(ctx, func(ctx context.Context, after *string) (*Connection[WarehouseConnection], error) {
		var data struct {
			Workspace *struct {
				WarehouseConnections *Connection[WarehouseConnection] `json:"warehouseConnections"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query: query,
			Variables: map[string]any{
				"workspaceUid": nullable(workspaceUID),
				"scope":        nullable(scope),
				"first":        MaxPageSize,
				"after":        after,
			},
			WorkspaceUID: workspaceUID,
			LinkedFields: warehouseConnectionLinks,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.WarehouseConnections, nil
	})
	for i := range connections {
		connections[i].normalize()
	}
	return connections, err
}

// GetWarehouseConnection finds a connection by its key; nil when the workspace has none.
func (c *Client) GetWarehouseConnection(ctx context.Context, workspaceUID string, key ConnectionKey) (*WarehouseConnection, error) {
	connections, err := c.ListWarehouseConnections(ctx, workspaceUID, key.Scope)
	if err != nil {
		return nil, err
	}
	for i := range connections {
		if connections[i].ConnectionID == key.ConnectionID && connections[i].EnvironmentSlug() == key.EnvironmentSlug {
			return &connections[i], nil
		}
	}
	return nil, nil
}

// WarehouseConnectionInput creates or updates a connection. Adapter holds exactly one
// warehouse's settings, keyed by its GraphQL field: {"duckdb": {...}}.
type WarehouseConnectionInput struct {
	Key        ConnectionKey
	Name       *string
	TargetName *string
	Threads    *int64
	Adapter    map[string]any
}

func (in WarehouseConnectionInput) body() map[string]any {
	body := in.Key.input()
	if in.Name != nil {
		body["name"] = *in.Name
	}
	if in.TargetName != nil {
		body["targetName"] = *in.TargetName
	}
	if in.Threads != nil {
		body["threads"] = *in.Threads
	}
	body["adapter"] = in.Adapter
	return body
}

// CreateWarehouseConnection tests a connection, then saves it. Creating one that exists with
// the same settings returns it; with other settings it is a CONFLICT.
func (c *Client) CreateWarehouseConnection(ctx context.Context, workspaceUID string, input WarehouseConnectionInput) (*WarehouseConnection, error) {
	return c.saveWarehouseConnection(ctx, workspaceUID, "createWarehouseConnection", input.body())
}

// UpdateWarehouseConnection tests a connection's new settings, then saves them. The adapter
// replaces the warehouse settings; a secret left out keeps its stored value.
func (c *Client) UpdateWarehouseConnection(ctx context.Context, workspaceUID string, input WarehouseConnectionInput) (*WarehouseConnection, error) {
	return c.saveWarehouseConnection(ctx, workspaceUID, "updateWarehouseConnection", input.body())
}

// SetDefaultWarehouseConnection makes a connection its environment's default.
func (c *Client) SetDefaultWarehouseConnection(ctx context.Context, workspaceUID string, key ConnectionKey) (*WarehouseConnection, error) {
	return c.saveWarehouseConnection(ctx, workspaceUID, "setDefaultWarehouseConnection", key.input())
}

// DeleteWarehouseConnection deletes a connection. Deleting it again is not an error. An
// environment's default can't be deleted while the environment has other connections.
func (c *Client) DeleteWarehouseConnection(ctx context.Context, workspaceUID string, key ConnectionKey) error {
	var data struct {
		DeleteWarehouseConnection *struct {
			DeletedConnectionID string `json:"deletedConnectionId"`
		} `json:"deleteWarehouseConnection"`
	}
	return c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteWarehouseConnection($input: DeleteWarehouseConnectionInput!) {
				deleteWarehouseConnection(input: $input) { deletedConnectionId }
			}`,
		Variables:    map[string]any{"input": key.input()},
		WorkspaceUID: workspaceUID,
	}, &data)
}

func (c *Client) saveWarehouseConnection(ctx context.Context, workspaceUID, mutation string, input map[string]any) (*WarehouseConnection, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				warehouseConnection {%[3]s}
			}
		}`, upperFirst(mutation), mutation, warehouseConnectionFields)
	var data map[string]*struct {
		WarehouseConnection *WarehouseConnection `json:"warehouseConnection"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
		LinkedFields: warehouseConnectionLinks,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].WarehouseConnection == nil {
		return nil, fmt.Errorf("the API returned no warehouse connection for %s", mutation)
	}
	conn := data[mutation].WarehouseConnection
	conn.normalize()
	return conn, nil
}
