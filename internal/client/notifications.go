package client

import (
	"context"
	"fmt"
	"strings"
)

// AlertCategoryBoltSystem is the alerts Paradime sends about Bolt schedules and their runs.
const AlertCategoryBoltSystem = "BOLT_SYSTEM"

// IsSlackUserID reports whether id is a Slack user id rather than a channel id. Paradime
// stores both in one list and tells them apart by this prefix when it reads them back.
func IsSlackUserID(id string) bool {
	return strings.HasPrefix(id, "U") || strings.HasPrefix(id, "W")
}

const alertNotificationsFields = `
	category
	slack {
		channelIds
		userIds
	}
	email {
		isEnabled
	}
`

// SlackAlertDestination is the Slack channels and users an alert goes to.
type SlackAlertDestination struct {
	ChannelIDs []string `json:"channelIds"`
	UserIDs    []string `json:"userIds"`
}

// EmailAlertDestination is whether an alert goes to the workspace's admins by email.
type EmailAlertDestination struct {
	IsEnabled *bool `json:"isEnabled"`
}

// AlertNotifications is where one category of a workspace's alerts goes.
type AlertNotifications struct {
	Category string                 `json:"category"`
	Slack    *SlackAlertDestination `json:"slack"`
	Email    *EmailAlertDestination `json:"email"`
}

// GetAlertNotifications reads where one category of a workspace's alerts goes; nil when the
// server returned none.
func (c *Client) GetAlertNotifications(ctx context.Context, workspaceUID, category string) (*AlertNotifications, error) {
	var data struct {
		Workspace *struct {
			AlertNotifications *AlertNotifications `json:"alertNotifications"`
		} `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminAlertNotifications($workspaceUid: String, $category: AlertCategory!) {
				workspace(workspaceUid: $workspaceUid) {
					alertNotifications(category: $category) {` + alertNotificationsFields + `}
				}
			}`,
		Variables:    map[string]any{"workspaceUid": nullable(workspaceUID), "category": category},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil || data.Workspace == nil {
		return nil, err
	}
	return data.Workspace.AlertNotifications, nil
}

// SetAlertNotificationsInput routes one category of a workspace's alerts. A destination
// left nil keeps its value; one given replaces it, so empty lists remove every Slack
// destination.
type SetAlertNotificationsInput struct {
	Category string
	Slack    *SlackAlertDestination
	Email    *bool
}

// SetAlertNotifications sets where one category of a workspace's alerts goes. Slack ids are
// refused while Slack is not connected to the account.
func (c *Client) SetAlertNotifications(ctx context.Context, workspaceUID string, input SetAlertNotificationsInput) (*AlertNotifications, error) {
	body := map[string]any{"category": input.Category}
	if input.Slack != nil {
		body["slack"] = map[string]any{
			"channelIds": nonNil(input.Slack.ChannelIDs),
			"userIds":    nonNil(input.Slack.UserIDs),
		}
	}
	if input.Email != nil {
		body["email"] = map[string]any{"isEnabled": *input.Email}
	}
	var data struct {
		SetAlertNotifications *struct {
			AlertNotifications *AlertNotifications `json:"alertNotifications"`
		} `json:"setAlertNotifications"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminSetAlertNotifications($input: SetAlertNotificationsInput!) {
				setAlertNotifications(input: $input) {
					alertNotifications {` + alertNotificationsFields + `}
				}
			}`,
		Variables:    map[string]any{"input": body},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.SetAlertNotifications == nil || data.SetAlertNotifications.AlertNotifications == nil {
		return nil, fmt.Errorf("the API returned no alert notifications for setAlertNotifications")
	}
	return data.SetAlertNotifications.AlertNotifications, nil
}

// nonNil sends a nil list as an empty one.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
