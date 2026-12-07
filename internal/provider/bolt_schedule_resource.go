package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*boltScheduleResource)(nil)
	_ resource.ResourceWithConfigure   = (*boltScheduleResource)(nil)
	_ resource.ResourceWithImportState = (*boltScheduleResource)(nil)
)

// A cron expression has five fields; Paradime also takes `@daily`-style descriptors and OFF.
var (
	cronSchedule   = regexp.MustCompile(`^(?i:off)$|^@[a-z]+$|^\S+(?:\s+\S+){4}$`)
	singleLineText = regexp.MustCompile(`^[^\r\n]+$`)
)

func NewBoltScheduleResource() resource.Resource {
	return &boltScheduleResource{}
}

type boltScheduleResource struct {
	client *client.Client
}

type boltScheduleResourceModel struct {
	ID               types.String `tfsdk:"id"`
	WorkspaceUID     types.String `tfsdk:"workspace_uid"`
	Slug             types.String `tfsdk:"slug"`
	Name             types.String `tfsdk:"name"`
	Schedule         types.String `tfsdk:"schedule"`
	Timezone         types.String `tfsdk:"timezone"`
	Environment      types.String `tfsdk:"environment"`
	Commands         types.List   `tfsdk:"commands"`
	GitBranch        types.String `tfsdk:"git_branch"`
	OwnerEmail       types.String `tfsdk:"owner_email"`
	Description      types.String `tfsdk:"description"`
	SLASeconds       types.Int64  `tfsdk:"sla_seconds"`
	TriggerOnMerge   types.Bool   `tfsdk:"trigger_on_merge"`
	TriggerOnWebhook types.Bool   `tfsdk:"trigger_on_webhook"`
	TriggerAfter     types.Object `tfsdk:"trigger_after"`
	Suspended        types.Bool   `tfsdk:"suspended"`
	EmailNotify      types.Set    `tfsdk:"email_notifications"`
	SlackNotify      types.Set    `tfsdk:"slack_notifications"`
	TeamsNotify      types.Set    `tfsdk:"teams_notifications"`
	UpdatedAt        types.String `tfsdk:"updated_at"`
}

// notifications returns the model's attribute for each notification kind, in notificationKinds order.
func (m *boltScheduleResourceModel) notifications() []*types.Set {
	return []*types.Set{&m.EmailNotify, &m.SlackNotify, &m.TeamsNotify}
}

type triggerAfterModel struct {
	ScheduleSlug types.String `tfsdk:"schedule_slug"`
	On           types.List   `tfsdk:"on"`
}

var triggerAfterAttrTypes = map[string]attr.Type{
	"schedule_slug": types.StringType,
	"on":            types.ListType{ElemType: types.StringType},
}

func (r *boltScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bolt_schedule"
}

func (r *boltScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	optionalText := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description,
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Bolt schedule created through the API, as one created in the Paradime UI.\n\n" +
			"Paradime deploys a schedule in the background once it is saved, and the apply doesn't wait for that. When the deploy fails, " +
			"Paradime sends a Bolt system alert to the Bolt system alert destinations set in Paradime.\n\n" +
			"Schedules defined in the repository's `paradime_schedules.yml` can't be managed here: Paradime refuses to change or delete them " +
			"through the API. Change them in the repository.\n\n" +
			"Paradime replaces every setting when Terraform changes a schedule: settings this resource doesn't manage, such as " +
			"integrations and Turbo CI, are cleared. Manage a schedule either with Terraform or in the UI, not both.\n\n" +
			"Paradime never reuses the slug of a deleted schedule: after a destroy, give the schedule a new `slug`, or leave `slug` out.\n\n" +
			"Paradime refuses `dbt` commands in a workspace with no Bolt warehouse connection: give the schedule " +
			"`depends_on = [paradime_warehouse_connection...]` when Terraform creates both.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The schedule's slug.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the schedule belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the schedule.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The schedule's slug: its id in the API, in Trigger URLs and in runs. " +
					"Lowercase letters and digits in groups joined by single hyphens, at most 80 characters. " +
					"Paradime mints one when left out; set it so that a retried apply finds the schedule it created instead of " +
					"creating another. Changing it replaces the schedule.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, client.SlugMaxLength),
					stringvalidator.RegexMatches(regexp.MustCompile(client.SlugPattern),
						"must be lowercase letters and digits in groups joined by single hyphens"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIfConfigured(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("The display name, at most %d characters on one line. It never changes the slug.", client.ScheduleNameMaxLength),
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, client.ScheduleNameMaxLength),
					stringvalidator.RegexMatches(singleLineText, "must be one line"),
				},
			},
			"schedule": schema.StringAttribute{
				MarkdownDescription: "A five-field cron expression, such as `0 6 * * *`, an `@daily`-style descriptor, or `OFF` for no time-based runs.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(cronSchedule, "must be a five-field cron expression, an @-descriptor such as @daily, or OFF"),
				},
			},
			"timezone": optionalText("The timezone the cron expression runs in, such as `Europe/London`. Left out, it runs in UTC."),
			"environment": schema.StringAttribute{
				MarkdownDescription: "The slug of the Bolt environment the schedule runs in. Paradime refuses one the workspace doesn't have.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"commands": schema.ListAttribute{
				MarkdownDescription: "The commands each run runs, in order, such as `dbt build`.",
				Required:            true,
				ElementType:         types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"git_branch":  optionalText("The git branch the schedule runs. Left out, it runs the environment's branch."),
			"owner_email": optionalText("The email of the schedule's owner."),
			"description": optionalText("What the schedule is for."),
			"sla_seconds": schema.Int64Attribute{
				MarkdownDescription: "How long a run may take, in seconds, before it breaches its SLA.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"trigger_on_merge": schema.BoolAttribute{
				MarkdownDescription: "Whether a merge to the schedule's branch starts a run. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"trigger_on_webhook": schema.BoolAttribute{
				MarkdownDescription: "Marks the schedule as one its Trigger URLs (`paradime_bolt_trigger_url`) start, as the Paradime UI shows it. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"trigger_after": schema.SingleNestedAttribute{
				MarkdownDescription: "Starts the schedule when a run of another schedule ends. Paradime doesn't report this setting back, " +
					"so Terraform can't see it changed outside Terraform, and it is empty after an import.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"schedule_slug": schema.StringAttribute{
						MarkdownDescription: "The slug of the schedule whose runs start this one.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"on": schema.ListAttribute{
						MarkdownDescription: "The outcomes of its run that start this one: `passed`, `failed` and `sla` (an SLA breach).",
						Required:            true,
						ElementType:         types.StringType,
						Validators: []validator.List{
							listvalidator.SizeAtLeast(1),
							listvalidator.UniqueValues(),
							listvalidator.ValueStringsAre(stringvalidator.OneOf(client.TriggerOnEvents...)),
						},
					},
				},
			},
			"suspended": schema.BoolAttribute{
				MarkdownDescription: "Whether the schedule is paused: it starts no runs. Left out, Terraform leaves it as it is in Paradime " +
					"(`false` for a new schedule), so it can be paused and resumed in the UI.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the schedule was last saved.",
				Computed:            true,
			},
			emailNotifications.attribute: emailNotifications.resourceAttribute(),
			slackNotifications.attribute: slackNotifications.resourceAttribute(),
			teamsNotifications.attribute: teamsNotifications.resourceAttribute(),
		},
	}
}

func (r *boltScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// input sends suspended only when it changes: leaving it out keeps its value.
func (m *boltScheduleResourceModel) input(ctx context.Context, prior *boltScheduleResourceModel) (client.BoltScheduleInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	in := client.BoltScheduleInput{
		Name:             m.Name.ValueString(),
		Schedule:         m.Schedule.ValueString(),
		Environment:      m.Environment.ValueString(),
		Timezone:         optionalString(m.Timezone),
		GitBranch:        optionalString(m.GitBranch),
		OwnerEmail:       optionalString(m.OwnerEmail),
		Description:      optionalString(m.Description),
		TriggerOnMerge:   m.TriggerOnMerge.ValueBoolPointer(),
		TriggerOnWebhook: m.TriggerOnWebhook.ValueBoolPointer(),
	}
	diags.Append(m.Commands.ElementsAs(ctx, &in.Commands, false)...)
	if !m.SLASeconds.IsNull() && !m.SLASeconds.IsUnknown() {
		in.SLASeconds = m.SLASeconds.ValueInt64Pointer()
	}
	if !m.Suspended.IsUnknown() && (prior == nil || !m.Suspended.Equal(prior.Suspended)) {
		in.Suspended = m.Suspended.ValueBoolPointer()
	}
	if !m.TriggerAfter.IsNull() && !m.TriggerAfter.IsUnknown() {
		var after triggerAfterModel
		diags.Append(m.TriggerAfter.As(ctx, &after, basetypes.ObjectAsOptions{})...)
		trigger := &client.ScheduleTrigger{ScheduleSlug: after.ScheduleSlug.ValueString()}
		diags.Append(after.On.ElementsAs(ctx, &trigger.On, false)...)
		in.ScheduleTrigger = trigger
	}
	in.Notifications = &client.BoltScheduleNotifications{}
	targets := []*[]client.BoltScheduleNotification{&in.Notifications.Email, &in.Notifications.Slack, &in.Notifications.Teams}
	for i, kind := range notificationKinds {
		items, d := kind.items(ctx, *m.notifications()[i])
		diags.Append(d...)
		*targets[i] = items
	}
	return in, diags
}

func (r *boltScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan boltScheduleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	input, diags := plan.input(ctx, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	schedule, err := r.client.CreateBoltSchedule(ctx, ws, optionalString(plan.Slug), input)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) && isSet(plan.Slug) {
			err = r.conflictHint(ctx, ws, plan.Slug.ValueString(), err)
		}
		apiError(&resp.Diagnostics, "Could not create the Bolt schedule", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, schedule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *boltScheduleResource) conflictHint(ctx context.Context, ws, slug string, err error) error {
	existing, getErr := r.client.GetBoltSchedule(ctx, ws, slug)
	switch {
	case getErr == nil && existing != nil:
		return fmt.Errorf("%w\n\nA schedule with the slug %q already exists with other settings. To manage it, import it "+
			"(`terraform import <address> %s`, or an `import` block), or give it the same settings in the configuration", err, slug, slug)
	case strings.Contains(err.Error(), "YAML"):
		return fmt.Errorf("%w\n\n%q is a schedule defined in the repository's paradime_schedules.yml. Terraform manages only schedules "+
			"created in the UI or through the API: change it in the repository, or give this schedule another slug", err, slug)
	default:
		return fmt.Errorf("%w\n\nParadime never reuses the slug of a deleted schedule. Give this schedule another slug, or leave "+
			"slug out for Paradime to mint one", err)
	}
}

func (r *boltScheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state boltScheduleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	schedule, err := r.client.GetBoltSchedule(ctx, state.WorkspaceUID.ValueString(), slug)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Bolt schedule", err)
		return
	}
	if schedule == nil {
		// Name is null only right after an import.
		if state.Name.IsNull() {
			resp.Diagnostics.AddError("Bolt schedule not found",
				fmt.Sprintf("The workspace has no schedule created in the UI or through the API with the slug %q. "+
					"Schedules defined in the repository's paradime_schedules.yml can't be imported: change them in the repository.", slug))
			return
		}
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, schedule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *boltScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state boltScheduleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	input, diags := plan.input(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	schedule, err := r.client.UpdateBoltSchedule(ctx, plan.WorkspaceUID.ValueString(), slug, input)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) {
			err = fmt.Errorf("%w\n\n%q is now a schedule defined in the repository's paradime_schedules.yml, which Terraform can't change. "+
				"Change it in the repository, and stop managing it here: `terraform state rm <address>`, or a `removed` block", err, slug)
		}
		apiError(&resp.Diagnostics, "Could not update the Bolt schedule", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, schedule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *boltScheduleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state boltScheduleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	err := r.client.DeleteBoltSchedule(ctx, state.WorkspaceUID.ValueString(), slug)
	switch {
	case err == nil || client.IsNotFound(err):
	case client.HasCode(err, client.CodeConflict):
		resp.Diagnostics.AddWarning("The Bolt schedule was not deleted",
			fmt.Sprintf("%s\n\n%q is a schedule defined in the repository's paradime_schedules.yml. It was removed from the Terraform state "+
				"and stays in Paradime; remove it from the repository to delete it.", err, slug))
	default:
		apiError(&resp.Diagnostics, "Could not delete the Bolt schedule", err)
	}
}

func (r *boltScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, slug, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, slug = "", req.ID
	}
	if slug == "" || (found && workspaceUID == "") || strings.Contains(slug, "/") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <slug> or <workspace_uid>/<slug>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

// fromAPI keeps m's trigger_after: the API doesn't return it.
func (m *boltScheduleResourceModel) fromAPI(ctx context.Context, s *client.BoltSchedule) diag.Diagnostics {
	m.ID = types.StringValue(s.Slug)
	m.Slug = types.StringValue(s.Slug)
	m.Name = types.StringValue(s.Name)
	m.Schedule = stringPtrValue(s.Schedule)
	m.Timezone = stringPtrValue(s.Timezone)
	m.Environment = linkSlug(s.Environment)
	m.GitBranch = stringPtrValue(s.GitBranch)
	m.OwnerEmail = stringPtrValue(s.OwnerEmail)
	m.Description = stringPtrValue(s.Description)
	m.SLASeconds = types.Int64PointerValue(s.SLASeconds)
	m.Suspended = types.BoolValue(boolValue(s.IsSuspended))
	m.TriggerOnMerge = types.BoolValue(boolValue(s.TriggerOnMerge))
	m.TriggerOnWebhook = types.BoolValue(boolValue(s.TriggerOnWebhook))
	m.UpdatedAt = stringPtrValue(s.UpdatedAt)
	if m.TriggerAfter.IsUnknown() {
		m.TriggerAfter = types.ObjectNull(triggerAfterAttrTypes)
	}
	commands := s.Commands
	if commands == nil {
		commands = []string{}
	}
	var diags diag.Diagnostics
	m.Commands, diags = types.ListValueFrom(ctx, types.StringType, commands)
	for i, kind := range notificationKinds {
		set, d := kind.value(ctx, s.Notifications)
		diags.Append(d...)
		*m.notifications()[i] = set
	}
	return diags
}
