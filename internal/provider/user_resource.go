package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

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
	_ resource.Resource                = (*userResource)(nil)
	_ resource.ResourceWithConfigure   = (*userResource)(nil)
	_ resource.ResourceWithImportState = (*userResource)(nil)
)

// userEmail is an email Paradime takes (utils/email.py is_valid_email), lowercase as Paradime
// stores it, and with no empty domain label: Paradime takes `name@example..com`, then fails
// to send the invitation, with an INTERNAL error, and keeps it.
var userEmail = regexp.MustCompile(`^[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}$`)

// grantableAccountTypes are the roles an API key can give.
func grantableAccountTypes() []string {
	var types []string
	for _, t := range client.AccountTypes {
		if t != client.AccountTypeSandboxUser {
			types = append(types, t)
		}
	}
	return types
}

// NewUserResource builds the paradime_user resource.
func NewUserResource() resource.Resource {
	return &userResource{}
}

type userResource struct {
	client *client.Client
}

type userResourceModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Email        types.String `tfsdk:"email"`
	AccountType  types.String `tfsdk:"account_type"`
	UID          types.String `tfsdk:"uid"`
	Status       types.String `tfsdk:"status"`
	InviteStatus types.String `tfsdk:"invite_status"`
	FullName     types.String `tfsdk:"full_name"`
}

func (r *userResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (r *userResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A person's access to a Paradime workspace, with a role. Needs the User access admin " +
			"capabilities (`MANAGE_USERS_ADMIN`).\n\n" +
			"Creating it invites the email: Paradime sends an invitation, and the user is `INVITED` until they sign " +
			"up, then `ACTIVE`. Creating it for a former member of the workspace reactivates them, with the " +
			"configured role. Paradime refuses to invite an email that already belongs to a member or to a pending " +
			"invitation: import it to manage it.\n\n" +
			"Destroying it deactivates the member: they can no longer sign in, and creating the resource again " +
			"reactivates them. Paradime can't revoke or change a pending invitation through the API: destroying " +
			"the resource while the invitation is pending leaves it, with a warning, and Terraform refuses to " +
			"change its role. An expired invitation is sent again when the role changes, or with " +
			"`terraform apply -replace`. A member deactivated outside Terraform is planned to be created again, " +
			"which reactivates them.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The user's email.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the user.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"email": schema.StringAttribute{
				MarkdownDescription: "The email the invitation is sent to, in lowercase as Paradime stores it. Changing it replaces the user.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(userEmail, "must be an email such as name@example.com, in lowercase"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"account_type": schema.StringAttribute{
				MarkdownDescription: "The user's role: one of `" + strings.Join(grantableAccountTypes(), "`, `") + "`. " +
					"Companies without role-based access control can give only `ADMIN`, `DEVELOPER` and `BUSINESS`, and no " +
					"API key can give `SANDBOX_USER`. Paradime refuses to change some roles through the API, such as the " +
					"company's billing owner's.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(grantableAccountTypes()...)},
				PlanModifiers: []planmodifier.String{invitationRole{}},
			},
			"uid": schema.StringAttribute{
				MarkdownDescription: "The user's uid; null while they are invited.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`INVITED` until the user signs up, then `ACTIVE`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"invite_status": schema.StringAttribute{
				MarkdownDescription: "For an `INVITED` user: `PENDING` while the invitation works, `EXPIRED` once it doesn't. Null otherwise.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"full_name": schema.StringAttribute{
				MarkdownDescription: "The user's name, when Paradime knows it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *userResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *userResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan userResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, email, role := plan.WorkspaceUID.ValueString(), plan.Email.ValueString(), plan.AccountType.ValueString()

	// Paradime refuses to invite an email a user or a pending invitation holds. Tell a
	// member from an invitee, and bring back a former member.
	existing, err := r.client.FindUser(ctx, ws, email)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace's users", err)
		return
	}
	var user *client.User
	switch {
	case existing != nil && existing.Status == client.UserStatusActive:
		resp.Diagnostics.AddAttributeError(path.Root("email"), "User already exists",
			fmt.Sprintf("%s is already a member of the workspace. Import it to manage it: `terraform import <address> %s`, or an `import` block.", email, userImportID(plan.WorkspaceUID, email)))
		return
	case existing != nil && existing.Status == client.UserStatusInvited && existing.HoldsEmail():
		resp.Diagnostics.AddAttributeError(path.Root("email"), "User already invited",
			fmt.Sprintf("%s already has a pending invitation to the workspace. Import it to manage it: `terraform import <address> %s`, or an `import` block.", email, userImportID(plan.WorkspaceUID, email)))
		return
	case existing != nil && existing.Status == client.UserStatusDeactivated && existing.UID != nil:
		// Destroying the resource deactivates them again, as they were.
		if user, err = r.client.ReactivateUser(ctx, ws, *existing.UID); err != nil {
			apiError(&resp.Diagnostics, "Could not reactivate the former member", err)
			return
		}
		if user.AccountType == nil || *user.AccountType != role {
			// Save the reactivated member first, so a refused role leaves them in the state.
			state := plan
			state.fromAPI(user)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			if user, err = r.client.UpdateUser(ctx, ws, *existing.UID, role); err != nil {
				apiError(&resp.Diagnostics, "Could not set the reactivated member's role", err)
				return
			}
		}
	default:
		if user, err = r.client.CreateUser(ctx, ws, email, role); err != nil {
			apiError(&resp.Diagnostics, "Could not invite the user", err)
			return
		}
	}
	plan.fromAPI(user)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *userResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	user, err := r.client.FindUser(ctx, state.WorkspaceUID.ValueString(), state.ID.ValueString())
	if err != nil && workspaceGone(ctx, r.client, state.WorkspaceUID.ValueString(), err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the user", err)
		return
	}
	// A deactivated member is gone, as after a destroy: creating the resource again
	// reactivates them.
	if user == nil || user.Status == client.UserStatusDeactivated {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(user)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *userResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state userResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceUID.ValueString()
	user, err := r.client.FindUser(ctx, ws, state.ID.ValueString())
	if err == nil && (user == nil || user.Status == client.UserStatusDeactivated) {
		err = fmt.Errorf("%s is no longer a member of the workspace", state.ID.ValueString())
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the user", err)
		return
	}
	if user.Status != client.UserStatusActive || user.UID == nil {
		resp.Diagnostics.AddAttributeError(path.Root("account_type"), "Can't change an invitation's role",
			fmt.Sprintf("%s hasn't accepted their invitation yet, and Paradime can't change an invitation's role through the API. "+
				"Change it once they have joined, or in Paradime.", state.ID.ValueString()))
		return
	}
	if !plan.AccountType.Equal(state.AccountType) || user.AccountType == nil || *user.AccountType != plan.AccountType.ValueString() {
		if user, err = r.client.UpdateUser(ctx, ws, *user.UID, plan.AccountType.ValueString()); err != nil {
			apiError(&resp.Diagnostics, "Could not change the user's role", err)
			return
		}
	}
	plan.fromAPI(user)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *userResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, email := state.WorkspaceUID.ValueString(), state.ID.ValueString()
	// Read the user again: an invitee may have joined since the plan.
	user, err := r.client.FindUser(ctx, ws, email)
	if err != nil && workspaceGone(ctx, r.client, ws, err) {
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the user", err)
		return
	}
	switch {
	case user == nil || user.Status == client.UserStatusDeactivated:
	case user.Status == client.UserStatusActive && user.UID != nil:
		if _, err := r.client.DeactivateUser(ctx, ws, *user.UID); err != nil && !client.IsNotFound(err) {
			apiError(&resp.Diagnostics, "Could not deactivate the user", err)
		}
	case user.Status == client.UserStatusInvited && user.HoldsEmail():
		resp.Diagnostics.AddWarning("The invitation was not revoked",
			fmt.Sprintf("Paradime can't revoke an invitation through the API: the invitation to %s stays pending until it expires, "+
				"and the person can still accept it. Revoke it in Paradime's workspace settings, or deactivate them once they join. "+
				"It was removed from the Terraform state.", email))
	}
}

// ImportState takes the user's email, or `<workspace_uid>/<email>` for a company token
// managing another workspace than the provider's.
func (r *userResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, email, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, email = "", req.ID
	}
	if !userEmail.MatchString(email) || (found && workspaceUID == "") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <email> or <workspace_uid>/<email>, with the email in lowercase, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), email)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), email)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

func userImportID(workspaceUID types.String, email string) string {
	if isSet(workspaceUID) {
		return workspaceUID.ValueString() + "/" + email
	}
	return email
}

// fromAPI copies what the API returned into m, keeping the workspace.
func (m *userResourceModel) fromAPI(u *client.User) {
	if u.Email != nil {
		m.ID = types.StringValue(*u.Email)
		m.Email = types.StringValue(*u.Email)
	}
	m.AccountType = stringPtrValue(u.AccountType)
	m.UID = stringPtrValue(u.UID)
	m.Status = types.StringValue(u.Status)
	m.InviteStatus = stringPtrValue(u.InviteStatus)
	m.FullName = stringPtrValue(u.FullName)
}

// invitationRole plans a change of role. Paradime changes only an active member's role: a
// pending invitation's role can't change, so the plan fails; an expired invitation is sent
// again with the new role, which replaces the resource.
type invitationRole struct{}

func (m invitationRole) Description(context.Context) string {
	return "Refuses to change a pending invitation's role, and replaces an expired invitation."
}

func (m invitationRole) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (m invitationRole) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	var status, inviteStatus, email types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("status"), &status)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("invite_status"), &inviteStatus)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("email"), &email)...)
	if resp.Diagnostics.HasError() || status.ValueString() != client.UserStatusInvited {
		return
	}
	if inviteStatus.ValueString() == client.InviteStatusExpired {
		resp.RequiresReplace = true
		return
	}
	resp.Diagnostics.Append(roleOfPendingInvitation(email.ValueString(), req.StateValue.ValueString())...)
}

func roleOfPendingInvitation(email, role string) (diags diag.Diagnostics) {
	diags.AddAttributeError(path.Root("account_type"), "Can't change a pending invitation's role",
		fmt.Sprintf("%s hasn't accepted their invitation yet, and Paradime can't change or revoke an invitation through the API. "+
			"Keep account_type = %q until they join, then change it; or change the invitation in Paradime.", email, role))
	return diags
}

// workspaceGone reports whether err, from a request to the workspace uid (the client's
// when empty), is because the workspace was deleted: Paradime answers MISSING_CAPABILITY for
// a deleted workspace in X-Paradime-Workspace.
func workspaceGone(ctx context.Context, c *client.Client, uid string, err error) bool {
	if client.IsNotFound(err) {
		return true
	}
	uid = c.Workspace(uid)
	if !client.HasCode(err, client.CodeMissingCapability) || uid == "" {
		return false
	}
	_, getErr := c.GetWorkspace(ctx, uid)
	return client.IsNotFound(getErr)
}
