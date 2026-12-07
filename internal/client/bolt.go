package client

import (
	"context"
	"fmt"
)

// TriggerOnEvents are the outcomes of a schedule's run that can start another schedule or send
// a notification.
var TriggerOnEvents = []string{"failed", "passed", "sla"}

// ScheduleOff is the cron value of a schedule with no time-based runs.
const ScheduleOff = "OFF"

// ScheduleNameMaxLength is the longest display name a schedule takes.
const ScheduleNameMaxLength = 128

// TriggerURLNameMaxLength is the longest Trigger URL name.
const TriggerURLNameMaxLength = 100

const boltScheduleFields = `
	slug
	name
	schedule
	timezone
	environment {` + linkFields + `}
	gitBranch
	ownerEmail
	description
	slaSeconds
	commands
	isSuspended
	triggerOnMerge
	triggerOnWebhook
	notifications {
		emailNotifications {` + boltScheduleNotificationFields + `}
		slackNotifications {` + boltScheduleNotificationFields + `}
		teamsNotifications {` + boltScheduleNotificationFields + `}
	}
	updatedAt
`

const boltScheduleNotificationFields = `
	channel
	events
	templateSlug
	team
`

var boltScheduleLinks = []string{"environment"}

// BoltSchedule is a Bolt schedule created in the UI or through the API.
type BoltSchedule struct {
	Slug     string  `json:"slug"`
	Name     string  `json:"name"`
	Schedule *string `json:"schedule"`
	Timezone *string `json:"timezone"`
	// Environment is null when the environment no longer exists.
	Environment      *Link    `json:"environment"`
	GitBranch        *string  `json:"gitBranch"`
	OwnerEmail       *string  `json:"ownerEmail"`
	Description      *string  `json:"description"`
	SLASeconds       *int64   `json:"slaSeconds"`
	Commands         []string `json:"commands"`
	IsSuspended      *bool    `json:"isSuspended"`
	TriggerOnMerge   *bool    `json:"triggerOnMerge"`
	TriggerOnWebhook *bool    `json:"triggerOnWebhook"`
	// Notifications is null only from a server that doesn't report them.
	Notifications *BoltScheduleNotifications `json:"notifications"`
	UpdatedAt     *string                    `json:"updatedAt"`
}

// BoltScheduleNotifications is where a schedule sends its run results.
type BoltScheduleNotifications struct {
	Email []BoltScheduleNotification `json:"emailNotifications"`
	Slack []BoltScheduleNotification `json:"slackNotifications"`
	Teams []BoltScheduleNotification `json:"teamsNotifications"`
}

// BoltScheduleNotification is one place a schedule sends its run results, and the run events
// (TriggerOnEvents) that send them.
type BoltScheduleNotification struct {
	// Channel is the email address, Slack channel, or Microsoft Teams channel or incoming
	// webhook name.
	Channel      string   `json:"channel"`
	Events       []string `json:"events"`
	TemplateSlug *string  `json:"templateSlug"`
	// Team is the Microsoft Teams team whose Channel Paradime's bot posts to; nil when Channel
	// is an incoming webhook name.
	Team *string `json:"team"`
}

func (n *BoltScheduleNotifications) body() map[string]any {
	list := func(items []BoltScheduleNotification) []map[string]any {
		out := []map[string]any{}
		for _, item := range items {
			events := item.Events
			if events == nil {
				events = []string{}
			}
			entry := map[string]any{"channel": item.Channel, "events": events}
			if item.TemplateSlug != nil {
				entry["templateSlug"] = *item.TemplateSlug
			}
			if item.Team != nil {
				entry["team"] = *item.Team
			}
			out = append(out, entry)
		}
		return out
	}
	return map[string]any{
		"emailNotifications": list(n.Email),
		"slackNotifications": list(n.Slack),
		"teamsNotifications": list(n.Teams),
	}
}

// ListBoltSchedules reads a workspace's UI and API schedules; YAML schedules are not listed.
func (c *Client) ListBoltSchedules(ctx context.Context, workspaceUID string) ([]BoltSchedule, error) {
	query := `
		query adminBoltSchedules($workspaceUid: String, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				boltSchedules(first: $first, after: $after) {
					edges {
						node {` + boltScheduleFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[BoltSchedule], error) {
		var data struct {
			Workspace *struct {
				BoltSchedules *Connection[BoltSchedule] `json:"boltSchedules"`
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
			LinkedFields: boltScheduleLinks,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.BoltSchedules, nil
	})
}

// GetBoltSchedule finds a UI or API schedule by slug; nil when there is none or it is defined in YAML.
func (c *Client) GetBoltSchedule(ctx context.Context, workspaceUID, slug string) (*BoltSchedule, error) {
	schedules, err := c.ListBoltSchedules(ctx, workspaceUID)
	if err != nil {
		return nil, err
	}
	for i := range schedules {
		if schedules[i].Slug == slug {
			return &schedules[i], nil
		}
	}
	return nil, nil
}

// ScheduleTrigger starts a schedule when another one's run ends in one of On.
type ScheduleTrigger struct {
	ScheduleSlug string
	On           []string
}

// BoltScheduleInput is a schedule's settings. A nil field takes the default on create and is
// cleared on update, except Suspended, which keeps its value.
type BoltScheduleInput struct {
	Name             string
	Schedule         string
	Environment      string
	Commands         []string
	Timezone         *string
	GitBranch        *string
	OwnerEmail       *string
	Description      *string
	SLASeconds       *int64
	TriggerOnMerge   *bool
	TriggerOnWebhook *bool
	Suspended        *bool
	ScheduleTrigger  *ScheduleTrigger
	Notifications    *BoltScheduleNotifications
}

func (in BoltScheduleInput) body() map[string]any {
	body := map[string]any{
		"name":        in.Name,
		"schedule":    in.Schedule,
		"environment": in.Environment,
		"commands":    in.Commands,
	}
	for name, value := range map[string]*string{
		"timezone":    in.Timezone,
		"gitBranch":   in.GitBranch,
		"ownerEmail":  in.OwnerEmail,
		"description": in.Description,
	} {
		if value != nil {
			body[name] = *value
		}
	}
	for name, value := range map[string]*bool{
		"triggerOnMerge":   in.TriggerOnMerge,
		"triggerOnWebhook": in.TriggerOnWebhook,
		"suspended":        in.Suspended,
	} {
		if value != nil {
			body[name] = *value
		}
	}
	if in.SLASeconds != nil {
		body["slaSeconds"] = *in.SLASeconds
	}
	if in.Notifications != nil {
		body["notifications"] = in.Notifications.body()
	}
	if in.ScheduleTrigger != nil {
		on := in.ScheduleTrigger.On
		if on == nil {
			on = []string{}
		}
		// scheduleName carries the parent's slug.
		body["scheduleTrigger"] = map[string]any{
			"enabled":      true,
			"scheduleName": in.ScheduleTrigger.ScheduleSlug,
			"triggerOn":    on,
		}
	}
	return body
}

// CreateBoltSchedule creates and deploys a schedule; Paradime mints the slug when nil. A slug
// in use with other settings, or used before, is a CONFLICT.
func (c *Client) CreateBoltSchedule(ctx context.Context, workspaceUID string, slug *string, input BoltScheduleInput) (*BoltSchedule, error) {
	body := map[string]any{"schedule": input.body()}
	if slug != nil {
		body["slug"] = *slug
	}
	return c.mutateBoltSchedule(ctx, workspaceUID, "createBoltScheduleDefinition", body)
}

// UpdateBoltSchedule replaces a schedule's settings and redeploys it; a YAML schedule is a CONFLICT.
func (c *Client) UpdateBoltSchedule(ctx context.Context, workspaceUID, slug string, input BoltScheduleInput) (*BoltSchedule, error) {
	return c.mutateBoltSchedule(ctx, workspaceUID, "updateBoltScheduleDefinition", map[string]any{
		"slug":     slug,
		"schedule": input.body(),
	})
}

// DeleteBoltSchedule deletes a schedule; deleting it again is not an error.
func (c *Client) DeleteBoltSchedule(ctx context.Context, workspaceUID, slug string) error {
	var data struct {
		DeleteBoltScheduleDefinition *struct {
			DeletedSlug string `json:"deletedSlug"`
		} `json:"deleteBoltScheduleDefinition"`
	}
	return c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteBoltScheduleDefinition($input: DeleteBoltScheduleDefinitionInput!) {
				deleteBoltScheduleDefinition(input: $input) { deletedSlug }
			}`,
		Variables:    map[string]any{"input": map[string]any{"slug": slug}},
		WorkspaceUID: workspaceUID,
	}, &data)
}

func (c *Client) mutateBoltSchedule(ctx context.Context, workspaceUID, mutation string, input map[string]any) (*BoltSchedule, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				schedule {%[3]s}
			}
		}`, upperFirst(mutation), mutation, boltScheduleFields)
	var data map[string]*struct {
		Schedule *BoltSchedule `json:"schedule"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
		LinkedFields: boltScheduleLinks,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].Schedule == nil {
		return nil, fmt.Errorf("the API returned no schedule for %s", mutation)
	}
	return data[mutation].Schedule, nil
}

const triggerURLFields = `
	publicId
	name
	isEnabled
	url
	schedule {` + linkFields + `}
	createdAt
	lastEventAt
	hasSecret
	secretUpdatedAt
`

var triggerURLLinks = []string{"schedule"}

// TriggerURL is a URL that starts a Bolt schedule. Its secret is never read back.
type TriggerURL struct {
	PublicID  string  `json:"publicId"`
	Name      string  `json:"name"`
	IsEnabled *bool   `json:"isEnabled"`
	URL       *string `json:"url"`
	// Schedule is null when the schedule no longer exists, and in mutation results other
	// than createTriggerUrl.
	Schedule        *Link   `json:"schedule"`
	CreatedAt       *string `json:"createdAt"`
	LastEventAt     *string `json:"lastEventAt"`
	HasSecret       *bool   `json:"hasSecret"`
	SecretUpdatedAt *string `json:"secretUpdatedAt"`
}

// ListTriggerURLs reads a schedule's Trigger URLs, oldest first.
func (c *Client) ListTriggerURLs(ctx context.Context, workspaceUID, scheduleSlug string) ([]TriggerURL, error) {
	query := `
		query adminTriggerUrls($workspaceUid: String, $scheduleSlug: String!, $first: Int, $after: String) {
			workspace(workspaceUid: $workspaceUid) {
				triggerUrls(scheduleSlug: $scheduleSlug, first: $first, after: $after) {
					edges {
						node {` + triggerURLFields + `}
					}` + connectionFields + `
				}
			}
		}`
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[TriggerURL], error) {
		var data struct {
			Workspace *struct {
				TriggerURLs *Connection[TriggerURL] `json:"triggerUrls"`
			} `json:"workspace"`
		}
		err := c.Execute(ctx, Request{
			Query: query,
			Variables: map[string]any{
				"workspaceUid": nullable(workspaceUID),
				"scheduleSlug": scheduleSlug,
				"first":        MaxPageSize,
				"after":        after,
			},
			WorkspaceUID: workspaceUID,
			LinkedFields: triggerURLLinks,
		}, &data)
		if err != nil || data.Workspace == nil {
			return nil, err
		}
		return data.Workspace.TriggerURLs, nil
	})
}

// GetTriggerURL finds one of a schedule's Trigger URLs by its public id; nil when it has none.
func (c *Client) GetTriggerURL(ctx context.Context, workspaceUID, scheduleSlug, publicID string) (*TriggerURL, error) {
	urls, err := c.ListTriggerURLs(ctx, workspaceUID, scheduleSlug)
	if err != nil {
		return nil, err
	}
	for i := range urls {
		if urls[i].PublicID == publicID {
			return &urls[i], nil
		}
	}
	return nil, nil
}

// CreateTriggerURL creates a Trigger URL for a schedule and returns its one-time secret.
func (c *Client) CreateTriggerURL(ctx context.Context, workspaceUID, scheduleSlug, name string) (*TriggerURL, string, error) {
	return c.mutateTriggerURLWithSecret(ctx, workspaceUID, "createTriggerUrl", map[string]any{
		"scheduleSlug": scheduleSlug,
		"name":         name,
	})
}

// RotateTriggerURLSecret gives a Trigger URL a new secret and returns it.
func (c *Client) RotateTriggerURLSecret(ctx context.Context, workspaceUID, publicID string) (*TriggerURL, string, error) {
	return c.mutateTriggerURLWithSecret(ctx, workspaceUID, "rotateTriggerUrlSecret", map[string]any{"publicId": publicID})
}

// PauseTriggerURL pauses a Trigger URL so that requests to it start no run.
func (c *Client) PauseTriggerURL(ctx context.Context, workspaceUID, publicID string) (*TriggerURL, error) {
	return c.mutateTriggerURL(ctx, workspaceUID, "pauseTriggerUrl", publicID)
}

// ResumeTriggerURL resumes a paused Trigger URL.
func (c *Client) ResumeTriggerURL(ctx context.Context, workspaceUID, publicID string) (*TriggerURL, error) {
	return c.mutateTriggerURL(ctx, workspaceUID, "resumeTriggerUrl", publicID)
}

// DeleteTriggerURL deletes a Trigger URL; deleting it again is not an error.
func (c *Client) DeleteTriggerURL(ctx context.Context, workspaceUID, publicID string) error {
	var data struct {
		DeleteTriggerURL *struct {
			DeletedPublicID string `json:"deletedPublicId"`
		} `json:"deleteTriggerUrl"`
	}
	return c.Execute(ctx, Request{
		Query: `
			mutation adminDeleteTriggerUrl($input: DeleteTriggerUrlInput!) {
				deleteTriggerUrl(input: $input) { deletedPublicId }
			}`,
		Variables:    map[string]any{"input": map[string]any{"publicId": publicID}},
		WorkspaceUID: workspaceUID,
	}, &data)
}

func (c *Client) mutateTriggerURL(ctx context.Context, workspaceUID, mutation, publicID string) (*TriggerURL, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				triggerUrl {%[3]s}
			}
		}`, upperFirst(mutation), mutation, triggerURLFields)
	var data map[string]*struct {
		TriggerURL *TriggerURL `json:"triggerUrl"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": map[string]any{"publicId": publicID}},
		WorkspaceUID: workspaceUID,
		LinkedFields: triggerURLLinks,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].TriggerURL == nil {
		return nil, fmt.Errorf("the API returned no Trigger URL for %s", mutation)
	}
	return data[mutation].TriggerURL, nil
}

func (c *Client) mutateTriggerURLWithSecret(ctx context.Context, workspaceUID, mutation string, input map[string]any) (*TriggerURL, string, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				triggerUrl {%[3]s}
				secret
			}
		}`, upperFirst(mutation), mutation, triggerURLFields)
	var data map[string]*struct {
		TriggerURL *TriggerURL `json:"triggerUrl"`
		Secret     string      `json:"secret"`
	}
	err := c.Execute(ctx, Request{
		Query:        query,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
		LinkedFields: triggerURLLinks,
	}, &data)
	if err != nil {
		return nil, "", err
	}
	if data[mutation] == nil || data[mutation].TriggerURL == nil || data[mutation].Secret == "" {
		return nil, "", fmt.Errorf("the API returned no Trigger URL or secret for %s", mutation)
	}
	return data[mutation].TriggerURL, data[mutation].Secret, nil
}
