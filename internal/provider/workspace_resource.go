package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*workspaceResource)(nil)
	_ resource.ResourceWithConfigure   = (*workspaceResource)(nil)
	_ resource.ResourceWithImportState = (*workspaceResource)(nil)
)

// NewWorkspaceResource builds the paradime_workspace resource.
func NewWorkspaceResource() resource.Resource {
	return &workspaceResource{}
}

type workspaceResource struct {
	client *client.Client
}

type workspaceResourceModel struct {
	ID                       types.String `tfsdk:"id"`
	Name                     types.String `tfsdk:"name"`
	DbtVersion               types.String `tfsdk:"dbt_version"`
	DbtPartialParsing        types.Bool   `tfsdk:"dbt_partial_parsing"`
	DefaultBranch            types.String `tfsdk:"default_branch"`
	ScheduleDeploymentBranch types.String `tfsdk:"schedule_deployment_branch"`
	SupportedDbtVersions     types.List   `tfsdk:"supported_dbt_versions"`
	CreatedAt                types.String `tfsdk:"created_at"`
	DefaultBoltEnvironment   types.String `tfsdk:"default_bolt_environment"`
	DefaultAgentEnvironment  types.String `tfsdk:"default_agent_environment"`
}

func (r *workspaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (r *workspaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Paradime workspace. Needs a company token (`prdm_cmp_...`) with the Workspace admin " +
			"capabilities, on the Enterprise plan. Creating a workspace gives the token access to it: give its `id` " +
			"to the `workspace_uid` of the resources that go in it.\n\n" +
			"A new workspace has no members, a default Bolt environment and a default agent environment, with " +
			"generated slugs (`default_bolt_environment`, `default_agent_environment`). Destroying the resource " +
			"deletes the workspace and everything in it; Paradime can't restore it, and refuses to delete the " +
			"account's last workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The workspace's uid.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The workspace's name, unique among the account's workspaces, ignoring case.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(trimmedName, "must not be blank or start or end with whitespace")},
			},
			"dbt_version": schema.StringAttribute{
				MarkdownDescription: "The dbt version to run, one of `supported_dbt_versions`. Defaults to the latest. " +
					"Changing it restarts the workspace's editors and redeploys its Bolt schedules. Removing it from the " +
					"configuration keeps the current version.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"dbt_partial_parsing": schema.BoolAttribute{
				MarkdownDescription: "Whether dbt uses partial parsing. Paradime's default: false. Removing it from the configuration keeps the current value.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"default_branch": schema.StringAttribute{
				MarkdownDescription: "The git branch Paradime treats as the repository's default. Unset, Paradime uses the repository's. Changing it reparses the Bolt schedules.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"schedule_deployment_branch": schema.StringAttribute{
				MarkdownDescription: "The git branch Bolt schedules deploy from. Unset, they deploy from the default branch. Changing it reparses the Bolt schedules.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"supported_dbt_versions": schema.ListAttribute{
				MarkdownDescription: "The dbt versions the workspace can run.",
				ElementType:         types.StringType,
				Computed:            true,
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the workspace was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"default_bolt_environment": schema.StringAttribute{
				MarkdownDescription: "The slug of the workspace's default Bolt environment. A new workspace's is generated; older workspaces' is `production`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"default_agent_environment": schema.StringAttribute{
				MarkdownDescription: "The slug of the workspace's default agent environment.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *workspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *workspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := plan.Name.ValueString()

	// Paradime returns an existing workspace of the same name in place of creating one:
	// refuse to take one over, which a destroy would then delete.
	existing, err := r.client.ListWorkspaces(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspaces", err)
		return
	}
	for _, ws := range existing {
		if strings.EqualFold(ws.Name, name) {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Workspace already exists",
				fmt.Sprintf("Workspace %q (uid %s) already has this name. Import it to manage it: `terraform import <address> %s`, or an `import` block.", ws.Name, ws.UID, ws.UID))
			return
		}
	}

	ws, err := r.client.CreateWorkspace(ctx, name, plan.DbtVersion.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not create the workspace", err)
		return
	}
	// Save it right away, so a failure below leaves it in the state.
	created := plan
	created.DbtPartialParsing, created.DefaultBranch, created.ScheduleDeploymentBranch = types.BoolNull(), types.StringNull(), types.StringNull()
	resp.Diagnostics.Append(created.fromAPI(ctx, ws)...)
	resp.Diagnostics.Append(r.readEnvironments(ctx, &created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &created)...)
	if resp.Diagnostics.HasError() {
		return
	}

	set := map[string]any{}
	if !plan.DbtPartialParsing.IsUnknown() && !plan.DbtPartialParsing.Equal(created.DbtPartialParsing) {
		set["dbtPartialParsing"] = plan.DbtPartialParsing.ValueBool()
	}
	if isSet(plan.DefaultBranch) {
		set["defaultBranch"] = plan.DefaultBranch.ValueString()
	}
	if isSet(plan.ScheduleDeploymentBranch) {
		set["scheduleDeploymentBranch"] = plan.ScheduleDeploymentBranch.ValueString()
	}
	if len(set) > 0 {
		if ws, err = r.client.UpdateWorkspace(ctx, ws.UID, set); err != nil {
			apiError(&resp.Diagnostics, "Could not set the workspace's settings", err)
			return
		}
	}
	resp.Diagnostics.Append(created.fromAPI(ctx, ws)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &created)...)
}

func (r *workspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, err := r.client.GetWorkspace(ctx, state.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && ws == nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace", err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, ws)...)
	resp.Diagnostics.Append(r.readEnvironments(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *workspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	set := map[string]any{}
	if !plan.Name.Equal(state.Name) {
		set["name"] = plan.Name.ValueString()
	}
	if !plan.DbtVersion.IsUnknown() && !plan.DbtVersion.Equal(state.DbtVersion) {
		set["dbtVersion"] = plan.DbtVersion.ValueString()
	}
	if !plan.DbtPartialParsing.IsUnknown() && !plan.DbtPartialParsing.Equal(state.DbtPartialParsing) {
		set["dbtPartialParsing"] = plan.DbtPartialParsing.ValueBool()
	}
	// A null branch clears it.
	if !plan.DefaultBranch.Equal(state.DefaultBranch) {
		set["defaultBranch"] = optionalString(plan.DefaultBranch)
	}
	if !plan.ScheduleDeploymentBranch.Equal(state.ScheduleDeploymentBranch) {
		set["scheduleDeploymentBranch"] = optionalString(plan.ScheduleDeploymentBranch)
	}
	var ws *client.Workspace
	var err error
	if len(set) > 0 {
		ws, err = r.client.UpdateWorkspace(ctx, state.ID.ValueString(), set)
	} else {
		ws, err = r.client.GetWorkspace(ctx, state.ID.ValueString())
	}
	if err == nil && ws == nil {
		err = fmt.Errorf("the API returned no workspace %s", state.ID.ValueString())
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not update the workspace", err)
		return
	}
	plan.DefaultBoltEnvironment, plan.DefaultAgentEnvironment = state.DefaultBoltEnvironment, state.DefaultAgentEnvironment
	resp.Diagnostics.Append(plan.fromAPI(ctx, ws)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *workspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteWorkspace(ctx, state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not delete the workspace", err)
	}
}

// ImportState takes the workspace's uid.
func (r *workspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// readEnvironments sets the slugs of the workspace's default environments.
func (r *workspaceResource) readEnvironments(ctx context.Context, m *workspaceResourceModel) (diags diag.Diagnostics) {
	environments, err := r.client.ListEnvironments(ctx, m.ID.ValueString(), "")
	if err != nil {
		diags.AddError("Could not read the workspace's environments", err.Error())
		return diags
	}
	m.DefaultBoltEnvironment, m.DefaultAgentEnvironment = types.StringNull(), types.StringNull()
	for _, env := range environments {
		if !boolValue(env.IsDefault) {
			continue
		}
		switch env.Type {
		case client.EnvironmentTypeScheduler:
			m.DefaultBoltEnvironment = types.StringValue(env.Slug)
		case client.EnvironmentTypeAgent:
			m.DefaultAgentEnvironment = types.StringValue(env.Slug)
		}
	}
	return diags
}

func (m *workspaceResourceModel) fromAPI(ctx context.Context, ws *client.Workspace) diag.Diagnostics {
	m.ID = types.StringValue(ws.UID)
	m.Name = types.StringValue(ws.Name)
	m.DbtVersion = stringPtrValue(ws.DbtVersion)
	m.DbtPartialParsing = boolPtrValue(ws.DbtPartialParsing)
	m.DefaultBranch = stringPtrValue(ws.DefaultBranch)
	m.ScheduleDeploymentBranch = stringPtrValue(ws.ScheduleDeploymentBranch)
	m.CreatedAt = stringPtrValue(ws.CreatedAt)
	versions, diags := types.ListValueFrom(ctx, types.StringType, ws.SupportedDbtVersions)
	m.SupportedDbtVersions = versions
	return diags
}
