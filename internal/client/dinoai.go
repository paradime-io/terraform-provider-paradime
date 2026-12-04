package client

import (
	"context"
	"fmt"
)

// DinoAIAgentSourceYAML marks an agent definition imported from `.dinoai/agents/` in the
// workspace's repository by a sync from code. Paradime refuses to change or delete one
// through the API: its YAML file is its source.
const DinoAIAgentSourceYAML = "YAML"

// DinoAIInvokeAgentTool is the tool an agent calls to delegate. Paradime adds it to the
// allowlist, or takes it out of the denylist, of an agent that has delegates.
const DinoAIInvokeAgentTool = "invoke_agent"

// dinoAIAgentFields selects what DINOAI_AGENT_DEFINITION_FIELDS selects in the SDK, and
// `fallback`.
const dinoAIAgentFields = `
	slug
	name
	source
	version
	role
	goal
	backstory
	model
	modelFamily
	fallback
	environment {` + linkFields + `}
	tools {
		mode
		names
	}
	mcpTools {
		mode
		names
	}
	slack {
		channel
		answerIn
		updates
	}
	msTeams {
		team
		channel
		answerIn
		updates
	}
	jira {
		defaultWatchers
	}
	gitWrites {
		comment
		edit
		approve
		merge
	}
	agentsSquad(first: 500) {
		totalCount
		edges {
			node {
				slug
			}
		}
	}
	slackBotName
	slackBotIconUrl
	gitPath
	gitCommitSha
	syncedAt
	createdAt
	updatedAt
`

var dinoAIAgentLinks = []string{"environment", "agentsSquad"}

// DinoAIToolGate says which tools an agent may call: only Names (ALLOWLIST), or all but
// Names (DENYLIST).
type DinoAIToolGate struct {
	Mode  string   `json:"mode"`
	Names []string `json:"names"`
}

// DinoAISlack is where an agent posts in Slack.
type DinoAISlack struct {
	Channel  string `json:"channel"`
	AnswerIn string `json:"answerIn,omitempty"`
	Updates  string `json:"updates,omitempty"`
}

// DinoAIMsTeams is where an agent posts in Microsoft Teams.
type DinoAIMsTeams struct {
	Team     string `json:"team"`
	Channel  string `json:"channel"`
	AnswerIn string `json:"answerIn,omitempty"`
	Updates  string `json:"updates,omitempty"`
}

// DinoAIJira is how an agent files Jira issues.
type DinoAIJira struct {
	DefaultWatchers []string `json:"defaultWatchers"`
}

// DinoAIGitWrites is what an agent may do to pull requests; each is false when nil.
type DinoAIGitWrites struct {
	Comment *bool `json:"comment,omitempty"`
	Edit    *bool `json:"edit,omitempty"`
	Approve *bool `json:"approve,omitempty"`
	Merge   *bool `json:"merge,omitempty"`
}

// DinoAIAgentSpec is what an agent is and may do. A field left nil is unset on the agent.
type DinoAIAgentSpec struct {
	Role        string           `json:"role"`
	Goal        string           `json:"goal"`
	Backstory   string           `json:"backstory"`
	Version     *int64           `json:"version,omitempty"`
	Model       *string          `json:"model,omitempty"`
	ModelFamily *string          `json:"modelFamily,omitempty"`
	Fallback    *string          `json:"fallback,omitempty"`
	Environment *string          `json:"environment,omitempty"`
	Tools       *DinoAIToolGate  `json:"tools,omitempty"`
	McpTools    *DinoAIToolGate  `json:"mcpTools,omitempty"`
	Slack       *DinoAISlack     `json:"slack,omitempty"`
	MsTeams     *DinoAIMsTeams   `json:"msTeams,omitempty"`
	Jira        *DinoAIJira      `json:"jira,omitempty"`
	GitWrites   *DinoAIGitWrites `json:"gitWrites,omitempty"`
}

// DinoAIAgentInput creates or replaces an agent definition. On update, every field is
// replaced: one left nil is cleared.
type DinoAIAgentInput struct {
	// Slug is the agent's slug; on create, Paradime mints one from the name when nil.
	Slug            *string         `json:"slug,omitempty"`
	Name            string          `json:"name"`
	Spec            DinoAIAgentSpec `json:"spec"`
	SlackBotName    *string         `json:"slackBotName,omitempty"`
	SlackBotIconURL *string         `json:"slackBotIconUrl,omitempty"`
}

// DinoAIAgent is a DinoAI agent definition of a workspace.
type DinoAIAgent struct {
	Slug        string           `json:"slug"`
	Name        string           `json:"name"`
	Source      *string          `json:"source"`
	Version     *int64           `json:"version"`
	Role        *string          `json:"role"`
	Goal        *string          `json:"goal"`
	Backstory   *string          `json:"backstory"`
	Model       *string          `json:"model"`
	ModelFamily *string          `json:"modelFamily"`
	Fallback    *string          `json:"fallback"`
	Environment *Link            `json:"environment"`
	Tools       *DinoAIToolGate  `json:"tools"`
	McpTools    *DinoAIToolGate  `json:"mcpTools"`
	Slack       *DinoAISlack     `json:"slack"`
	MsTeams     *DinoAIMsTeams   `json:"msTeams"`
	Jira        *DinoAIJira      `json:"jira"`
	GitWrites   *DinoAIGitWrites `json:"gitWrites"`
	AgentsSquad *struct {
		Edges []struct {
			Node struct {
				Slug string `json:"slug"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"agentsSquad"`
	SlackBotName    *string `json:"slackBotName"`
	SlackBotIconURL *string `json:"slackBotIconUrl"`
	GitPath         *string `json:"gitPath"`
	GitCommitSha    *string `json:"gitCommitSha"`
	SyncedAt        *string `json:"syncedAt"`
	CreatedAt       *string `json:"createdAt"`
	UpdatedAt       *string `json:"updatedAt"`
}

// FromCode reports whether the agent comes from `.dinoai/agents/` in the repository.
func (a *DinoAIAgent) FromCode() bool {
	return a.Source != nil && *a.Source == DinoAIAgentSourceYAML
}

// Squad lists the slugs of the agents a may delegate to, ordered by slug.
func (a *DinoAIAgent) Squad() []string {
	if a.AgentsSquad == nil {
		return nil
	}
	slugs := make([]string, 0, len(a.AgentsSquad.Edges))
	for _, edge := range a.AgentsSquad.Edges {
		slugs = append(slugs, edge.Node.Slug)
	}
	return slugs
}

// ListDinoAIAgents reads a workspace's DinoAI agent definitions, ordered by slug: those
// authored in Paradime or through the API, and those from `.dinoai/agents/`.
func (c *Client) ListDinoAIAgents(ctx context.Context, workspaceUID string) ([]DinoAIAgent, error) {
	query := `
		query adminDinoAiAgentDefinitions($workspaceUid: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				dinoAiAgentDefinitions(first: $first, after: $after) {
					edges {
						node {` + dinoAIAgentFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[DinoAIAgent], error) {
		var data struct {
			Workspace *struct {
				Agents *Connection[DinoAIAgent] `json:"dinoAiAgentDefinitions"`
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
			LinkedFields: dinoAIAgentLinks,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.Agents, nil
	})
}

// GetDinoAIAgent reads one agent definition by slug; nil when the workspace has none.
func (c *Client) GetDinoAIAgent(ctx context.Context, workspaceUID, slug string) (*DinoAIAgent, error) {
	var data struct {
		Workspace *struct {
			Agent *DinoAIAgent `json:"dinoAiAgentDefinition"`
		} `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminDinoAiAgentDefinition($workspaceUid: String, $slug: String!) {
				workspace(workspaceUid: $workspaceUid) {
					dinoAiAgentDefinition(slug: $slug) {` + dinoAIAgentFields + `}
				}
			}`,
		Variables:    map[string]any{"workspaceUid": nullable(workspaceUID), "slug": slug},
		WorkspaceUID: workspaceUID,
		LinkedFields: dinoAIAgentLinks,
	}, &data)
	if err != nil || data.Workspace == nil {
		return nil, err
	}
	return data.Workspace.Agent, nil
}

// CreateDinoAIAgent creates an agent definition. With a slug, sending the same input again
// returns the agent unchanged; a slug an agent with other settings holds is CONFLICT.
func (c *Client) CreateDinoAIAgent(ctx context.Context, workspaceUID string, input DinoAIAgentInput) (*DinoAIAgent, error) {
	return c.saveDinoAIAgent(ctx, workspaceUID, "createDinoAiAgentDefinition", input)
}

// UpdateDinoAIAgent replaces an agent definition's name, spec and Slack bot fields, and
// keeps its delegates. A slug no agent holds is NOT_FOUND.
func (c *Client) UpdateDinoAIAgent(ctx context.Context, workspaceUID string, input DinoAIAgentInput) (*DinoAIAgent, error) {
	if input.Slug == nil {
		return nil, fmt.Errorf("an agent update needs the agent's slug")
	}
	return c.saveDinoAIAgent(ctx, workspaceUID, "updateDinoAiAgentDefinition", input)
}

func (c *Client) saveDinoAIAgent(ctx context.Context, workspaceUID, mutation string, input DinoAIAgentInput) (*DinoAIAgent, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				dinoAiAgentDefinition {%[3]s}
			}
		}`, upperFirst(mutation), mutation, dinoAIAgentFields)
	var data map[string]*struct {
		Agent *DinoAIAgent `json:"dinoAiAgentDefinition"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
		LinkedFields: dinoAIAgentLinks,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].Agent == nil {
		return nil, fmt.Errorf("the API returned no agent definition for %s", mutation)
	}
	return data[mutation].Agent, nil
}

// DeleteDinoAIAgent deletes an agent definition. Deleting it again is not an error;
// an agent another agent delegates to is CONFLICT.
func (c *Client) DeleteDinoAIAgent(ctx context.Context, workspaceUID, slug string) error {
	return c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteDinoAiAgentDefinition($input: DeleteDinoAiAgentDefinitionInput!) {
				deleteDinoAiAgentDefinition(input: $input) {
					deletedSlug
				}
			}`,
		Variables:    map[string]any{"input": map[string]any{"slug": slug}},
		WorkspaceUID: workspaceUID,
	}, nil)
}

// DinoAIAgentEdge is a delegation: the agent From may invoke the agent To.
type DinoAIAgentEdge struct {
	From string `json:"fromSlug"`
	To   string `json:"toSlug"`
}

// SetDinoAIAgentGraph replaces every delegation between the workspace's agents. An agent
// from `.dinoai/agents/` keeps the delegates its YAML file lists.
func (c *Client) SetDinoAIAgentGraph(ctx context.Context, workspaceUID string, edges []DinoAIAgentEdge) error {
	if edges == nil {
		edges = []DinoAIAgentEdge{}
	}
	return c.Execute(ctx, Request{
		Query: `
			mutation adminSetDinoAiAgentGraph($input: SetDinoAiAgentGraphInput!) {
				setDinoAiAgentGraph(input: $input) {
					workspace {
						uid
					}
				}
			}`,
		Variables:    map[string]any{"input": map[string]any{"edges": edges}},
		WorkspaceUID: workspaceUID,
	}, nil)
}

// DinoAISettings is a workspace's DinoAI settings.
type DinoAISettings struct {
	SQLQueryToolEnabled *bool `json:"sqlQueryToolEnabled"`
}

const dinoAISettingsFields = `
	sqlQueryToolEnabled
`

// GetDinoAISettings reads a workspace's DinoAI settings; nil when the server returned none.
func (c *Client) GetDinoAISettings(ctx context.Context, workspaceUID string) (*DinoAISettings, error) {
	var data struct {
		Workspace *struct {
			Settings *DinoAISettings `json:"dinoAiSettings"`
		} `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminDinoAiSettings($workspaceUid: String) {
				workspace(workspaceUid: $workspaceUid) {
					dinoAiSettings {` + dinoAISettingsFields + `}
				}
			}`,
		Variables:    map[string]any{"workspaceUid": nullable(workspaceUID)},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil || data.Workspace == nil {
		return nil, err
	}
	return data.Workspace.Settings, nil
}

// SetDinoAISettings changes a workspace's DinoAI settings. A nil field keeps its value.
func (c *Client) SetDinoAISettings(ctx context.Context, workspaceUID string, settings DinoAISettings) (*DinoAISettings, error) {
	input := map[string]any{}
	if settings.SQLQueryToolEnabled != nil {
		input["sqlQueryToolEnabled"] = *settings.SQLQueryToolEnabled
	}
	var data struct {
		Set *struct {
			Workspace *struct {
				Settings *DinoAISettings `json:"dinoAiSettings"`
			} `json:"workspace"`
		} `json:"setDinoAiWorkspaceSettings"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminSetDinoAiWorkspaceSettings($input: SetDinoAiWorkspaceSettingsInput!) {
				setDinoAiWorkspaceSettings(input: $input) {
					workspace {
						dinoAiSettings {` + dinoAISettingsFields + `}
					}
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.Set == nil || data.Set.Workspace == nil || data.Set.Workspace.Settings == nil {
		return nil, fmt.Errorf("the API returned no DinoAI settings")
	}
	return data.Set.Workspace.Settings, nil
}
