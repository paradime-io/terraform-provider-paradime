package client

import (
	"context"
	"fmt"
)

// EnvironmentTypeScheduler is a Bolt environment.
const EnvironmentTypeScheduler = "SCHEDULER"

// EnvironmentTypeAgent is a DinoAI agent environment.
const EnvironmentTypeAgent = "AGENT"

// ProductionSlug is the slug of every workspace's built-in Bolt environment. It can't be
// created or deleted through the API, only changed.
const ProductionSlug = "production"

// SlugPattern is the rule a slug given to the API must follow, with at most SlugMaxLength
// characters (core/schedule/utils.py in the backend).
const SlugPattern = `^[a-z0-9]+(?:-[a-z0-9]+)*$`

// SlugMaxLength is the longest slug the API takes.
const SlugMaxLength = 80

const linkFields = `
	slug
	name
`

// environmentFields selects what ENVIRONMENT_FIELDS selects in the SDK.
const environmentFields = `
	slug
	type
	name
	isDefault
	branch
	dbtVersion
	createdAt
	deferEnvironment {` + linkFields + `}
	deferSchedule {` + linkFields + `}
	hasWarehouseConnection
	variableNames
`

var environmentLinks = []string{"deferEnvironment", "deferSchedule"}

// Link names another object: an environment or a Bolt schedule.
type Link struct {
	Slug string  `json:"slug"`
	Name *string `json:"name"`
}

// Environment is a workspace's Bolt (SCHEDULER) or agent (AGENT) environment.
type Environment struct {
	Slug                   string   `json:"slug"`
	Type                   string   `json:"type"`
	Name                   string   `json:"name"`
	IsDefault              *bool    `json:"isDefault"`
	Branch                 *string  `json:"branch"`
	DbtVersion             *string  `json:"dbtVersion"`
	CreatedAt              *string  `json:"createdAt"`
	DeferEnvironment       *Link    `json:"deferEnvironment"`
	DeferSchedule          *Link    `json:"deferSchedule"`
	HasWarehouseConnection *bool    `json:"hasWarehouseConnection"`
	VariableNames          []string `json:"variableNames"`
}

// ListEnvironments reads a workspace's environments, ordered by slug. envType filters by
// type when not empty.
func (c *Client) ListEnvironments(ctx context.Context, workspaceUID, envType string) ([]Environment, error) {
	query := `
		query adminEnvironments($workspaceUid: String, $type: EnvironmentType, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				environments(type: $type, first: $first, after: $after) {
					edges {
						node {` + environmentFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[Environment], error) {
		var data struct {
			Workspace *struct {
				Environments *Connection[Environment] `json:"environments"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query: query,
			Variables: map[string]any{
				"workspaceUid": nullable(workspaceUID),
				"type":         nullable(envType),
				"first":        MaxPageSize,
				"after":        after,
			},
			WorkspaceUID: workspaceUID,
			LinkedFields: environmentLinks,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.Environments, nil
	})
}

// GetEnvironment finds an environment by slug, of envType when not empty; nil when the
// workspace has none. A slug is unique across types for environments created since types
// were introduced, but older workspaces can hold a Bolt and an agent environment with the
// same slug: give the type to tell them apart.
func (c *Client) GetEnvironment(ctx context.Context, workspaceUID, slug, envType string) (*Environment, error) {
	environments, err := c.ListEnvironments(ctx, workspaceUID, envType)
	if err != nil {
		return nil, err
	}
	var found *Environment
	for i := range environments {
		if environments[i].Slug != slug {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("both a Bolt and an agent environment have the slug %q: give the type to choose one", slug)
		}
		found = &environments[i]
	}
	return found, nil
}

// CreateEnvironmentInput creates an environment. With a Slug, sending the same input again
// returns the same environment.
type CreateEnvironmentInput struct {
	Type       string  `json:"type"`
	Name       string  `json:"name"`
	Slug       *string `json:"slug,omitempty"`
	Branch     *string `json:"branch,omitempty"`
	DbtVersion *string `json:"dbtVersion,omitempty"`
}

// CreateEnvironment creates an environment.
func (c *Client) CreateEnvironment(ctx context.Context, workspaceUID string, input CreateEnvironmentInput) (*Environment, error) {
	return c.mutateEnvironment(ctx, workspaceUID, "createEnvironment", input)
}

// UpdateEnvironmentInput changes an environment. A field left out of Set keeps its value;
// a field set to nil sends null, which falls back to the workspace's branch or dbt version.
type UpdateEnvironmentInput struct {
	Slug string
	// Set holds the fields to send, by GraphQL name: "name", "branch", "dbtVersion".
	Set map[string]*string
}

// UpdateEnvironment changes an environment.
func (c *Client) UpdateEnvironment(ctx context.Context, workspaceUID string, input UpdateEnvironmentInput) (*Environment, error) {
	body := map[string]any{"slug": input.Slug}
	for name, value := range input.Set {
		if value == nil {
			body[name] = nil
		} else {
			body[name] = *value
		}
	}
	return c.mutateEnvironment(ctx, workspaceUID, "updateEnvironment", body)
}

// DeleteEnvironment deletes an environment. Deleting it again is not an error.
func (c *Client) DeleteEnvironment(ctx context.Context, workspaceUID, slug string) error {
	_, err := c.mutateEnvironment(ctx, workspaceUID, "deleteEnvironment", map[string]any{"slug": slug})
	return err
}

// SetDefaultEnvironment makes an environment the default of its type.
func (c *Client) SetDefaultEnvironment(ctx context.Context, workspaceUID, slug string) (*Environment, error) {
	return c.mutateEnvironment(ctx, workspaceUID, "setDefaultEnvironment", map[string]any{"slug": slug})
}

// SetAgentEnvironmentDeferTarget sets what an agent environment's runs defer to: a Bolt
// environment or a Bolt schedule. Give neither to clear it.
func (c *Client) SetAgentEnvironmentDeferTarget(ctx context.Context, workspaceUID, slug, environmentSlug, scheduleSlug string) (*Environment, error) {
	if environmentSlug != "" && scheduleSlug != "" {
		return nil, fmt.Errorf("give an environment slug or a schedule slug to defer to, not both")
	}
	var deferTo any
	switch {
	case environmentSlug != "":
		deferTo = map[string]any{"environmentSlug": environmentSlug}
	case scheduleSlug != "":
		deferTo = map[string]any{"scheduleSlug": scheduleSlug}
	}
	return c.mutateEnvironment(ctx, workspaceUID, "setAgentEnvironmentDeferTarget", map[string]any{
		"slug":    slug,
		"deferTo": deferTo,
	})
}

func (c *Client) mutateEnvironment(ctx context.Context, workspaceUID, mutation string, input any) (*Environment, error) {
	inputType := upperFirst(mutation) + "Input"
	query := fmt.Sprintf(`
		mutation admin%s($input: %s!) {
			%s(input: $input) {
				environment {%s}
			}
		}`, upperFirst(mutation), inputType, mutation, environmentFields)
	var data map[string]*struct {
		Environment *Environment `json:"environment"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
		LinkedFields: environmentLinks,
	}, &data)
	if err != nil {
		return nil, err
	}
	result := data[mutation]
	if result == nil || result.Environment == nil {
		return nil, fmt.Errorf("the API returned no environment for %s", mutation)
	}
	return result.Environment, nil
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// nullable sends an empty string as null.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
