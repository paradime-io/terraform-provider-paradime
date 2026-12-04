package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*gitDeployKeyResource)(nil)
	_ resource.ResourceWithConfigure   = (*gitDeployKeyResource)(nil)
	_ resource.ResourceWithImportState = (*gitDeployKeyResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*gitDeployKeyResource)(nil)
)

// NewGitDeployKeyResource builds the paradime_git_deploy_key resource.
func NewGitDeployKeyResource() resource.Resource {
	return &gitDeployKeyResource{}
}

type gitDeployKeyResource struct {
	client *client.Client
}

type gitDeployKeyModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	PublicKey       types.String `tfsdk:"public_key"`
	RotationTrigger types.String `tfsdk:"rotation_trigger"`
}

func (r *gitDeployKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_git_deploy_key"
}

func (r *gitDeployKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The SSH key Paradime clones and pushes a workspace's repository with. Each workspace has one. " +
			"Needs the `git:write` capability: Paradime creates the workspace's first key when it is read.\n\n" +
			"Add `public_key` to the repository as a deploy key with write access, for example with the GitHub " +
			"provider's `github_repository_deploy_key`, then connect the repository with `paradime_git_repository`.\n\n" +
			"Paradime can't delete a deploy key: destroying the resource only removes it from the Terraform state.",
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
				PlanModifiers:       []planmodifier.String{singletonWorkspaceUID()},
			},
			"public_key": schema.StringAttribute{
				MarkdownDescription: "The public key, in OpenSSH format.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rotation_trigger": schema.StringAttribute{
				MarkdownDescription: "Any value; changing it, setting it or removing it replaces the key with a new one. Creating " +
					"the resource never does: it takes the workspace's current key. Clone and push fail until the new key is on " +
					"the repository, so chain `public_key` into the git host's deploy key, so that the same apply adds it.",
				Optional: true,
			},
		},
	}
}

func (r *gitDeployKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan shows a new public key when the rotation trigger changes.
func (r *gitDeployKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state gitDeployKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.RotationTrigger.Equal(state.RotationTrigger) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("public_key"), types.StringUnknown())...)
	}
}

func (r *gitDeployKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan gitDeployKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	uid, err := resolveWorkspace(ctx, r.client, plan.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace", err)
		return
	}
	plan.ID = types.StringValue(uid)
	if !r.read(ctx, &plan, &resp.Diagnostics) {
		return
	}
	if plan.PublicKey.IsNull() {
		resp.Diagnostics.AddError("No deploy key",
			"The workspace has no deploy key, and Paradime creates the first one only for an API key that holds the `git:write` capability.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// read sets m's public key; false when it fails.
func (r *gitDeployKeyResource) read(ctx context.Context, m *gitDeployKeyModel, diags *diag.Diagnostics) bool {
	key, err := r.client.GetGitDeployKey(ctx, m.ID.ValueString())
	if err != nil {
		apiError(diags, "Could not read the deploy key", err)
		return false
	}
	m.PublicKey = types.StringNull()
	if key != "" {
		m.PublicKey = types.StringValue(key)
	}
	return true
}

func (r *gitDeployKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state gitDeployKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetGitDeployKey(ctx, state.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && key == "") {
		// The workspace is gone, or has no key for this API key to read.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the deploy key", err)
		return
	}
	state.PublicKey = types.StringValue(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *gitDeployKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state gitDeployKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	if plan.RotationTrigger.Equal(state.RotationTrigger) {
		if r.read(ctx, &plan, &resp.Diagnostics) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		}
		return
	}
	// The workspace's repository uses the key: Paradime refuses to rotate it without force.
	// The configuration asked for a new key, and the apply adds it where public_key goes.
	key, err := r.client.RotateGitDeployKey(ctx, state.ID.ValueString(), true)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not rotate the deploy key", err)
		return
	}
	plan.PublicKey = types.StringValue(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *gitDeployKeyResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("The deploy key was not deleted",
		"Paradime can't delete a workspace's deploy key. It was removed from the Terraform state and stays in Paradime; it goes when its workspace is deleted. "+
			"Remove it from the git host to revoke its access.")
}

// ImportState takes the workspace's uid.
func (r *gitDeployKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleton(ctx, r.client, req, resp)
}
