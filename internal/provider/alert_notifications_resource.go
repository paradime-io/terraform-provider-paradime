package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*alertNotificationsResource)(nil)
	_ resource.ResourceWithConfigure   = (*alertNotificationsResource)(nil)
	_ resource.ResourceWithImportState = (*alertNotificationsResource)(nil)
)

// NewAlertNotificationsResource builds the paradime_alert_notifications resource.
func NewAlertNotificationsResource() resource.Resource {
	return &alertNotificationsResource{}
}

type alertNotificationsResource struct {
	client *client.Client
}

type alertNotificationsModel struct {
	ID                   types.String `tfsdk:"id"`
	WorkspaceUID         types.String `tfsdk:"workspace_uid"`
	EmailWorkspaceAdmins types.Bool   `tfsdk:"email_workspace_admins"`
	SlackChannelIDs      types.Set    `tfsdk:"slack_channel_ids"`
	SlackUserIDs         types.Set    `tfsdk:"slack_user_ids"`
}

func (r *alertNotificationsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_alert_notifications"
}

func emptyStringSet() types.Set { return types.SetValueMust(types.StringType, []attr.Value{}) }

func (r *alertNotificationsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Where a Paradime workspace's Bolt system alerts go: the alerts Paradime sends about Bolt " +
			"schedules and their runs. One per workspace.\n\n" +
			"Creating it overwrites the settings it manages; destroying it resets them to Paradime's defaults: no " +
			"Slack destinations, and no emails to the workspace admins.\n\n" +
			"Paradime also keeps email addresses, Microsoft Teams destinations, and how often it sends each kind of alert " +
			"(at most once a day unless changed). The API doesn't expose them: they are set in Paradime only, and Terraform leaves them as they are.\n\n" +
			"Slack must be connected to the account before alerts can go to Slack. Connecting it needs a company admin " +
			"in a browser (Paradime settings, Integrations), so Terraform doesn't manage it; Paradime refuses Slack ids " +
			"while it isn't connected. Paradime refuses Slack destinations while the " +
			"workspace has Teams destinations.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The workspace's uid.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the resource.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"email_workspace_admins": schema.BoolAttribute{
				MarkdownDescription: "Whether alerts go by email to every member with a workspace admin role. Defaults to `false`, Paradime's default.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"slack_channel_ids": schema.SetAttribute{
				MarkdownDescription: "The ids of the Slack channels alerts go to, such as `C0123456789`; not their names. Defaults to none.",
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(emptyStringSet()),
				Validators:          []validator.Set{setvalidator.ValueStringsAre(slackID{user: false})},
			},
			"slack_user_ids": schema.SetAttribute{
				MarkdownDescription: "The ids of the Slack users alerts go to as direct messages, such as `U0123456789`. Defaults to none.",
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(emptyStringSet()),
				Validators:          []validator.Set{setvalidator.ValueStringsAre(slackID{user: true})},
			},
		},
	}
}

func (r *alertNotificationsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *alertNotificationsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan alertNotificationsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	uid, err := workspaceUIDOf(ctx, r.client, plan.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace", err)
		return
	}
	plan.ID = types.StringValue(uid)
	r.set(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *alertNotificationsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alertNotificationsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	notifications, err := r.client.GetAlertNotifications(ctx, state.WorkspaceUID.ValueString(), client.AlertCategoryBoltSystem)
	if client.IsNotFound(err) || (err == nil && notifications == nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the alert notifications", err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, notifications)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *alertNotificationsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan alertNotificationsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.set(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *alertNotificationsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alertNotificationsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Reset to Paradime's defaults: nobody is notified.
	off := false
	_, err := r.client.SetAlertNotifications(ctx, state.WorkspaceUID.ValueString(), client.SetAlertNotificationsInput{
		Category: client.AlertCategoryBoltSystem,
		Slack:    &client.SlackAlertDestination{},
		Email:    &off,
	})
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not reset the alert notifications", err)
	}
}

// set sends m's destinations and reads back what Paradime saved.
func (r *alertNotificationsResource) set(ctx context.Context, m *alertNotificationsModel, diags *diag.Diagnostics) {
	var channels, users []string
	diags.Append(m.SlackChannelIDs.ElementsAs(ctx, &channels, false)...)
	diags.Append(m.SlackUserIDs.ElementsAs(ctx, &users, false)...)
	if diags.HasError() {
		return
	}
	sort.Strings(channels)
	sort.Strings(users)
	email := m.EmailWorkspaceAdmins.ValueBool()
	notifications, err := r.client.SetAlertNotifications(ctx, m.WorkspaceUID.ValueString(), client.SetAlertNotificationsInput{
		Category: client.AlertCategoryBoltSystem,
		Slack:    &client.SlackAlertDestination{ChannelIDs: channels, UserIDs: users},
		Email:    &email,
	})
	if err != nil {
		apiError(diags, "Could not set the alert notifications", err)
		return
	}
	diags.Append(m.fromAPI(ctx, notifications)...)
}

// ImportState takes the workspace's uid.
func (r *alertNotificationsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the workspace's uid, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	// workspace_uid is left out for the provider's own workspace, as in its configuration.
	own, err := workspaceUIDOf(ctx, r.client, "")
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the provider's workspace", err)
		return
	}
	if req.ID != own {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), req.ID)...)
	}
}

func (m *alertNotificationsModel) fromAPI(ctx context.Context, n *client.AlertNotifications) diag.Diagnostics {
	var diags, d diag.Diagnostics
	m.EmailWorkspaceAdmins = types.BoolValue(n.Email != nil && boolValue(n.Email.IsEnabled))
	var channels, users []string
	if n.Slack != nil {
		channels, users = n.Slack.ChannelIDs, n.Slack.UserIDs
	}
	m.SlackChannelIDs, d = types.SetValueFrom(ctx, types.StringType, nonNilStrings(channels))
	diags.Append(d...)
	m.SlackUserIDs, d = types.SetValueFrom(ctx, types.StringType, nonNilStrings(users))
	diags.Append(d...)
	return diags
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// workspaceUIDOf returns uid, or, when empty, the uid of the provider's workspace.
func workspaceUIDOf(ctx context.Context, c *client.Client, uid string) (string, error) {
	if uid = c.Workspace(uid); uid != "" {
		return uid, nil
	}
	ws, err := c.GetWorkspace(ctx, "")
	if err != nil {
		return "", err
	}
	if ws == nil {
		return "", fmt.Errorf("the API returned no workspace for the provider's credentials")
	}
	return ws.UID, nil
}

// slackID refuses a Slack id Paradime would store differently: Paradime keeps channel and
// user ids in one list, and reads an id starting with U or W back as a user's.
type slackID struct{ user bool }

func (v slackID) Description(context.Context) string {
	if v.user {
		return "must be a Slack user id, starting with U or W"
	}
	return "must be a Slack channel id, not starting with U or W"
}

func (v slackID) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v slackID) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	id := req.ConfigValue.ValueString()
	switch {
	case id == "" || strings.TrimSpace(id) != id:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Slack id", fmt.Sprintf("%q is blank or starts or ends with whitespace.", id))
	case v.user && !client.IsSlackUserID(id):
		resp.Diagnostics.AddAttributeError(req.Path, "Not a Slack user id",
			fmt.Sprintf("%q is not a Slack user id: those start with U, or W on Enterprise Grid. Put a channel id in `slack_channel_ids`.", id))
	case !v.user && client.IsSlackUserID(id):
		resp.Diagnostics.AddAttributeError(req.Path, "Not a Slack channel id",
			fmt.Sprintf("%q is a Slack user id: Paradime sends alerts to it as a direct message. Put it in `slack_user_ids`.", id))
	}
}
