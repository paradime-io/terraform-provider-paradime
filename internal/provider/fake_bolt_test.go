package provider

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

type fakeBolt struct {
	schedules map[string]*fakeSchedule
	deleted   map[string]bool
	yaml      map[string]bool
	urls      map[string]*fakeTriggerURL
	gone      map[string]bool
	next      int
	seeded    bool
}

type fakeSchedule struct {
	Slug      string
	Settings  map[string]any
	Suspended bool
	Updated   int
}

type fakeTriggerURL struct {
	PublicID, Name, ScheduleSlug, Secret string
	Enabled                              bool
	Order, SecretVersion                 int
}

var fakeScheduleSettings = []string{
	"name", "schedule", "timezone", "environment", "commands", "gitBranch", "ownerEmail",
	"description", "slaSeconds", "triggerOnMerge", "triggerOnWebhook", "scheduleTrigger", "notifications",
}

var fakeTimezones = map[string]bool{"UTC": true, "Europe/London": true, "America/New_York": true}

func init() {
	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, (*fakeAPI).handleBolt)
}

func boltOf(ws *fakeWorkspace) *fakeBolt {
	return extState(ws, "bolt", func() *fakeBolt {
		return &fakeBolt{
			schedules: map[string]*fakeSchedule{}, deleted: map[string]bool{}, yaml: map[string]bool{},
			urls: map[string]*fakeTriggerURL{}, gone: map[string]bool{},
		}
	})
}

func (f *fakeAPI) handleBolt(ws *fakeWorkspace, op string, variables map[string]any) (data any, ferr *fakeError, handled bool) {
	b := boltOf(ws)
	if !b.seeded && ws == f.workspaces["ws-1"] {
		for slug := range f.schedules {
			b.yaml[slug] = true
		}
		b.seeded = true
	}
	input, _ := variables["input"].(map[string]any)
	switch op {
	case "adminBoltSchedules":
		slugs := make([]string, 0, len(b.schedules))
		for slug := range b.schedules {
			slugs = append(slugs, slug)
		}
		sort.Strings(slugs)
		edges := []any{}
		for _, slug := range slugs {
			edges = append(edges, map[string]any{"node": f.scheduleNode(b.schedules[slug])})
		}
		return map[string]any{"workspace": map[string]any{"boltSchedules": fakeConnectionPage(edges)}}, nil, true
	case "adminCreateBoltScheduleDefinition":
		s, ferr := f.createSchedule(b, input)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createBoltScheduleDefinition": map[string]any{"schedule": f.scheduleNode(s)}}, nil, true
	case "adminUpdateBoltScheduleDefinition":
		s, ferr := f.updateSchedule(b, input)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"updateBoltScheduleDefinition": map[string]any{"schedule": f.scheduleNode(s)}}, nil, true
	case "adminDeleteBoltScheduleDefinition":
		slug, _ := input["slug"].(string)
		if b.schedules[slug] == nil {
			switch {
			case b.yaml[slug]:
				return nil, fakeYAMLSchedule(slug, "remove"), true
			case !b.deleted[slug]:
				return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No schedule with slug '%s'.", slug)}, true
			}
		}
		delete(b.schedules, slug)
		b.deleted[slug] = true
		return map[string]any{"deleteBoltScheduleDefinition": map[string]any{"deletedSlug": slug}}, nil, true
	case "adminTriggerUrls":
		slug, _ := variables["scheduleSlug"].(string)
		var urls []*fakeTriggerURL
		for _, u := range b.urls {
			if u.ScheduleSlug == slug {
				urls = append(urls, u)
			}
		}
		sort.Slice(urls, func(i, j int) bool { return urls[i].Order < urls[j].Order })
		edges := []any{}
		for _, u := range urls {
			edges = append(edges, map[string]any{"node": f.triggerURLNode(b, u, true)})
		}
		return map[string]any{"workspace": map[string]any{"triggerUrls": fakeConnectionPage(edges)}}, nil, true
	case "adminCreateTriggerUrl":
		u, ferr := createTriggerURL(b, input)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createTriggerUrl": map[string]any{"triggerUrl": f.triggerURLNode(b, u, true), "secret": u.Secret}}, nil, true
	case "adminRotateTriggerUrlSecret", "adminPauseTriggerUrl", "adminResumeTriggerUrl", "adminDeleteTriggerUrl":
		publicID, _ := input["publicId"].(string)
		field := strings.ToLower(op[5:6]) + op[6:]
		u := b.urls[publicID]
		if u == nil {
			if op == "adminDeleteTriggerUrl" && b.gone[publicID] {
				return map[string]any{field: map[string]any{"deletedPublicId": publicID}}, nil, true
			}
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No Trigger URL with publicId '%s' in this workspace.", publicID)}, true
		}
		switch op {
		case "adminDeleteTriggerUrl":
			delete(b.urls, publicID)
			b.gone[publicID] = true
			return map[string]any{field: map[string]any{"deletedPublicId": publicID}}, nil, true
		case "adminRotateTriggerUrlSecret":
			u.SecretVersion++
			u.Secret = fmt.Sprintf("secret-%s-%d", u.PublicID, u.SecretVersion)
			// Paradime returns the schedule null from every Trigger URL mutation but the create.
			return map[string]any{field: map[string]any{"triggerUrl": f.triggerURLNode(b, u, false), "secret": u.Secret}}, nil, true
		default:
			u.Enabled = op == "adminResumeTriggerUrl"
			return map[string]any{field: map[string]any{"triggerUrl": f.triggerURLNode(b, u, false)}}, nil, true
		}
	}
	return nil, nil, false
}

func fakeConnectionPage(edges []any) map[string]any {
	return map[string]any{"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false}}
}

func fakeYAMLSchedule(slug, action string) *fakeError {
	return &fakeError{client.CodeConflict, fmt.Sprintf("Schedule '%s' is defined in YAML; %s it in the repository and deploy it with `deployBoltSchedules`.", slug, action)}
}

func (f *fakeAPI) scheduleSpec(slug string, input map[string]any) (map[string]any, *fakeError) {
	invalid := func(format string, args ...any) *fakeError {
		return &fakeError{client.CodeValidationFailed, slug + ": " + fmt.Sprintf(format, args...)}
	}
	spec, _ := input["schedule"].(map[string]any)
	settings := map[string]any{}
	for _, name := range fakeScheduleSettings {
		settings[name] = spec[name]
	}
	for _, name := range []string{"triggerOnMerge", "triggerOnWebhook"} {
		if settings[name] == nil {
			settings[name] = false
		}
	}
	commands, _ := spec["commands"].([]any)
	if len(commands) == 0 {
		return nil, &fakeError{client.CodeValidationFailed, "Provide exactly one of `commands` or `commandConfigs`."}
	}
	env, _ := spec["environment"].(string)
	if e := f.environments[env]; e == nil || e.Type != client.EnvironmentTypeScheduler {
		return nil, invalid("Environment '%s' does not match any Bolt environment in this workspace.", env)
	}
	cron, _ := spec["schedule"].(string)
	if !strings.EqualFold(cron, "off") && !strings.HasPrefix(cron, "@") && len(strings.Fields(cron)) != 5 {
		return nil, invalid("Schedule '%s' is not a valid cron schedule - it must have exactly 5 fields (minute, hour, day of month, month, day of week).", cron)
	}
	if tz, ok := spec["timezone"].(string); ok && !fakeTimezones[tz] {
		return nil, invalid("Timezone '%s' is not supported.", tz)
	}
	if trigger, ok := spec["scheduleTrigger"].(map[string]any); ok {
		if trigger["enabled"] != true {
			settings["scheduleTrigger"] = nil
		} else if name, _ := trigger["scheduleName"].(string); name == "" {
			return nil, &fakeError{client.CodeValidationFailed, "A schedule trigger needs the parent schedule's slug."}
		} else {
			on, ok := trigger["triggerOn"].([]any)
			if !ok {
				return nil, &fakeError{client.CodeValidationFailed, "The schedule is not valid: trigger_on: none is not an allowed value"}
			}
			for _, event := range on {
				if event != "failed" && event != "passed" && event != "sla" {
					return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("The schedule is not valid: '%v' not a valid event", event)}
				}
			}
		}
	}
	notifications, ferr := fakeNotifications(spec["notifications"])
	if ferr != nil {
		return nil, ferr
	}
	settings["notifications"] = notifications
	connected := false
	for _, c := range f.connections {
		connected = connected || c.Scope == client.ScopeScheduler
	}
	for _, command := range commands {
		if s, _ := command.(string); strings.HasPrefix(s, "dbt") && !connected {
			return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("This workspace has no data warehouse connection, so it cannot run '%s'.", s)}
		}
	}
	return settings, nil
}

// fakeNotifications stores notifications as Paradime does: events lowercased and sorted, each
// list without duplicates and sorted by channel.
func fakeNotifications(v any) (map[string]any, *fakeError) {
	input, _ := v.(map[string]any)
	out := map[string]any{}
	for _, key := range []string{"emailNotifications", "slackNotifications", "teamsNotifications"} {
		items, _ := input[key].([]any)
		seen := map[string]bool{}
		list := []any{}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			channel, _ := item["channel"].(string)
			team, hasTeam := item["team"].(string)
			if hasTeam && key != "teamsNotifications" {
				return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("The schedule is not valid: notifications entry '%s' has a 'team'; a team only applies to Microsoft Teams entries", channel)}
			}
			events := []string{}
			for _, e := range stringsOf(item["events"]) {
				e = strings.ToLower(e)
				if e != "failed" && e != "passed" && e != "sla" {
					return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("The schedule is not valid: '%s' not a valid event", e)}
				}
				events = append(events, e)
			}
			sort.Strings(events)
			id := fmt.Sprint(channel, events, team)
			if seen[id] {
				continue
			}
			seen[id] = true
			entry := map[string]any{"channel": channel, "events": events, "templateSlug": item["templateSlug"], "team": nil}
			if hasTeam {
				entry["team"] = team
			}
			list = append(list, entry)
		}
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i].(map[string]any), list[j].(map[string]any)
			return fmt.Sprint(a["channel"], a["team"]) < fmt.Sprint(b["channel"], b["team"])
		})
		out[key] = list
	}
	return out, nil
}

func stringsOf(v any) []string {
	list, _ := v.([]any)
	out := []string{}
	for _, item := range list {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func (f *fakeAPI) createSchedule(b *fakeBolt, input map[string]any) (*fakeSchedule, *fakeError) {
	slug, given := input["slug"].(string)
	if given {
		if !fakeSlugRule.MatchString(slug) || len(slug) > client.SlugMaxLength {
			return nil, &fakeError{client.CodeValidationFailed, "A schedule slug is lowercase letters and digits in groups joined by single hyphens, at most 80 characters."}
		}
		if b.schedules[slug] == nil && b.yaml[slug] {
			return nil, fakeYAMLSchedule(slug, "change")
		}
		if b.schedules[slug] == nil && b.deleted[slug] {
			return nil, &fakeError{client.CodeConflict, fmt.Sprintf("A deleted schedule had slug '%s'; slugs are never reused. Choose another.", slug)}
		}
	} else {
		b.next++
		slug = fmt.Sprintf("minted-%d", b.next)
	}
	settings, ferr := f.scheduleSpec(slug, input)
	if ferr != nil {
		return nil, ferr
	}
	spec, _ := input["schedule"].(map[string]any)
	suspended, _ := spec["suspended"].(bool)
	if existing := b.schedules[slug]; existing != nil {
		if !reflect.DeepEqual(existing.Settings, settings) || existing.Suspended != suspended {
			return nil, &fakeError{client.CodeConflict, fmt.Sprintf("A schedule with slug '%s' already exists with other settings.", slug)}
		}
		return existing, nil
	}
	b.next++
	s := &fakeSchedule{Slug: slug, Settings: settings, Suspended: suspended, Updated: b.next}
	b.schedules[slug] = s
	return s, nil
}

func (f *fakeAPI) updateSchedule(b *fakeBolt, input map[string]any) (*fakeSchedule, *fakeError) {
	slug, _ := input["slug"].(string)
	s := b.schedules[slug]
	if s == nil {
		if b.yaml[slug] {
			return nil, fakeYAMLSchedule(slug, "change")
		}
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No schedule with slug '%s'.", slug)}
	}
	settings, ferr := f.scheduleSpec(slug, input)
	if ferr != nil {
		return nil, ferr
	}
	spec, _ := input["schedule"].(map[string]any)
	suspended := s.Suspended
	if v, ok := spec["suspended"].(bool); ok {
		suspended = v
	}
	if !reflect.DeepEqual(s.Settings, settings) || s.Suspended != suspended {
		b.next++
		s.Settings, s.Suspended, s.Updated = settings, suspended, b.next
	}
	return s, nil
}

func (f *fakeAPI) scheduleNode(s *fakeSchedule) map[string]any {
	node := map[string]any{
		"slug": s.Slug, "isSuspended": s.Suspended, "updatedAt": fmt.Sprintf("2026-12-04T10:00:%02dZ", s.Updated%60),
	}
	for _, name := range fakeScheduleSettings {
		if name != "scheduleTrigger" {
			node[name] = s.Settings[name]
		}
	}
	if name, _ := s.Settings["name"].(string); name == "" {
		node["name"] = s.Slug
	}
	node["environment"] = nil
	if env := f.environments[fmt.Sprint(s.Settings["environment"])]; env != nil {
		node["environment"] = map[string]any{"slug": env.Slug, "name": env.Name}
	}
	return node
}

func createTriggerURL(b *fakeBolt, input map[string]any) (*fakeTriggerURL, *fakeError) {
	slug, _ := input["scheduleSlug"].(string)
	name := strings.TrimSpace(fmt.Sprint(input["name"]))
	if name == "" || len(name) > client.TriggerURLNameMaxLength {
		return nil, &fakeError{client.CodeValidationFailed, "A Trigger URL name must be between 1 and 100 characters."}
	}
	if b.schedules[slug] == nil && !b.yaml[slug] {
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No schedule with slug '%s'.", slug)}
	}
	for _, u := range b.urls {
		if u.ScheduleSlug == slug && strings.TrimSpace(u.Name) == name {
			return nil, &fakeError{client.CodeConflict, "This schedule already has a Trigger URL with this name; its secret can't be shown again. Rotate it with `rotateTriggerUrlSecret`."}
		}
	}
	b.next++
	id := fmt.Sprintf("whk_%d", b.next)
	u := &fakeTriggerURL{PublicID: id, Name: name, ScheduleSlug: slug, Enabled: true, Order: b.next, SecretVersion: 1, Secret: "secret-" + id + "-1"}
	b.urls[id] = u
	return u, nil
}

func (f *fakeAPI) triggerURLNode(b *fakeBolt, u *fakeTriggerURL, withSchedule bool) map[string]any {
	var schedule any
	if s := b.schedules[u.ScheduleSlug]; withSchedule && s != nil {
		schedule = map[string]any{"slug": s.Slug, "name": s.Settings["name"]}
	}
	return map[string]any{
		"publicId": u.PublicID, "name": u.Name, "isEnabled": u.Enabled,
		"url":      "https://api.paradime.example/api/v1/company/webhook/in/" + u.PublicID,
		"schedule": schedule, "createdAt": "2026-12-04T10:00:00Z", "lastEventAt": nil, "hasSecret": true,
		"secretUpdatedAt": fmt.Sprintf("2026-12-04T11:00:%02dZ", u.SecretVersion),
	}
}

func (f *fakeAPI) addBoltConnection() {
	f.do(func() {
		f.workspaces["ws-1"].connections[connectionKey(client.ScopeScheduler, "production", client.DefaultConnectionID)] = &fakeConnection{
			Scope: client.ScopeScheduler, EnvironmentSlug: "production", ConnectionID: client.DefaultConnectionID,
			IsDefault: true, Adapter: "duckdb", Settings: map[string]any{"connectionType": "DUCKDB", "schema": "main"},
			Secrets: map[string]string{"profile": "path: ':memory:'"},
		}
	})
}

func (f *fakeAPI) bolt() *fakeBolt { return boltOf(f.workspaces["ws-1"]) }
