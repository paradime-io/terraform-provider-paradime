package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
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
	_ resource.Resource                = (*autoJoinDomainsResource)(nil)
	_ resource.ResourceWithConfigure   = (*autoJoinDomainsResource)(nil)
	_ resource.ResourceWithImportState = (*autoJoinDomainsResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*autoJoinDomainsResource)(nil)
)

// domainLabel is a label of a domain as Paradime takes it (core/signup/domain_whitelist.py
// normalise_domain): letters, digits and inner hyphens, at most 63.
var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain reports whether Paradime takes domain as it is: at most 253 characters, at
// least two labels, the last not all digits. Paradime trims and lowercases a domain first:
// the provider asks for the result, so the state matches the configuration.
func validDomain(domain string) bool {
	labels := strings.Split(domain, ".")
	if len(domain) > 253 || len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// domainValidator checks a domain with validDomain.
type domainValidator struct{}

func (domainValidator) Description(context.Context) string {
	return "must be a domain such as example.com, in lowercase"
}

func (v domainValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v domainValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || validDomain(req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid domain", fmt.Sprintf("%q %s.", req.ConfigValue.ValueString(), v.Description(ctx)))
}

// NewAutoJoinDomainsResource builds the paradime_auto_join_domains resource.
func NewAutoJoinDomainsResource() resource.Resource {
	return &autoJoinDomainsResource{}
}

type autoJoinDomainsResource struct {
	client *client.Client
}

type autoJoinDomainsModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Domains      types.Set    `tfsdk:"domains"`
}

func (r *autoJoinDomainsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_auto_join_domains"
}

func (r *autoJoinDomainsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The email domains whose users join a Paradime workspace on sign-in without an invitation, " +
			"with the `BUSINESS` role (`SANDBOX_USER` in a sandbox workspace). Needs the User access admin capabilities " +
			"(`MANAGE_USERS_ADMIN`).\n\n" +
			"A workspace has one set of auto-join domains: declare it once per workspace. Creating the resource " +
			"replaces the workspace's domains; destroying it removes them all, which turns auto-join off. " +
			"Paradime takes any domain, not only the company's own: anyone with an email at a listed domain can join.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The workspace's uid.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace, for a company token. Defaults to the provider's `workspace_uid`. Changing the workspace replaces the resource.",
				Optional:            true,
			},
			"domains": schema.SetAttribute{
				MarkdownDescription: "Email domains such as `example.com`, in lowercase. Empty turns auto-join off.",
				Required:            true,
				ElementType:         types.StringType,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(domainValidator{})},
			},
		},
	}
}

func (r *autoJoinDomainsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *autoJoinDomainsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.set(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *autoJoinDomainsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.set(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *autoJoinDomainsResource) set(ctx context.Context, planned interface {
	Get(context.Context, any) diag.Diagnostics
}, state interface {
	Set(context.Context, any) diag.Diagnostics
}, diags *diag.Diagnostics) {
	var plan autoJoinDomainsModel
	diags.Append(planned.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	var domains []string
	diags.Append(plan.Domains.ElementsAs(ctx, &domains, false)...)
	if diags.HasError() {
		return
	}
	result, err := r.client.SetAutoJoinDomains(ctx, plan.WorkspaceUID.ValueString(), domains)
	if err != nil {
		apiError(diags, "Could not set the auto-join domains", err)
		return
	}
	diags.Append(plan.fromAPI(ctx, result)...)
	diags.Append(state.Set(ctx, &plan)...)
}

func (r *autoJoinDomainsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state autoJoinDomainsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	uid := state.WorkspaceUID.ValueString()
	if uid == "" && isSet(state.ID) {
		uid = state.ID.ValueString()
	}
	result, err := r.client.GetAutoJoinDomains(ctx, uid)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the auto-join domains", err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, result)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *autoJoinDomainsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state autoJoinDomainsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Paradime's default is no domains.
	_, err := r.client.SetAutoJoinDomains(ctx, state.WorkspaceUID.ValueString(), nil)
	if err != nil && !workspaceGone(ctx, r.client, state.WorkspaceUID.ValueString(), err) {
		apiError(&resp.Diagnostics, "Could not remove the auto-join domains", err)
	}
}

// ModifyPlan replaces the resource when its workspace changes: when workspace_uid, or the
// provider's workspace it defaults to, is not the one in the state. Setting workspace_uid to
// the workspace it already manages, as after an import, changes nothing.
func (r *autoJoinDomainsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || r.client == nil {
		return
	}
	var planned, current types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("workspace_uid"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &current)...)
	if resp.Diagnostics.HasError() || planned.IsUnknown() {
		if planned.IsUnknown() {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("workspace_uid"))
		}
		return
	}
	target := r.client.Workspace(planned.ValueString())
	if target != "" && target != current.ValueString() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("workspace_uid"))
	}
}

// ImportState takes the workspace's uid.
func (r *autoJoinDomainsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected the workspace's uid.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	// The provider's own workspace needs no workspace_uid: keep it null when the ID is that.
	if r.client == nil || req.ID != r.client.WorkspaceUID() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), req.ID)...)
	}
}

func (m *autoJoinDomainsModel) fromAPI(ctx context.Context, d *client.AutoJoinDomains) diag.Diagnostics {
	m.ID = types.StringValue(d.WorkspaceUID)
	domains := append([]string{}, d.Domains...)
	sort.Strings(domains)
	set, diags := types.SetValueFrom(ctx, types.StringType, domains)
	m.Domains = set
	return diags
}
