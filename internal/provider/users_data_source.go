package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*usersDataSource)(nil)

// NewUsersDataSource builds the paradime_users data source.
func NewUsersDataSource() datasource.DataSource { return &usersDataSource{} }

type usersDataSource struct{ client *client.Client }

type usersDataSourceModel struct {
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Statuses     types.Set    `tfsdk:"statuses"`
	Users        types.List   `tfsdk:"users"`
}

var userObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"email":         types.StringType,
	"uid":           types.StringType,
	"full_name":     types.StringType,
	"account_type":  types.StringType,
	"status":        types.StringType,
	"invite_status": types.StringType,
	"invited_at":    types.StringType,
	"last_login_at": types.StringType,
}}

func (d *usersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_users"
}

func (d *usersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the members, former members and invitees of a Paradime workspace, ordered by email, then status. " +
			"Needs the User access viewer capabilities (`VIEW_USERS_ADMIN` or `MANAGE_USERS_ADMIN`).",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{Optional: true, MarkdownDescription: "The workspace to read, for a company token. Defaults to the provider's."},
			"statuses": schema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Only users with one of these statuses: `ACTIVE`, `INVITED`, `DEACTIVATED`. Every status when left out.",
				Validators: []validator.Set{setvalidator.ValueStringsAre(
					stringvalidator.OneOf(client.UserStatusActive, client.UserStatusInvited, client.UserStatusDeactivated),
				)},
			},
			"users": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The users.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"email":         schema.StringAttribute{Computed: true, MarkdownDescription: "The user's email, lowercase; null when the sign-in provider no longer knows a member."},
					"uid":           schema.StringAttribute{Computed: true, MarkdownDescription: "The user's uid; null for an invitee."},
					"full_name":     schema.StringAttribute{Computed: true, MarkdownDescription: "The user's name, when known."},
					"account_type":  schema.StringAttribute{Computed: true, MarkdownDescription: "The user's role: the role a former member had, or the role an invitation gives."},
					"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "`ACTIVE`, `INVITED` or `DEACTIVATED`."},
					"invite_status": schema.StringAttribute{Computed: true, MarkdownDescription: "For an invitee: `PENDING` or `EXPIRED`."},
					"invited_at":    schema.StringAttribute{Computed: true, MarkdownDescription: "For an invitee: when the latest invitation was sent."},
					"last_login_at": schema.StringAttribute{Computed: true, MarkdownDescription: "When the user last signed in."},
				}},
			},
		},
	}
}

func (d *usersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *usersDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model usersDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var statuses []string
	if !model.Statuses.IsNull() {
		resp.Diagnostics.Append(model.Statuses.ElementsAs(ctx, &statuses, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	users, err := d.client.ListUsers(ctx, model.WorkspaceUID.ValueString(), statuses)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not list the Paradime users", err)
		return
	}
	objects := make([]attr.Value, 0, len(users))
	for _, u := range users {
		obj, diags := types.ObjectValue(userObjectType.AttrTypes, map[string]attr.Value{
			"email":         stringPtrValue(u.Email),
			"uid":           stringPtrValue(u.UID),
			"full_name":     stringPtrValue(u.FullName),
			"account_type":  stringPtrValue(u.AccountType),
			"status":        types.StringValue(u.Status),
			"invite_status": stringPtrValue(u.InviteStatus),
			"invited_at":    stringPtrValue(u.InvitedAt),
			"last_login_at": stringPtrValue(u.LastLoginAt),
		})
		resp.Diagnostics.Append(diags...)
		objects = append(objects, obj)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	list, diags := types.ListValue(userObjectType, objects)
	resp.Diagnostics.Append(diags...)
	model.Users = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
