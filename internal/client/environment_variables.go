package client

import (
	"context"
	"fmt"
)

// Environment variable scopes: where a variable lives.
const (
	VariableScopeWorkspace   = "WORKSPACE"
	VariableScopeEnvironment = "ENVIRONMENT"
)

// VariableNamePattern is the rule a variable name follows (is_environment_variable_key_valid
// in the backend). Names are case-sensitive.
const VariableNamePattern = `^[a-zA-Z_][a-zA-Z0-9_]*$`

// Modes of setEnvironmentVariables.
const (
	// VariableModeMerge sets the variables sent and keeps the scope's others.
	VariableModeMerge = "MERGE"
	// VariableModeReplace makes the variables sent the scope's only ones.
	VariableModeReplace = "REPLACE"
)

const environmentVariableFields = `
	name
	isSet
	updatedAt
`

// EnvironmentVariable is a variable's name. Its value is never returned.
type EnvironmentVariable struct {
	Name  string `json:"name"`
	IsSet *bool  `json:"isSet"`
	// UpdatedAt is when the variables of its scope were last written: a scope's variables
	// are stored together.
	UpdatedAt *string `json:"updatedAt"`
}

// variableScope sends the scope of environmentSlug: the workspace's when empty.
func variableScope(input map[string]any, environmentSlug string) map[string]any {
	if environmentSlug == "" {
		input["scope"] = VariableScopeWorkspace
	} else {
		input["scope"] = VariableScopeEnvironment
		input["environmentSlug"] = environmentSlug
	}
	return input
}

// ListEnvironmentVariables reads the names of the variables of a workspace, or of its
// environment environmentSlug when not empty, ordered by name. NOT_FOUND when the workspace
// has no such environment.
func (c *Client) ListEnvironmentVariables(ctx context.Context, workspaceUID, environmentSlug string) ([]EnvironmentVariable, error) {
	query := `
		query adminEnvironmentVariables($workspaceUid: String, $scope: EnvironmentVariableScope, $environmentSlug: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				environmentVariables(scope: $scope, environmentSlug: $environmentSlug, first: $first, after: $after) {
					edges {
						node {` + environmentVariableFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[EnvironmentVariable], error) {
		var data struct {
			Workspace *struct {
				EnvironmentVariables *Connection[EnvironmentVariable] `json:"environmentVariables"`
			} `json:"workspace"`
		}
		variables := variableScope(map[string]any{
			"workspaceUid": nullable(workspaceUID),
			"first":        MaxPageSize,
			"after":        after,
		}, environmentSlug)
		err := c.Execute(ctx, Request{Query: query, Variables: variables, WorkspaceUID: workspaceUID}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.EnvironmentVariables, nil
	})
}

// SetEnvironmentVariables writes variables, by name, in one scope; mode is
// VariableModeMerge or VariableModeReplace. It returns the names it added, gave a new value
// or deleted: none when the scope already held these values.
func (c *Client) SetEnvironmentVariables(ctx context.Context, workspaceUID, environmentSlug string, values map[string]string, mode string) ([]string, error) {
	list := make([]map[string]any, 0, len(values))
	for name, value := range values {
		list = append(list, map[string]any{"name": name, "value": value})
	}
	input := variableScope(map[string]any{"variables": list, "mode": mode}, environmentSlug)
	var data struct {
		SetEnvironmentVariables *struct {
			ChangedNames []string `json:"changedNames"`
		} `json:"setEnvironmentVariables"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminSetEnvironmentVariables($input: SetEnvironmentVariablesInput!) {
				setEnvironmentVariables(input: $input) {
					changedNames
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.SetEnvironmentVariables == nil {
		return nil, fmt.Errorf("the API returned no result for setEnvironmentVariables")
	}
	return data.SetEnvironmentVariables.ChangedNames, nil
}

// DeleteEnvironmentVariables deletes variables of one scope. Names that don't exist are
// ignored. It returns the names that existed.
func (c *Client) DeleteEnvironmentVariables(ctx context.Context, workspaceUID, environmentSlug string, names []string) ([]string, error) {
	input := variableScope(map[string]any{"names": names}, environmentSlug)
	var data struct {
		DeleteEnvironmentVariables *struct {
			DeletedNames []string `json:"deletedNames"`
		} `json:"deleteEnvironmentVariables"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteEnvironmentVariables($input: DeleteEnvironmentVariablesInput!) {
				deleteEnvironmentVariables(input: $input) {
					deletedNames
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.DeleteEnvironmentVariables == nil {
		return nil, fmt.Errorf("the API returned no result for deleteEnvironmentVariables")
	}
	return data.DeleteEnvironmentVariables.DeletedNames, nil
}

// RenameEnvironmentVariable renames a variable and keeps its value. CONFLICT when another
// variable has newName; NOT_FOUND when neither name exists. When only newName exists, it
// succeeds and changes nothing, so a retry is safe.
func (c *Client) RenameEnvironmentVariable(ctx context.Context, workspaceUID, environmentSlug, name, newName string) (*EnvironmentVariable, error) {
	input := variableScope(map[string]any{"name": name, "newName": newName}, environmentSlug)
	var data struct {
		RenameEnvironmentVariable *struct {
			Variable *EnvironmentVariable `json:"variable"`
		} `json:"renameEnvironmentVariable"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminRenameEnvironmentVariable($input: RenameEnvironmentVariableInput!) {
				renameEnvironmentVariable(input: $input) {
					variable {` + environmentVariableFields + `}
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.RenameEnvironmentVariable == nil || data.RenameEnvironmentVariable.Variable == nil {
		return nil, fmt.Errorf("the API returned no variable for renameEnvironmentVariable")
	}
	return data.RenameEnvironmentVariable.Variable, nil
}
