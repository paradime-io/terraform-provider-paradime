package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*environmentVariablesDataSource)(nil)

// NewEnvironmentVariablesDataSource builds the paradime_environment_variables data source.
func NewEnvironmentVariablesDataSource() datasource.DataSource {
	return &environmentVariablesDataSource{}
}

type environmentVariablesDataSource struct{ client *client.Client }

type environmentVariablesDataSourceModel struct {
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	EnvironmentSlug types.String `tfsdk:"environment_slug"`
	Names           types.List   `tfsdk:"names"`
}

func (d *environmentVariablesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment_variables"
}

func (d *environmentVariablesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the names of the environment variables of a Paradime workspace, or of one of its environments. " +
			"Paradime never returns their values.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The workspace to read, for a company token. Defaults to the provider's.",
			},
			"environment_slug": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The slug of a Bolt or agent environment, to list its variables. Left out, lists the workspace's own variables.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"names": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The variables' names, sorted.",
			},
		},
	}
}

func (d *environmentVariablesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *environmentVariablesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model environmentVariablesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	variables, err := d.client.ListEnvironmentVariables(ctx, model.WorkspaceUID.ValueString(), model.EnvironmentSlug.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the environment variables", err)
		return
	}
	names := make([]string, 0, len(variables))
	for _, v := range variables {
		names = append(names, v.Name)
	}
	list, diags := types.ListValueFrom(ctx, types.StringType, names)
	resp.Diagnostics.Append(diags...)
	model.Names = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
