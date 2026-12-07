package provider

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

func init() {
	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, handleEnvironmentVariables)
}

type fakeAccount struct {
	// busyWrites is how many variable writes to refuse as if another write held the scope.
	busyWrites int
}

var fakeAccounts sync.Map

// account returns f's account-wide state; call it with f's lock held.
func (f *fakeAPI) account() *fakeAccount {
	v, _ := fakeAccounts.LoadOrStore(f, &fakeAccount{})
	return v.(*fakeAccount)
}

var fakeVariableName = regexp.MustCompile(client.VariableNamePattern)

// variables returns ws's variables by scope: "" for the workspace's, else an environment slug.
func variables(ws *fakeWorkspace) map[string]map[string]string {
	return extState(ws, "environment_variables", func() map[string]map[string]string { return map[string]map[string]string{} })
}

func (f *fakeAPI) variableScope(ws *fakeWorkspace, scope, slug string, slugGiven bool) (map[string]string, *fakeError) {
	key := ""
	switch scope {
	case client.VariableScopeWorkspace:
		if slugGiven {
			return nil, &fakeError{client.CodeValidationFailed, "Leave `environmentSlug` out for WORKSPACE variables."}
		}
	default:
		if slug == "" {
			return nil, &fakeError{client.CodeValidationFailed, "ENVIRONMENT variables need the `environmentSlug` of their environment."}
		}
		if f.environments[slug] == nil {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This workspace has no environment with slug '%s'.", slug)}
		}
		key = slug
	}
	all := variables(ws)
	if all[key] == nil {
		all[key] = map[string]string{}
	}
	return all[key], nil
}

func scopeOf(m map[string]any) (scope, slug string, given bool) {
	scope, _ = m["scope"].(string)
	if scope == "" {
		scope = client.VariableScopeWorkspace
	}
	raw, given := m["environmentSlug"]
	given = given && raw != nil
	slug, _ = raw.(string)
	return scope, slug, given
}

func sortedNames(values map[string]string) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func handleEnvironmentVariables(f *fakeAPI, ws *fakeWorkspace, op string, vars map[string]any) (any, *fakeError, bool) {
	input, _ := vars["input"].(map[string]any)
	if op == "adminSetEnvironmentVariables" || op == "adminDeleteEnvironmentVariables" {
		if account := f.account(); account.busyWrites > 0 {
			account.busyWrites--
			return nil, &fakeError{client.CodeConflict, "Another change to these variables is in progress; retry."}, true
		}
	}
	switch op {
	case "adminEnvironmentVariables":
		scope, slug, given := scopeOf(vars)
		values, ferr := f.variableScope(ws, scope, slug, given)
		if ferr != nil {
			return nil, ferr, true
		}
		edges := []any{}
		for _, name := range sortedNames(values) {
			edges = append(edges, map[string]any{"node": map[string]any{"name": name, "isSet": true, "updatedAt": "2026-12-04T10:00:00Z"}})
		}
		return map[string]any{"workspace": map[string]any{"environmentVariables": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}}, nil, true
	case "adminSetEnvironmentVariables":
		scope, slug, given := scopeOf(input)
		values, ferr := f.variableScope(ws, scope, slug, given)
		if ferr != nil {
			return nil, ferr, true
		}
		list, _ := input["variables"].([]any)
		mode, _ := input["mode"].(string)
		if mode == client.VariableModeReplace && len(list) == 0 {
			return nil, &fakeError{client.CodeValidationFailed, "A REPLACE needs at least one variable."}, true
		}
		wanted := map[string]string{}
		for _, item := range list {
			v, _ := item.(map[string]any)
			name, _ := v["name"].(string)
			value, _ := v["value"].(string)
			switch {
			case !fakeVariableName.MatchString(name):
				return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%s' is not a valid variable name: start with a letter or `_`, then use letters, digits and `_`.", name)}, true
			case wanted[name] != "":
				return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%s' is set more than once.", name)}, true
			case value == "":
				return nil, &fakeError{client.CodeValidationFailed, "A value cannot be empty; delete a variable with `deleteEnvironmentVariables`."}, true
			case strings.ContainsRune(value, 0):
				return nil, &fakeError{client.CodeValidationFailed, "A value cannot contain a NUL character."}, true
			}
			wanted[name] = value
		}
		changed := map[string]bool{}
		if mode == client.VariableModeReplace {
			for name := range values {
				if _, keep := wanted[name]; !keep {
					delete(values, name)
					changed[name] = true
				}
			}
		}
		for name, value := range wanted {
			if values[name] != value {
				values[name] = value
				changed[name] = true
			}
		}
		names := []string{}
		for name := range changed {
			names = append(names, name)
		}
		sort.Strings(names)
		return map[string]any{"setEnvironmentVariables": map[string]any{"changedNames": names}}, nil, true
	case "adminDeleteEnvironmentVariables":
		scope, slug, given := scopeOf(input)
		values, ferr := f.variableScope(ws, scope, slug, given)
		if ferr != nil {
			return nil, ferr, true
		}
		deleted := []string{}
		list, _ := input["names"].([]any)
		for _, item := range list {
			name, _ := item.(string)
			if _, ok := values[name]; ok {
				delete(values, name)
				deleted = append(deleted, name)
			}
		}
		sort.Strings(deleted)
		return map[string]any{"deleteEnvironmentVariables": map[string]any{"deletedNames": deleted}}, nil, true
	case "adminRenameEnvironmentVariable":
		scope, slug, given := scopeOf(input)
		values, ferr := f.variableScope(ws, scope, slug, given)
		if ferr != nil {
			return nil, ferr, true
		}
		name, _ := input["name"].(string)
		newName, _ := input["newName"].(string)
		if !fakeVariableName.MatchString(newName) {
			return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%s' is not a valid variable name.", newName)}, true
		}
		_, hasOld := values[name]
		_, hasNew := values[newName]
		switch {
		case !hasOld && hasNew:
			// A finished rename: a retry is safe.
		case !hasOld:
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No variable is named '%s'.", name)}, true
		case name == newName:
		case hasNew:
			return nil, &fakeError{client.CodeConflict, fmt.Sprintf("A variable named '%s' already exists.", newName)}, true
		default:
			values[newName] = values[name]
			delete(values, name)
		}
		return map[string]any{"renameEnvironmentVariable": map[string]any{"variable": map[string]any{
			"name": newName, "isSet": true, "updatedAt": "2026-12-04T10:00:00Z",
		}}}, nil, true
	}
	return nil, nil, false
}
