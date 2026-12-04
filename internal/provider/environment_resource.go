package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*environmentResource)(nil)
	_ resource.ResourceWithConfigure      = (*environmentResource)(nil)
	_ resource.ResourceWithImportState    = (*environmentResource)(nil)
	_ resource.ResourceWithValidateConfig = (*environmentResource)(nil)
)

// NewEnvironmentResource builds the paradime_environment resource.
func NewEnvironmentResource() resource.Resource {
	return &environmentResource{}
}

type environmentResource struct {
	client *client.Client
}

type environmentResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	WorkspaceUID       types.String `tfsdk:"workspace_uid"`
	Slug               types.String `tfsdk:"slug"`
	Type               types.String `tfsdk:"type"`
	Name               types.String `tfsdk:"name"`
	Branch             types.String `tfsdk:"branch"`
	DbtVersion         types.String `tfsdk:"dbt_version"`
	IsDefault          types.Bool   `tfsdk:"is_default"`
	DeferToEnvironment types.String `tfsdk:"defer_to_environment"`
	DeferToSchedule    types.String `tfsdk:"defer_to_schedule"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *environmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (r *environmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Bolt (`SCHEDULER`) or DinoAI agent (`AGENT`) environment in a Paradime workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The environment's slug.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the environment belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the environment.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The environment's slug: its id in the API, in schedules and in connections. " +
					"Paradime makes one from the name when left out. Set it so that a retried apply finds the environment " +
					"it created instead of creating another. Changing it replaces the environment.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIfConfigured(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "`SCHEDULER` for Bolt, `AGENT` for DinoAI agents. Changing it replaces the environment.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(client.EnvironmentTypeScheduler, client.EnvironmentTypeAgent)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The display name.",
				Required:            true,
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "The git branch the environment's runs use. When left out, Paradime uses the workspace's; " +
					"removing it from the configuration later keeps the current value.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"dbt_version": schema.StringAttribute{
				MarkdownDescription: "The dbt version the environment's runs use. When left out, Paradime uses the workspace's; " +
					"removing it from the configuration later keeps the current value.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether this is the default environment of its type. Only `true` can be set: to move the " +
					"default, set `is_default = true` on another environment. Left out, it is read from Paradime.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"defer_to_environment": schema.StringAttribute{
				MarkdownDescription: "For an `AGENT` environment: the slug of a Bolt environment whose latest run its runs defer to. Conflicts with `defer_to_schedule`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.ConflictsWith(path.MatchRoot("defer_to_schedule")),
					stringvalidator.LengthAtLeast(1),
				},
			},
			"defer_to_schedule": schema.StringAttribute{
				MarkdownDescription: "For an `AGENT` environment: the slug of a Bolt schedule whose runs its runs defer to. Conflicts with `defer_to_environment`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the environment was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *environmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *environmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg environmentResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.IsDefault.IsNull() && !cfg.IsDefault.IsUnknown() && !cfg.IsDefault.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("is_default"), "is_default can only be true",
			"An environment stops being the default when another one becomes it. Set is_default = true on the environment that should be the default, and leave it out here.")
	}
	if !cfg.Type.IsUnknown() && cfg.Type.ValueString() != client.EnvironmentTypeAgent {
		for _, attr := range []struct {
			name  string
			value types.String
		}{{"defer_to_environment", cfg.DeferToEnvironment}, {"defer_to_schedule", cfg.DeferToSchedule}} {
			if !attr.value.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(attr.name), "Only agent environments defer",
					attr.name+" can only be set on an environment of type AGENT.")
			}
		}
	}
}

func (r *environmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan environmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()

	env, err := r.client.CreateEnvironment(ctx, ws, client.CreateEnvironmentInput{
		Type:       plan.Type.ValueString(),
		Name:       plan.Name.ValueString(),
		Slug:       optionalString(plan.Slug),
		Branch:     optionalString(plan.Branch),
		DbtVersion: optionalString(plan.DbtVersion),
	})
	if err != nil {
		apiError(&resp.Diagnostics, "Could not create the Paradime environment", err)
		return
	}

	// Save the environment now: if a later step fails, Terraform tracks it as tainted
	// instead of losing it.
	state := plan
	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.IsDefault.ValueBool() && !boolValue(env.IsDefault) {
		env, err = r.client.SetDefaultEnvironment(ctx, ws, env.Slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not make the Paradime environment the default", err)
			return
		}
	}
	if !plan.DeferToEnvironment.IsNull() || !plan.DeferToSchedule.IsNull() {
		env, err = r.client.SetAgentEnvironmentDeferTarget(ctx, ws, env.Slug, plan.DeferToEnvironment.ValueString(), plan.DeferToSchedule.ValueString())
		if err != nil {
			apiError(&resp.Diagnostics, "Could not set what the Paradime environment defers to", err)
			return
		}
	}

	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *environmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state environmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	env, err := r.client.GetEnvironment(ctx, state.WorkspaceUID.ValueString(), state.Slug.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Paradime environment", err)
		return
	}
	if env == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *environmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state environmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	slug := state.Slug.ValueString()

	var env *client.Environment
	var err error

	changes := map[string]*string{}
	if !plan.Name.Equal(state.Name) {
		changes["name"] = optionalString(plan.Name)
	}
	if !plan.Branch.IsUnknown() && !plan.Branch.Equal(state.Branch) {
		changes["branch"] = optionalString(plan.Branch)
	}
	if !plan.DbtVersion.IsUnknown() && !plan.DbtVersion.Equal(state.DbtVersion) {
		changes["dbtVersion"] = optionalString(plan.DbtVersion)
	}
	if len(changes) > 0 {
		env, err = r.client.UpdateEnvironment(ctx, ws, client.UpdateEnvironmentInput{Slug: slug, Set: changes})
		if err != nil {
			apiError(&resp.Diagnostics, "Could not update the Paradime environment", err)
			return
		}
	}

	if plan.IsDefault.ValueBool() && !state.IsDefault.ValueBool() {
		env, err = r.client.SetDefaultEnvironment(ctx, ws, slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not make the Paradime environment the default", err)
			return
		}
	}

	if !plan.DeferToEnvironment.Equal(state.DeferToEnvironment) || !plan.DeferToSchedule.Equal(state.DeferToSchedule) {
		env, err = r.client.SetAgentEnvironmentDeferTarget(ctx, ws, slug, plan.DeferToEnvironment.ValueString(), plan.DeferToSchedule.ValueString())
		if err != nil {
			apiError(&resp.Diagnostics, "Could not set what the Paradime environment defers to", err)
			return
		}
	}

	if env == nil {
		env, err = r.client.GetEnvironment(ctx, ws, slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not read the Paradime environment", err)
			return
		}
		if env == nil {
			resp.Diagnostics.AddError("Paradime environment not found", fmt.Sprintf("The environment %q no longer exists.", slug))
			return
		}
	}
	plan.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state environmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteEnvironment(ctx, state.WorkspaceUID.ValueString(), state.Slug.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not delete the Paradime environment", err)
	}
}

// ImportState takes the environment's slug, or `<workspace_uid>/<slug>` for a company token
// managing another workspace than the provider's.
func (r *environmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, slug, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, slug = "", req.ID
	}
	if slug == "" || (found && workspaceUID == "") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <slug> or <workspace_uid>/<slug>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

// fromAPI copies what the API returned into m, keeping m's configuration-only fields.
func (m *environmentResourceModel) fromAPI(env *client.Environment) {
	m.ID = types.StringValue(env.Slug)
	m.Slug = types.StringValue(env.Slug)
	m.Type = types.StringValue(env.Type)
	m.Name = types.StringValue(env.Name)
	m.Branch = stringPtrValue(env.Branch)
	m.DbtVersion = stringPtrValue(env.DbtVersion)
	m.IsDefault = types.BoolValue(boolValue(env.IsDefault))
	m.CreatedAt = stringPtrValue(env.CreatedAt)
	// Only agent environments defer. Reading the link for another type would show drift on
	// attributes their configuration can't set.
	if env.Type == client.EnvironmentTypeAgent {
		m.DeferToEnvironment = linkSlug(env.DeferEnvironment)
		m.DeferToSchedule = linkSlug(env.DeferSchedule)
	} else {
		m.DeferToEnvironment = types.StringNull()
		m.DeferToSchedule = types.StringNull()
	}
}

func boolValue(b *bool) bool {
	return b != nil && *b
}
