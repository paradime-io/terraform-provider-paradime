package provider

import (
	"context"
	"fmt"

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
	_ resource.Resource                = (*dinoAISettingsResource)(nil)
	_ resource.ResourceWithConfigure   = (*dinoAISettingsResource)(nil)
	_ resource.ResourceWithImportState = (*dinoAISettingsResource)(nil)
)

// NewDinoAISettingsResource builds the paradime_dinoai_settings resource.
func NewDinoAISettingsResource() resource.Resource {
	return &dinoAISettingsResource{}
}

type dinoAISettingsResource struct {
	client *client.Client
}

type dinoAISettingsModel struct {
	ID                  types.String `tfsdk:"id"`
	WorkspaceUID        types.String `tfsdk:"workspace_uid"`
	SQLQueryToolEnabled types.Bool   `tfsdk:"sql_query_tool_enabled"`
}

func (r *dinoAISettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dinoai_settings"
}

func (r *dinoAISettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace's DinoAI settings. Every workspace has them: declare at most one per workspace. " +
			"Creating the resource sets them; destroying it sets them back to Paradime's defaults. Needs the " +
			"`dinoai:admin:read` and `dinoai:admin:write` capabilities.",
		Attributes: map[string]schema.Attribute{
			"id":            singletonIDAttribute(),
			"workspace_uid": singletonWorkspaceAttribute("settings"),
			"sql_query_tool_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether DinoAI may run SQL queries against the warehouse. Paradime's default: false.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
		},
	}
}

func singletonIDAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "The workspace's uid.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func singletonWorkspaceAttribute(what string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "The workspace whose " + what + " these are, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the resource.",
		Optional:            true,
		Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// resolveWorkspace returns the uid of the workspace a resource with workspace_uid uid acts
// on: uid, else the provider's, else the one the key belongs to.
func resolveWorkspace(ctx context.Context, c *client.Client, uid types.String) (string, error) {
	if isSet(uid) {
		return uid.ValueString(), nil
	}
	if c.WorkspaceUID() != "" {
		return c.WorkspaceUID(), nil
	}
	ws, err := c.GetWorkspace(ctx, "")
	if err != nil {
		return "", err
	}
	if ws == nil {
		return "", fmt.Errorf("the API returned no workspace for the provider's key")
	}
	return ws.UID, nil
}

// importSingleton takes a workspace uid. It sets workspace_uid only for another workspace
// than the provider's, so a configuration that leaves workspace_uid out matches.
func importSingleton(ctx context.Context, c *client.Client, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected the workspace's uid.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	if c == nil {
		return
	}
	own, err := resolveWorkspace(ctx, c, types.StringNull())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the provider's workspace", err)
		return
	}
	if own != req.ID {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), req.ID)...)
	}
}

func (r *dinoAISettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *dinoAISettingsResource) set(ctx context.Context, m *dinoAISettingsModel) error {
	ws, err := resolveWorkspace(ctx, r.client, m.WorkspaceUID)
	if err != nil {
		return err
	}
	enabled := m.SQLQueryToolEnabled.ValueBool()
	settings, err := r.client.SetDinoAISettings(ctx, m.WorkspaceUID.ValueString(), client.DinoAISettings{SQLQueryToolEnabled: &enabled})
	if err != nil {
		return err
	}
	m.ID = types.StringValue(ws)
	m.SQLQueryToolEnabled = boolPtrValue(settings.SQLQueryToolEnabled)
	return nil
}

func (r *dinoAISettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dinoAISettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.set(ctx, &plan); err != nil {
		apiError(&resp.Diagnostics, "Could not set the DinoAI settings", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dinoAISettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dinoAISettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := r.client.GetDinoAISettings(ctx, state.WorkspaceUID.ValueString())
	if err == nil && settings == nil {
		err = fmt.Errorf("the API returned no DinoAI settings for workspace %s", state.ID.ValueString())
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the DinoAI settings", err)
		return
	}
	state.SQLQueryToolEnabled = boolPtrValue(settings.SQLQueryToolEnabled)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dinoAISettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan dinoAISettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.set(ctx, &plan); err != nil {
		apiError(&resp.Diagnostics, "Could not set the DinoAI settings", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete sets Paradime's defaults back.
func (r *dinoAISettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dinoAISettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	disabled := false
	_, err := r.client.SetDinoAISettings(ctx, state.WorkspaceUID.ValueString(), client.DinoAISettings{SQLQueryToolEnabled: &disabled})
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not reset the DinoAI settings", err)
	}
}

// ImportState takes the workspace's uid.
func (r *dinoAISettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleton(ctx, r.client, req, resp)
}
