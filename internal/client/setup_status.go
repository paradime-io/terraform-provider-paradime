package client

import "context"

const productReadinessFields = `
	status
	missing
	missingSuggested
`

// setupStatusFields selects what WORKSPACE_SETUP_STATUS_FIELDS selects in the SDK.
const setupStatusFields = `
	isComplete
	steps {
		step
		status
		isRequired
		environmentSlug
		agentIntegration
		installUrl
		detail
	}
	products {
		codeIde {` + productReadinessFields + `}
		bolt {` + productReadinessFields + `}
		agent {` + productReadinessFields + `}
	}
`

// SetupStatus is a workspace's onboarding checklist.
type SetupStatus struct {
	IsComplete bool             `json:"isComplete"`
	Steps      []SetupStep      `json:"steps"`
	Products   SetupProductList `json:"products"`
}

// SetupStep is one row of the checklist.
type SetupStep struct {
	Step             string  `json:"step"`
	Status           string  `json:"status"`
	IsRequired       bool    `json:"isRequired"`
	EnvironmentSlug  *string `json:"environmentSlug"`
	AgentIntegration *string `json:"agentIntegration"`
	InstallURL       *string `json:"installUrl"`
	Detail           *string `json:"detail"`
}

// SetupProductList says whether each product can run.
type SetupProductList struct {
	CodeIDE ProductReadiness `json:"codeIde"`
	Bolt    ProductReadiness `json:"bolt"`
	Agent   ProductReadiness `json:"agent"`
}

// ProductReadiness says whether a product can run, and what it still needs.
type ProductReadiness struct {
	Status           string   `json:"status"`
	Missing          []string `json:"missing"`
	MissingSuggested []string `json:"missingSuggested"`
}

// GetSetupStatus reads a workspace's onboarding checklist; nil when the server returned
// none. Reading it changes nothing.
func (c *Client) GetSetupStatus(ctx context.Context, workspaceUID string) (*SetupStatus, error) {
	var data struct {
		Workspace *struct {
			SetupStatus *SetupStatus `json:"setupStatus"`
		} `json:"workspace"`
	}
	err := c.workspaceQuery(ctx, workspaceUID, `
		query adminWorkspaceSetupStatus($workspaceUid: String) {
			workspace(workspaceUid: $workspaceUid) {
				setupStatus {`+setupStatusFields+`}
			}
		}`, &data)
	if err != nil || data.Workspace == nil {
		return nil, err
	}
	return data.Workspace.SetupStatus, nil
}
