package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*boltTriggerURLResource)(nil)
	_ resource.ResourceWithConfigure   = (*boltTriggerURLResource)(nil)
	_ resource.ResourceWithImportState = (*boltTriggerURLResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*boltTriggerURLResource)(nil)
)

// NewBoltTriggerURLResource builds the paradime_bolt_trigger_url resource.
func NewBoltTriggerURLResource() resource.Resource {
	return &boltTriggerURLResource{}
}

type boltTriggerURLResource struct {
	client *client.Client
}

type boltTriggerURLResourceModel struct {
	ID                types.String `tfsdk:"id"`
	WorkspaceUID      types.String `tfsdk:"workspace_uid"`
	ScheduleSlug      types.String `tfsdk:"schedule_slug"`
	Name              types.String `tfsdk:"name"`
	Paused            types.Bool   `tfsdk:"paused"`
	RotateWhenChanged types.Map    `tfsdk:"rotate_when_changed"`
	URL               types.String `tfsdk:"url"`
	Secret            types.String `tfsdk:"secret"`
	SecretUpdatedAt   types.String `tfsdk:"secret_updated_at"`
	CreatedAt         types.String `tfsdk:"created_at"`
	LastEventAt       types.String `tfsdk:"last_event_at"`
}

func (r *boltTriggerURLResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bolt_trigger_url"
}

func (r *boltTriggerURLResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Trigger URL: a URL that starts a Bolt schedule when it receives a request carrying its secret, sent as " +
			"`Authorization: Bearer <secret>`.\n\n" +
			"Paradime shows the secret only when it creates or rotates it, so Terraform keeps it in the state: protect the state. " +
			"After an import, `secret` is empty: change `rotate_when_changed` to get a new one.\n\n" +
			"A Trigger URL can start any deployed schedule, including one defined in the repository's `paradime_schedules.yml`. " +
			"Deleting the schedule leaves its Trigger URLs in place, starting nothing.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The Trigger URL's public id, the last part of its URL.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the schedule belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the Trigger URL.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"schedule_slug": schema.StringAttribute{
				MarkdownDescription: "The slug of the schedule the URL starts. Changing it replaces the Trigger URL: the new one has another URL and secret.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("The URL's name, at most %d characters, unique among the schedule's Trigger URLs. "+
					"Paradime can't rename a Trigger URL: changing it replaces the Trigger URL.", client.TriggerURLNameMaxLength),
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, client.TriggerURLNameMaxLength),
					stringvalidator.RegexMatches(trimmedName, "must not be blank, or start or end with whitespace"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"paused": schema.BoolAttribute{
				MarkdownDescription: "Whether the URL is paused: a request to it starts no run. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"rotate_when_changed": schema.MapAttribute{
				MarkdownDescription: "Any values, such as a date. Changing them after the URL is created gives it a new secret and keeps its URL; " +
					"the old secret stops working at once.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"url": schema.StringAttribute{
				MarkdownDescription: "The address to send requests to.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"secret": schema.StringAttribute{
				MarkdownDescription: "The URL's secret. Empty after an import.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"secret_updated_at": schema.StringAttribute{
				MarkdownDescription: "When the secret was last set.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the Trigger URL was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"last_event_at": schema.StringAttribute{
				MarkdownDescription: "When the URL last received a request.",
				Computed:            true,
			},
		},
	}
}

func (r *boltTriggerURLResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan marks the secret unknown when rotate_when_changed changes on an existing URL.
func (r *boltTriggerURLResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state boltTriggerURLResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || plan.RotateWhenChanged.Equal(state.RotateWhenChanged) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret"), types.StringUnknown())...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret_updated_at"), types.StringUnknown())...)
}

func (r *boltTriggerURLResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan boltTriggerURLResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, slug, name := plan.WorkspaceUID.ValueString(), plan.ScheduleSlug.ValueString(), plan.Name.ValueString()
	paused := plan.Paused.ValueBool()

	url, secret, err := r.client.CreateTriggerURL(ctx, ws, slug, name)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) {
			err = r.conflictHint(ctx, ws, slug, name, err)
		}
		apiError(&resp.Diagnostics, "Could not create the Trigger URL", err)
		return
	}
	// Save it with its secret right away: Paradime never shows the secret again.
	plan.Secret = types.StringValue(secret)
	plan.fromAPI(url)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !paused {
		return
	}
	url, err = r.client.PauseTriggerURL(ctx, ws, url.PublicID)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not pause the Trigger URL", err)
		return
	}
	plan.fromAPI(url)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// conflictHint explains a CONFLICT from creating a Trigger URL: the name is taken.
func (r *boltTriggerURLResource) conflictHint(ctx context.Context, ws, slug, name string, err error) error {
	urls, listErr := r.client.ListTriggerURLs(ctx, ws, slug)
	if listErr != nil {
		return err
	}
	for _, url := range urls {
		if strings.TrimSpace(url.Name) == name {
			return fmt.Errorf("%w\n\nTo manage the Trigger URL %q, import it (`terraform import <address> %s/%s`, or an `import` block); "+
				"an imported Trigger URL has no secret until rotate_when_changed changes. Or give this one another name", err, name, slug, url.PublicID)
		}
	}
	return err
}

func (r *boltTriggerURLResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state boltTriggerURLResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug, publicID := state.ScheduleSlug.ValueString(), state.ID.ValueString()
	url, err := r.client.GetTriggerURL(ctx, state.WorkspaceUID.ValueString(), slug, publicID)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Trigger URL", err)
		return
	}
	if url == nil {
		// Right after an import, the name is not set yet.
		if state.Name.IsNull() {
			resp.Diagnostics.AddError("Trigger URL not found",
				fmt.Sprintf("The schedule %q has no Trigger URL with the public id %q.", slug, publicID))
			return
		}
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(url)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *boltTriggerURLResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state boltTriggerURLResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, publicID := plan.WorkspaceUID.ValueString(), state.ID.ValueString()

	// Only paused and rotate_when_changed change in place.
	var latest *client.TriggerURL
	var err error
	if !plan.Paused.Equal(state.Paused) {
		if plan.Paused.ValueBool() {
			latest, err = r.client.PauseTriggerURL(ctx, ws, publicID)
		} else {
			latest, err = r.client.ResumeTriggerURL(ctx, ws, publicID)
		}
		if err != nil {
			apiError(&resp.Diagnostics, "Could not pause or resume the Trigger URL", err)
			return
		}
	}
	plan.Secret = state.Secret
	if !plan.RotateWhenChanged.Equal(state.RotateWhenChanged) {
		var secret string
		latest, secret, err = r.client.RotateTriggerURLSecret(ctx, ws, publicID)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not rotate the Trigger URL's secret", err)
			return
		}
		plan.Secret = types.StringValue(secret)
	}
	if latest == nil {
		latest, err = r.client.GetTriggerURL(ctx, ws, state.ScheduleSlug.ValueString(), publicID)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not read the Trigger URL", err)
			return
		}
		if latest == nil {
			resp.Diagnostics.AddError("Trigger URL not found", fmt.Sprintf("The Trigger URL %q no longer exists.", publicID))
			return
		}
	}
	plan.fromAPI(latest)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *boltTriggerURLResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state boltTriggerURLResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteTriggerURL(ctx, state.WorkspaceUID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not delete the Trigger URL", err)
	}
}

// ImportState takes `<schedule_slug>/<public_id>`, or `<workspace_uid>/<schedule_slug>/<public_id>`
// for a company token managing another workspace than the provider's.
func (r *boltTriggerURLResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	var workspaceUID string
	if len(parts) == 3 {
		workspaceUID, parts = parts[0], parts[1:]
	}
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || (len(strings.Split(req.ID, "/")) == 3 && workspaceUID == "") {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected <schedule_slug>/<public_id> or <workspace_uid>/<schedule_slug>/<public_id>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("schedule_slug"), parts[0])...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

// fromAPI copies what the API returned into m. The API never returns the secret, and
// returns the schedule only from some calls: both keep m's values.
func (m *boltTriggerURLResourceModel) fromAPI(url *client.TriggerURL) {
	m.ID = types.StringValue(url.PublicID)
	m.Name = types.StringValue(url.Name)
	m.Paused = types.BoolValue(url.IsEnabled != nil && !*url.IsEnabled)
	m.URL = stringPtrValue(url.URL)
	m.CreatedAt = stringPtrValue(url.CreatedAt)
	m.LastEventAt = stringPtrValue(url.LastEventAt)
	m.SecretUpdatedAt = stringPtrValue(url.SecretUpdatedAt)
	if m.Secret.IsUnknown() {
		m.Secret = types.StringNull()
	}
}
