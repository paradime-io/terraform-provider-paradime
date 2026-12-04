package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*workspaceAPIKeyResource)(nil)
	_ resource.ResourceWithConfigure   = (*workspaceAPIKeyResource)(nil)
	_ resource.ResourceWithImportState = (*workspaceAPIKeyResource)(nil)
)

// workspaceCapabilityGroups are the groups a workspace API key can have: all but the company
// keys' own.
func workspaceCapabilityGroups() []string {
	var groups []string
	for _, g := range client.CapabilityGroups {
		if g != client.CapabilityGroupManageWorkspaces {
			groups = append(groups, g)
		}
	}
	return groups
}

// NewWorkspaceAPIKeyResource builds the paradime_workspace_api_key resource.
func NewWorkspaceAPIKeyResource() resource.Resource {
	return &workspaceAPIKeyResource{}
}

type workspaceAPIKeyResource struct {
	client *client.Client
}

type workspaceAPIKeyModel struct {
	ID               types.String `tfsdk:"id"`
	WorkspaceUID     types.String `tfsdk:"workspace_uid"`
	Name             types.String `tfsdk:"name"`
	CapabilityGroups types.Set    `tfsdk:"capability_groups"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
	Token            types.String `tfsdk:"token"`
	Capabilities     types.List   `tfsdk:"capabilities"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

func (r *workspaceAPIKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_api_key"
}

func (r *workspaceAPIKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := apiKeyAttributes(workspaceCapabilityGroups())
	attributes["workspace_uid"] = schema.StringAttribute{
		MarkdownDescription: "The workspace the key belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the key.",
		Optional:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace API key (`prdm_wsp_...`): a key for one workspace. Needs the API keys admin " +
			"capabilities (`MANAGE_API_KEYS`). `MANAGE_WORKSPACES` is for company keys only.\n\n" + apiKeyDescription,
		Attributes: attributes,
	}
}

func (r *workspaceAPIKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *workspaceAPIKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	input, diags := apiKeyInput(ctx, plan.Name, plan.CapabilityGroups, plan.ExpiresAt)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	key, token, err := r.client.CreateAPIKey(ctx, ws, input)
	if client.HasCode(err, client.CodeConflict) {
		hint := "To manage it, import it (`terraform import <address> <id>`): its token can't be read back. Or revoke it, or give this key another name."
		if keys, listErr := r.client.ListAPIKeys(ctx, ws); listErr == nil {
			for _, k := range keys {
				if k.Name != nil && *k.Name == input.Name {
					hint = fmt.Sprintf("To manage it, import it (`terraform import <address> %s`): its token can't be read back. Or revoke it, or give this key another name.",
						workspaceAPIKeyImportID(plan.WorkspaceUID, k.ID))
				}
			}
		}
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Could not create the workspace API key", fmt.Sprintf("%s\n\n%s", err, hint))
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not create the workspace API key", err)
		return
	}
	plan.Token = types.StringValue(token)
	resp.Diagnostics.Append(plan.fromAPI(ctx, key)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *workspaceAPIKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetAPIKey(ctx, state.WorkspaceUID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		// The workspace is gone, and its keys with it.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace API key", err)
		return
	}
	// Paradime lists only keys that still work: a revoked key expires at once.
	if key == nil || expired(key.ExpiresAt) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, key)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records the capability groups of an imported key, and its expiry written
// another way: any other change replaces it.
func (r *workspaceAPIKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workspaceAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CapabilityGroups, state.ExpiresAt = plan.CapabilityGroups, plan.ExpiresAt
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *workspaceAPIKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceUID.ValueString()
	err := r.client.RevokeAPIKey(ctx, ws, state.ID.ValueString())
	if err != nil && !workspaceGone(ctx, r.client, ws, err) {
		apiError(&resp.Diagnostics, "Could not revoke the workspace API key", err)
	}
}

// ImportState takes the key's id, or `<workspace_uid>/<id>` for a company token managing
// another workspace than the provider's.
func (r *workspaceAPIKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, id, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, id = "", req.ID
	}
	if !apiKeyID.MatchString(id) || (found && workspaceUID == "") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <id> or <workspace_uid>/<id>, with the key's id a number, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

func workspaceAPIKeyImportID(workspaceUID types.String, id string) string {
	if isSet(workspaceUID) {
		return workspaceUID.ValueString() + "/" + id
	}
	return id
}

func (m *workspaceAPIKeyModel) fromAPI(ctx context.Context, k *client.APIKey) diag.Diagnostics {
	m.ID = types.StringValue(k.ID)
	m.Name = stringPtrValue(k.Name)
	m.ExpiresAt = apiTime(m.ExpiresAt, k.ExpiresAt)
	m.CreatedAt = apiTime(types.StringNull(), k.CreatedAt)
	if m.Token.IsUnknown() {
		m.Token = types.StringNull()
	}
	capabilities, diags := types.ListValueFrom(ctx, types.StringType, nonNil(k.Capabilities))
	m.Capabilities = capabilities
	return diags
}
