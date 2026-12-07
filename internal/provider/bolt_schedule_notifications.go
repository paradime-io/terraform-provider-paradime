package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// A notification kind is how a schedule's run results reach one kind of destination: its
// Terraform attribute, the attribute naming the destination, and whether it names a team.
type notificationKind struct {
	attribute   string
	target      string
	targetDoc   string
	hasTeam     bool
	description string
}

var (
	emailNotifications = notificationKind{
		attribute:   "email_notifications",
		target:      "address",
		targetDoc:   "The email address to send to.",
		description: "Emails the schedule sends when a run ends in one of `events`.",
	}
	slackNotifications = notificationKind{
		attribute: "slack_notifications",
		target:    "channel",
		targetDoc: "The Slack channel to post to, such as `#data-alerts`. Slack must be connected to the account " +
			"(Paradime settings, Integrations).",
		description: "Slack messages the schedule sends when a run ends in one of `events`.",
	}
	teamsNotifications = notificationKind{
		attribute: "teams_notifications",
		target:    "channel",
		targetDoc: "With `team`, a channel of that team that Paradime's bot posts to. Without, the name of an incoming " +
			"webhook added in the workspace's Microsoft Teams settings.",
		hasTeam:     true,
		description: "Microsoft Teams messages the schedule sends when a run ends in one of `events`.",
	}
	notificationKinds = []notificationKind{emailNotifications, slackNotifications, teamsNotifications}
)

const (
	notificationEventsDoc   = "The run outcomes that send it: `passed`, `failed` and `sla` (an SLA breach)."
	notificationTemplateDoc = "The slug of the message template to use; Paradime's default message when left out."
	notificationTeamDoc     = "The Microsoft Teams team whose `channel` Paradime's bot posts to. Leave it out when `channel` " +
		"names an incoming webhook."
)

func (k notificationKind) objectType() types.ObjectType {
	attrs := map[string]attr.Type{
		k.target:        types.StringType,
		"events":        types.SetType{ElemType: types.StringType},
		"template_slug": types.StringType,
	}
	if k.hasTeam {
		attrs["team"] = types.StringType
	}
	return types.ObjectType{AttrTypes: attrs}
}

// resourceAttribute is the resource's attribute: Terraform owns the list, so leaving it out
// removes every notification of its kind.
func (k notificationKind) resourceAttribute() schema.SetNestedAttribute {
	text := func(description string, required bool) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description,
			Required:            required,
			Optional:            !required,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		}
	}
	attrs := map[string]schema.Attribute{
		k.target: text(k.targetDoc, true),
		"events": schema.SetAttribute{
			MarkdownDescription: notificationEventsDoc,
			Required:            true,
			ElementType:         types.StringType,
			Validators: []validator.Set{
				setvalidator.SizeAtLeast(1),
				setvalidator.ValueStringsAre(stringvalidator.OneOf(client.TriggerOnEvents...)),
			},
		},
		"template_slug": text(notificationTemplateDoc, false),
	}
	if k.hasTeam {
		attrs["team"] = text(notificationTeamDoc, false)
	}
	return schema.SetNestedAttribute{
		MarkdownDescription: k.description + " Defaults to none.",
		Optional:            true,
		Computed:            true,
		Default:             setdefault.StaticValue(types.SetValueMust(k.objectType(), []attr.Value{})),
		NestedObject:        schema.NestedAttributeObject{Attributes: attrs},
	}
}

func (k notificationKind) of(n *client.BoltScheduleNotifications) []client.BoltScheduleNotification {
	if n == nil {
		return nil
	}
	switch k.attribute {
	case emailNotifications.attribute:
		return n.Email
	case slackNotifications.attribute:
		return n.Slack
	}
	return n.Teams
}

// value is the set of the API's notifications of this kind.
func (k notificationKind) value(ctx context.Context, n *client.BoltScheduleNotifications) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics
	elems := []attr.Value{}
	for _, item := range k.of(n) {
		events := item.Events
		if events == nil {
			events = []string{}
		}
		eventSet, d := types.SetValueFrom(ctx, types.StringType, events)
		diags.Append(d...)
		values := map[string]attr.Value{
			k.target:        types.StringValue(item.Channel),
			"events":        eventSet,
			"template_slug": types.StringPointerValue(item.TemplateSlug),
		}
		if k.hasTeam {
			values["team"] = types.StringPointerValue(item.Team)
		}
		obj, d := types.ObjectValue(k.objectType().AttrTypes, values)
		diags.Append(d...)
		elems = append(elems, obj)
	}
	set, d := types.SetValue(k.objectType(), elems)
	diags.Append(d...)
	return set, diags
}

// items reads the configured notifications of this kind; an unknown or null set is none.
func (k notificationKind) items(ctx context.Context, set types.Set) ([]client.BoltScheduleNotification, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := []client.BoltScheduleNotification{}
	if set.IsNull() || set.IsUnknown() {
		return items, diags
	}
	for _, elem := range set.Elements() {
		obj, ok := elem.(basetypes.ObjectValue)
		if !ok {
			continue
		}
		attrs := obj.Attributes()
		text := func(name string) types.String {
			v, _ := attrs[name].(types.String)
			return v
		}
		item := client.BoltScheduleNotification{
			Channel:      text(k.target).ValueString(),
			TemplateSlug: optionalString(text("template_slug")),
		}
		if k.hasTeam {
			item.Team = optionalString(text("team"))
		}
		if events, ok := attrs["events"].(types.Set); ok {
			diags.Append(events.ElementsAs(ctx, &item.Events, false)...)
		}
		items = append(items, item)
	}
	return items, diags
}
