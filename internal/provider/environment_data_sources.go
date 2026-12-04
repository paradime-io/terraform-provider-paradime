package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// environmentAttributes are the attributes the environment data sources read.
func environmentAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"slug":                     schema.StringAttribute{Computed: true, MarkdownDescription: "The environment's slug."},
		"type":                     schema.StringAttribute{Computed: true, MarkdownDescription: "`SCHEDULER` or `AGENT`."},
		"name":                     schema.StringAttribute{Computed: true, MarkdownDescription: "The display name."},
		"branch":                   schema.StringAttribute{Computed: true, MarkdownDescription: "The git branch its runs use."},
		"dbt_version":              schema.StringAttribute{Computed: true, MarkdownDescription: "The dbt version its runs use."},
		"is_default":               schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether it is the default environment of its type."},
		"defer_to_environment":     schema.StringAttribute{Computed: true, MarkdownDescription: "The Bolt environment an agent environment defers to."},
		"defer_to_schedule":        schema.StringAttribute{Computed: true, MarkdownDescription: "The Bolt schedule an agent environment defers to."},
		"has_warehouse_connection": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether it has a warehouse connection."},
		"variable_names":           schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The names of its environment variables."},
		"created_at":               schema.StringAttribute{Computed: true, MarkdownDescription: "When it was created."},
	}
}

var environmentObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"slug":                     types.StringType,
	"type":                     types.StringType,
	"name":                     types.StringType,
	"branch":                   types.StringType,
	"dbt_version":              types.StringType,
	"is_default":               types.BoolType,
	"defer_to_environment":     types.StringType,
	"defer_to_schedule":        types.StringType,
	"has_warehouse_connection": types.BoolType,
	"variable_names":           types.ListType{ElemType: types.StringType},
	"created_at":               types.StringType,
}}

func environmentObject(env client.Environment) (types.Object, diag.Diagnostics) {
	names := env.VariableNames
	if names == nil {
		names = []string{}
	}
	variableNames, diags := types.ListValueFrom(context.Background(), types.StringType, names)
	if diags.HasError() {
		return types.ObjectNull(environmentObjectType.AttrTypes), diags
	}
	return types.ObjectValue(environmentObjectType.AttrTypes, map[string]attr.Value{
		"slug":                     types.StringValue(env.Slug),
		"type":                     types.StringValue(env.Type),
		"name":                     types.StringValue(env.Name),
		"branch":                   stringPtrValue(env.Branch),
		"dbt_version":              stringPtrValue(env.DbtVersion),
		"is_default":               boolPtrValue(env.IsDefault),
		"defer_to_environment":     linkSlug(env.DeferEnvironment),
		"defer_to_schedule":        linkSlug(env.DeferSchedule),
		"has_warehouse_connection": boolPtrValue(env.HasWarehouseConnection),
		"variable_names":           variableNames,
		"created_at":               stringPtrValue(env.CreatedAt),
	})
}

// paradime_environment

var _ datasource.DataSourceWithConfigure = (*environmentDataSource)(nil)

// NewEnvironmentDataSource builds the paradime_environment data source.
func NewEnvironmentDataSource() datasource.DataSource { return &environmentDataSource{} }

type environmentDataSource struct{ client *client.Client }

func (d *environmentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (d *environmentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := environmentAttributes()
	attrs["slug"] = schema.StringAttribute{Required: true, MarkdownDescription: "The slug of the environment to read."}
	attrs["type"] = schema.StringAttribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: "`SCHEDULER` or `AGENT`. Only needed in an older workspace where a Bolt and an agent environment share the slug.",
		Validators:          []validator.String{stringvalidator.OneOf(client.EnvironmentTypeScheduler, client.EnvironmentTypeAgent)},
	}
	attrs["workspace_uid"] = schema.StringAttribute{Optional: true, MarkdownDescription: "The workspace to read, for a company token. Defaults to the provider's."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads one environment of a Paradime workspace by slug.",
		Attributes:          attrs,
	}
}

func (d *environmentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *environmentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var slug, workspaceUID, envType types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, pathRoot("slug"), &slug)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, pathRoot("type"), &envType)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, pathRoot("workspace_uid"), &workspaceUID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	env, err := d.client.GetEnvironment(ctx, workspaceUID.ValueString(), slug.ValueString(), envType.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Paradime environment", err)
		return
	}
	if env == nil {
		resp.Diagnostics.AddError("Paradime environment not found", fmt.Sprintf("The workspace has no environment with slug %q.", slug.ValueString()))
		return
	}
	obj, diags := environmentObject(*env)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, value := range obj.Attributes() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot(name), value)...)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("workspace_uid"), workspaceUID)...)
}

// paradime_environments

var _ datasource.DataSourceWithConfigure = (*environmentsDataSource)(nil)

// NewEnvironmentsDataSource builds the paradime_environments data source.
func NewEnvironmentsDataSource() datasource.DataSource { return &environmentsDataSource{} }

type environmentsDataSource struct{ client *client.Client }

type environmentsDataSourceModel struct {
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Type         types.String `tfsdk:"type"`
	Environments types.List   `tfsdk:"environments"`
}

func (d *environmentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environments"
}

func (d *environmentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the environments of a Paradime workspace, ordered by slug.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{Optional: true, MarkdownDescription: "The workspace to read, for a company token. Defaults to the provider's."},
			"type": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Only environments of this type: `SCHEDULER` or `AGENT`.",
				Validators:          []validator.String{stringvalidator.OneOf(client.EnvironmentTypeScheduler, client.EnvironmentTypeAgent)},
			},
			"environments": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The environments.",
				NestedObject:        schema.NestedAttributeObject{Attributes: environmentAttributes()},
			},
		},
	}
}

func (d *environmentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *environmentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model environmentsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	envs, err := d.client.ListEnvironments(ctx, model.WorkspaceUID.ValueString(), model.Type.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not list the Paradime environments", err)
		return
	}
	objects := make([]attr.Value, 0, len(envs))
	for _, env := range envs {
		obj, diags := environmentObject(env)
		resp.Diagnostics.Append(diags...)
		objects = append(objects, obj)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	list, diags := types.ListValue(environmentObjectType, objects)
	resp.Diagnostics.Append(diags...)
	model.Environments = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
