package client

import (
	"context"
	"fmt"
)

const workspaceFields = `
	uid
	name
	createdAt
	dbtVersion
	supportedDbtVersions
	dbtPartialParsing
	defaultBranch
	scheduleDeploymentBranch
`

// Workspace is a Paradime workspace and its settings.
type Workspace struct {
	UID                      string   `json:"uid"`
	Name                     string   `json:"name"`
	CreatedAt                *string  `json:"createdAt"`
	DbtVersion               *string  `json:"dbtVersion"`
	SupportedDbtVersions     []string `json:"supportedDbtVersions"`
	DbtPartialParsing        *bool    `json:"dbtPartialParsing"`
	DefaultBranch            *string  `json:"defaultBranch"`
	ScheduleDeploymentBranch *string  `json:"scheduleDeploymentBranch"`
}

// GetWorkspace reads a workspace; uid empty reads the key's workspace, or the one a
// company token targets. Nil when the server returned none. A uid is sent as an argument,
// not in X-Paradime-Workspace: so a deleted workspace is NOT_FOUND, where the header would
// make it MISSING_CAPABILITY.
func (c *Client) GetWorkspace(ctx context.Context, uid string) (*Workspace, error) {
	var data struct {
		Workspace *Workspace `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminWorkspace($workspaceUid: String) {
				workspace(workspaceUid: $workspaceUid) {` + workspaceFields + `}
			}`,
		Variables:   map[string]any{"workspaceUid": nullable(uid)},
		AccountWide: uid != "",
	}, &data)
	if err != nil {
		return nil, err
	}
	return data.Workspace, nil
}

// CreateWorkspace creates a workspace and gives the calling company key access to it.
// Creating one with the same name and settings again returns the same workspace. dbtVersion
// empty takes the latest.
func (c *Client) CreateWorkspace(ctx context.Context, name, dbtVersion string) (*Workspace, error) {
	input := map[string]any{"name": name}
	if dbtVersion != "" {
		input["dbtVersion"] = dbtVersion
	}
	return c.mutateWorkspace(ctx, "createWorkspace", input)
}

// UpdateWorkspace changes a workspace. set holds the fields to send by GraphQL name: name,
// dbtVersion, dbtPartialParsing, defaultBranch, scheduleDeploymentBranch. A nil value sends
// null, which clears a branch.
func (c *Client) UpdateWorkspace(ctx context.Context, uid string, set map[string]any) (*Workspace, error) {
	input := map[string]any{"workspaceUid": uid}
	for k, v := range set {
		input[k] = v
	}
	return c.mutateWorkspace(ctx, "updateWorkspace", input)
}

// DeleteWorkspace deletes a workspace. Deleting it again is not an error; the account's
// last workspace can't be deleted.
func (c *Client) DeleteWorkspace(ctx context.Context, uid string) error {
	_, err := c.mutateWorkspace(ctx, "deleteWorkspace", map[string]any{"workspaceUid": uid})
	return err
}

func (c *Client) mutateWorkspace(ctx context.Context, mutation string, input map[string]any) (*Workspace, error) {
	fields := workspaceFields
	if mutation == "deleteWorkspace" {
		fields = "uid name"
	}
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				workspace {%[3]s}
			}
		}`, upperFirst(mutation), mutation, fields)
	var data map[string]*struct {
		Workspace *Workspace `json:"workspace"`
	}
	err := c.Execute(ctx, Request{Query: query, Variables: map[string]any{"input": input}, AccountWide: true}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].Workspace == nil {
		return nil, fmt.Errorf("the API returned no workspace for %s", mutation)
	}
	return data[mutation].Workspace, nil
}

// ListWorkspaces reads the workspaces the key can reach.
func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	query := `
		query adminWorkspaces($first: Int, $after: String) {
			workspaces(first: $first, after: $after) {
				edges {
					node {` + workspaceFields + `}
				}` + connectionFields + `
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[Workspace], error) {
		var data struct {
			Workspaces *Connection[Workspace] `json:"workspaces"`
		}
		err := c.Execute(ctx, Request{
			Query:       query,
			Variables:   map[string]any{"first": MaxPageSize, "after": after},
			AccountWide: true,
		}, &data)
		return data.Workspaces, err
	})
}
