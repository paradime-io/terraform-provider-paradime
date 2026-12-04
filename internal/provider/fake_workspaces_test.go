package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's workspaces and warehouse connections. Their rules follow
// business_logic/external_api/admin/workspaces.py and warehouse_connections.py in the
// backend.

type fakeWorkspace struct {
	UID, Name, DbtVersion string
	PartialParsing        bool
	DefaultBranch         *string
	ScheduleBranch        *string
	Deleted               bool

	environments map[string]*fakeEnvironment
	deleted      map[string]*fakeEnvironment
	connections  map[string]*fakeConnection
	// ext holds the state of other parts of the API, by a key each part picks.
	ext map[string]any
}

// Extension point for the parts of the fake added in their own files: register a handler
// from an init function. A handler answers the operations it knows, with handled true, and
// leaves the rest.
var (
	// fakeAccountHandlers run before a workspace is picked, for account-wide operations;
	// header is the X-Paradime-Workspace header.
	fakeAccountHandlers []func(f *fakeAPI, op, header string, variables map[string]any) (data any, ferr *fakeError, handled bool)
	// fakeWorkspaceHandlers run for the workspace in X-Paradime-Workspace (ws-1 when absent).
	fakeWorkspaceHandlers []func(f *fakeAPI, ws *fakeWorkspace, op string, variables map[string]any) (data any, ferr *fakeError, handled bool)
)

// extState returns ws's state under key, creating it with create the first time.
func extState[T any](ws *fakeWorkspace, key string, create func() T) T {
	if ws.ext == nil {
		ws.ext = map[string]any{}
	}
	v, ok := ws.ext[key]
	if !ok {
		v = create()
		ws.ext[key] = v
	}
	return v.(T)
}

type fakeConnection struct {
	Scope, EnvironmentSlug, ConnectionID string
	Name, TargetName                     *string
	Threads                              *int64
	IsDefault                            bool
	// Adapter is the input field of the warehouse, such as "duckdb"; Settings its
	// non-secret settings and Secrets its secrets, by GraphQL name.
	Adapter  string
	Settings map[string]any
	Secrets  map[string]string
}

func ptr[T any](v T) *T { return &v }

// use points the fake's maps at ws's.
func (f *fakeAPI) use(ws *fakeWorkspace) {
	f.environments, f.deleted, f.connections = ws.environments, ws.deleted, ws.connections
}

func (f *fakeAPI) workspaceNode(ws *fakeWorkspace) map[string]any {
	return map[string]any{
		"uid": ws.UID, "name": ws.Name, "createdAt": "2026-01-01T00:00:00Z", "dbtVersion": ws.DbtVersion,
		"supportedDbtVersions": []string{"1.10-latest", "1.9-latest"}, "dbtPartialParsing": ws.PartialParsing,
		"defaultBranch": ws.DefaultBranch, "scheduleDeploymentBranch": ws.ScheduleBranch,
	}
}

// handleAccount answers the workspace operations; handled is false for any other.
func (f *fakeAPI) handleAccount(op, header string, variables map[string]any) (data any, ferr *fakeError, handled bool) {
	input, _ := variables["input"].(map[string]any)
	switch op {
	case "adminWorkspace":
		uid, _ := variables["workspaceUid"].(string)
		if uid == "" {
			uid = header
		}
		if uid == "" {
			uid = "ws-1"
		}
		ws := f.workspaces[uid]
		if ws == nil || ws.Deleted {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}, true
		}
		return map[string]any{"workspace": f.workspaceNode(ws)}, nil, true
	case "adminWorkspaces":
		edges := []any{}
		for _, uid := range f.workspaceUIDs() {
			edges = append(edges, map[string]any{"node": f.workspaceNode(f.workspaces[uid])})
		}
		return map[string]any{"workspaces": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}, nil, true
	case "adminCreateWorkspace":
		ws, ferr := f.createWorkspace(input)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createWorkspace": map[string]any{"workspace": f.workspaceNode(ws)}}, nil, true
	case "adminUpdateWorkspace":
		ws, ferr := f.updateWorkspace(input)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"updateWorkspace": map[string]any{"workspace": f.workspaceNode(ws)}}, nil, true
	case "adminDeleteWorkspace":
		uid, _ := input["workspaceUid"].(string)
		ws := f.workspaces[uid]
		if ws == nil {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}, true
		}
		if !ws.Deleted {
			if len(f.workspaceUIDs()) <= 1 {
				return nil, &fakeError{client.CodeConflict, "This is the company's last workspace; a company keeps at least one."}, true
			}
			ws.Deleted = true
		}
		return map[string]any{"deleteWorkspace": map[string]any{"workspace": map[string]any{"uid": ws.UID, "name": ws.Name}}}, nil, true
	}
	return nil, nil, false
}

// workspaceUIDs lists the active workspaces, in order.
func (f *fakeAPI) workspaceUIDs() []string {
	var uids []string
	for uid, ws := range f.workspaces {
		if !ws.Deleted {
			uids = append(uids, uid)
		}
	}
	sort.Strings(uids)
	return uids
}

func (f *fakeAPI) workspaceNamed(name string) *fakeWorkspace {
	for _, uid := range f.workspaceUIDs() {
		if strings.EqualFold(f.workspaces[uid].Name, name) {
			return f.workspaces[uid]
		}
	}
	return nil
}

func (f *fakeAPI) createWorkspace(input map[string]any) (*fakeWorkspace, *fakeError) {
	name := strings.TrimSpace(fmt.Sprint(input["name"]))
	if name == "" {
		return nil, &fakeError{client.CodeValidationFailed, "A workspace name cannot be blank."}
	}
	version, given := input["dbtVersion"].(string)
	if given && !f.dbtVersions[version] {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("dbt version %q is not one this company can use.", version)}
	}
	if existing := f.workspaceNamed(name); existing != nil {
		if !given || existing.DbtVersion == version {
			return existing, nil
		}
		return nil, &fakeError{client.CodeConflict, "A workspace with this name already exists."}
	}
	if !given {
		version = "1.10-latest"
	}
	f.nextUID++
	uid := fmt.Sprintf("ws-new-%d", f.nextUID)
	// A new workspace gets a default Bolt and agent environment with generated slugs.
	bolt, agent := fmt.Sprintf("bolt-%d", f.nextUID), fmt.Sprintf("agent-%d", f.nextUID)
	ws := &fakeWorkspace{
		UID: uid, Name: name, DbtVersion: version,
		environments: map[string]*fakeEnvironment{
			bolt:  {Slug: bolt, Type: client.EnvironmentTypeScheduler, Name: "Production", IsDefault: true},
			agent: {Slug: agent, Type: client.EnvironmentTypeAgent, Name: "Agent", IsDefault: true, DeferEnvironment: bolt},
		},
		deleted:     map[string]*fakeEnvironment{},
		connections: map[string]*fakeConnection{},
	}
	f.workspaces[uid] = ws
	return ws, nil
}

func (f *fakeAPI) updateWorkspace(input map[string]any) (*fakeWorkspace, *fakeError) {
	uid, _ := input["workspaceUid"].(string)
	ws := f.workspaces[uid]
	if ws == nil || ws.Deleted {
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}
	}
	for _, field := range []string{"name", "dbtVersion", "dbtPartialParsing"} {
		if value, ok := input[field]; ok && value == nil {
			return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("`%s` cannot be null; leave it out to keep its value.", field)}
		}
	}
	if value, ok := input["name"].(string); ok {
		name := strings.TrimSpace(value)
		if name == "" {
			return nil, &fakeError{client.CodeValidationFailed, "A workspace name cannot be blank."}
		}
		if other := f.workspaceNamed(name); other != nil && other != ws {
			return nil, &fakeError{client.CodeConflict, "Another workspace already has this name."}
		}
		ws.Name = name
	}
	if value, ok := input["dbtVersion"].(string); ok {
		if !f.dbtVersions[value] {
			return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("dbt version %q is not one this company can use.", value)}
		}
		ws.DbtVersion = value
	}
	if value, ok := input["dbtPartialParsing"].(bool); ok {
		ws.PartialParsing = value
	}
	if value, ok := input["defaultBranch"]; ok {
		ws.DefaultBranch = blankAsNull(value)
	}
	if value, ok := input["scheduleDeploymentBranch"]; ok {
		ws.ScheduleBranch = blankAsNull(value)
	}
	return ws, nil
}

var fakeAdapterTypes = map[string]string{
	"snowflake": "SNOWFLAKE", "bigquery": "BIGQUERY", "databricks": "DATABRICKS", "redshift": "REDSHIFT",
	"duckdb": "DUCKDB", "firebolt": "FIREBOLT",
}

var fakeSettingsTypes = map[string]string{
	"snowflake": "SnowflakeConnectionSettings", "bigquery": "BigQueryConnectionSettings",
	"databricks": "DatabricksConnectionSettings", "redshift": "RedshiftConnectionSettings",
	"duckdb": "DuckDbConnectionSettings", "firebolt": "FireboltConnectionSettings",
	"profileConnection": "ProfileConnectionSettings",
}

func connectionKey(scope, env, id string) string { return scope + "/" + env + "/" + id }

// handleConnections answers the warehouse connection operations; handled is false for any
// other.
func (f *fakeAPI) handleConnections(op string, variables map[string]any) (data any, ferr *fakeError, handled bool) {
	input, _ := variables["input"].(map[string]any)
	var conn *fakeConnection
	switch op {
	case "adminWarehouseConnections":
		scope, _ := variables["scope"].(string)
		var keys []string
		for key, c := range f.connections {
			if scope == "" || c.Scope == scope {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		edges := []any{}
		for _, key := range keys {
			edges = append(edges, map[string]any{"node": f.connectionNode(f.connections[key])})
		}
		return map[string]any{"workspace": map[string]any{"warehouseConnections": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}}, nil, true
	case "adminCreateWarehouseConnection":
		conn, ferr = f.saveConnection(input, true)
	case "adminUpdateWarehouseConnection":
		conn, ferr = f.saveConnection(input, false)
	case "adminSetDefaultWarehouseConnection":
		var key string
		if key, ferr = f.connectionKeyOf(input); ferr == nil {
			if conn = f.connections[key]; conn == nil {
				ferr = &fakeError{client.CodeNotFound, "No such connection."}
			} else {
				for _, other := range f.connections {
					if other.Scope == conn.Scope && other.EnvironmentSlug == conn.EnvironmentSlug {
						other.IsDefault = false
					}
				}
				conn.IsDefault = true
			}
		}
	case "adminDeleteWarehouseConnection":
		key, ferr := f.connectionKeyOf(input)
		if ferr != nil {
			return nil, ferr, true
		}
		if c := f.connections[key]; c != nil {
			if c.IsDefault && f.siblings(c) > 0 {
				return nil, &fakeError{client.CodeConflict, fmt.Sprintf("Connection '%s' is the environment's default; set another default first.", c.ConnectionID)}, true
			}
			delete(f.connections, key)
		}
		return map[string]any{"deleteWarehouseConnection": map[string]any{"deletedConnectionId": input["connectionId"]}}, nil, true
	default:
		return nil, nil, false
	}
	if ferr != nil {
		return nil, ferr, true
	}
	field := strings.ToLower(op[5:6]) + op[6:]
	return map[string]any{field: map[string]any{"warehouseConnection": f.connectionNode(conn)}}, nil, true
}

func (f *fakeAPI) siblings(c *fakeConnection) int {
	n := 0
	for _, other := range f.connections {
		if other != c && other.Scope == c.Scope && other.EnvironmentSlug == c.EnvironmentSlug {
			n++
		}
	}
	return n
}

// connectionKeyOf resolves the connection key of input, as the backend's _environment_slug.
func (f *fakeAPI) connectionKeyOf(input map[string]any) (string, *fakeError) {
	scope, _ := input["scope"].(string)
	env, _ := input["environmentSlug"].(string)
	id, _ := input["connectionId"].(string)
	if id == "" {
		id = client.DefaultConnectionID
	}
	if !client.ScopeHasEnvironment(scope) {
		if env != "" {
			return "", &fakeError{client.CodeValidationFailed, fmt.Sprintf("A %s connection belongs to no environment; leave `environmentSlug` out.", scope)}
		}
		if scope == client.ScopeCost && id != client.DefaultConnectionID {
			return "", &fakeError{client.CodeValidationFailed, "A COST connection's id is always `default`."}
		}
		return connectionKey(scope, "", id), nil
	}
	envType := client.EnvironmentTypeScheduler
	if scope == client.ScopeAgent {
		envType = client.EnvironmentTypeAgent
	}
	if e := f.environments[env]; e == nil || e.Type != envType {
		return "", &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no %s environment '%s'.", scope, env)}
	}
	return connectionKey(scope, env, id), nil
}

func (f *fakeAPI) saveConnection(input map[string]any, create bool) (*fakeConnection, *fakeError) {
	key, ferr := f.connectionKeyOf(input)
	if ferr != nil {
		return nil, ferr
	}
	adapter, _ := input["adapter"].(map[string]any)
	if len(adapter) != 1 {
		return nil, &fakeError{client.CodeValidationFailed, "Set exactly one warehouse in `adapter`."}
	}
	var name string
	var raw map[string]any
	for k, v := range adapter {
		name = k
		raw, _ = v.(map[string]any)
	}
	settings, secrets := map[string]any{}, map[string]string{}
	for field, value := range raw {
		if isSecretField(name, field) {
			secrets[field] = fmt.Sprint(value)
		} else {
			settings[field] = value
		}
	}
	scope, _ := input["scope"].(string)
	existing := f.connections[key]
	if create && existing != nil {
		if existing.Adapter != name || fmt.Sprint(existing.Settings) != fmt.Sprint(settings) {
			return nil, &fakeError{client.CodeConflict, "A connection with this id already exists with other settings."}
		}
		return existing, nil
	}
	if !create && existing == nil {
		return nil, &fakeError{client.CodeNotFound, "No such connection."}
	}
	// Paradime tests the connection, except a DEVELOPMENT_SHARED one.
	if scope != client.ScopeDevelopmentShared {
		for _, v := range raw {
			if strings.Contains(fmt.Sprint(v), "unreachable") {
				return nil, &fakeError{client.CodeConnectionTestFailed, "Could not connect: host unreachable."}
			}
		}
	}
	conn := existing
	if conn == nil {
		parts := strings.SplitN(key, "/", 3)
		conn = &fakeConnection{Scope: parts[0], EnvironmentSlug: parts[1], ConnectionID: parts[2], Secrets: map[string]string{}}
		if scope != client.ScopeDevelopmentShared && scope != client.ScopeCost && raw["profile"] == nil && name == "duckdb" {
			return nil, &fakeError{client.CodeValidationFailed, "A new DuckDB connection needs `profile`."}
		}
		if scope != client.ScopeCost && (input["name"] == nil || input["targetName"] == nil) {
			return nil, &fakeError{client.CodeValidationFailed, "A new connection needs `name` and `targetName`."}
		}
		conn.IsDefault = f.siblings(conn) == 0
		f.connections[key] = conn
	}
	conn.Adapter, conn.Settings = name, settings
	for k, v := range secrets {
		conn.Secrets[k] = v
	}
	if v, ok := input["name"].(string); ok {
		conn.Name = &v
	}
	if v, ok := input["targetName"].(string); ok {
		conn.TargetName = &v
	}
	if v, ok := input["threads"].(float64); ok {
		conn.Threads = ptr(int64(v))
	}
	return conn, nil
}

func isSecretField(adapter, field string) bool {
	for _, spec := range adapterSpecs {
		if spec.gql != adapter {
			continue
		}
		for _, f := range spec.fields {
			if f.gql == field {
				return f.secret
			}
		}
	}
	return false
}

func (f *fakeAPI) connectionNode(c *fakeConnection) map[string]any {
	settings := map[string]any{"__typename": fakeSettingsTypes[c.Adapter]}
	warehouseType := fakeAdapterTypes[c.Adapter]
	for _, spec := range adapterSpecs {
		if spec.gql != c.Adapter {
			continue
		}
		for _, field := range spec.fields {
			if field.secret {
				_, stored := c.Secrets[field.gql]
				settings[field.has] = stored
				continue
			}
			value := c.Settings[field.gql]
			// Paradime's defaults, returned when the input left them out.
			if value == nil && field.gql == "useKeyPairAuth" {
				value = true
			}
			gql := field.gql
			if gql == "connectionType" {
				gql = map[string]string{"duckdb": "duckdbConnectionType", "bigquery": "bigqueryConnectionType"}[c.Adapter]
			}
			settings[gql] = value
		}
	}
	if c.Adapter == "profileConnection" {
		warehouseType = fmt.Sprint(c.Settings["warehouseType"])
	}
	var environment any
	if c.EnvironmentSlug != "" {
		environment = map[string]any{"slug": c.EnvironmentSlug, "name": f.environments[c.EnvironmentSlug].Name}
	}
	return map[string]any{
		"scope": c.Scope, "environment": environment, "connectionId": c.ConnectionID, "type": warehouseType,
		"isDefault": c.IsDefault, "name": c.Name, "targetName": c.TargetName, "threads": c.Threads,
		"updatedAt": "2026-12-04T10:00:00Z", "settings": settings,
	}
}

// addWorkspace adds an older workspace, with the built-in production environment, as ws-1.
func (f *fakeAPI) addWorkspace(uid string) {
	f.do(func() {
		f.workspaces[uid] = &fakeWorkspace{
			UID: uid, Name: uid, DbtVersion: "1.10-latest",
			environments: map[string]*fakeEnvironment{
				"production": {Slug: "production", Type: client.EnvironmentTypeScheduler, Name: "Production", IsDefault: true},
			},
			deleted:     map[string]*fakeEnvironment{},
			connections: map[string]*fakeConnection{},
		}
	})
}

// Used by the parts of the fake that register handlers.
var _ = extState[map[string]any]
