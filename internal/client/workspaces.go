package client

import "context"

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
// company token targets. Nil when the server returned none.
func (c *Client) GetWorkspace(ctx context.Context, uid string) (*Workspace, error) {
	var data struct {
		Workspace *Workspace `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminWorkspace($workspaceUid: String) {
				workspace(workspaceUid: $workspaceUid) {` + workspaceFields + `}
			}`,
		Variables:    map[string]any{"workspaceUid": nullable(uid)},
		WorkspaceUID: uid,
	}, &data)
	if err != nil {
		return nil, err
	}
	return data.Workspace, nil
}
