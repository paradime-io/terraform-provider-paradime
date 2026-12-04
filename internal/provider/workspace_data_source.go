package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*workspaceDataSource)(nil)

// NewWorkspaceDataSource builds the paradime_workspace data source.
func NewWorkspaceDataSource() datasource.DataSource { return &workspaceDataSource{} }

type workspaceDataSource struct{ client *client.Client }

type workspaceDataSourceModel struct {
	UID                      types.String `tfsdk:"uid"`
	Name                     types.String `tfsdk:"name"`
	CreatedAt                types.String `tfsdk:"created_at"`
	DbtVersion               types.String `tfsdk:"dbt_version"`
	SupportedDbtVersions     types.List   `tfsdk:"supported_dbt_versions"`
	DbtPartialParsing        types.Bool   `tfsdk:"dbt_partial_parsing"`
	DefaultBranch            types.String `tfsdk:"default_branch"`
	ScheduleDeploymentBranch types.String `tfsdk:"schedule_deployment_branch"`
}

func (d *workspaceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (d *workspaceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a Paradime workspace and its settings: the API key's workspace, or the one a company token targets.",
		Attributes: map[string]schema.Attribute{
			"uid": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "The workspace's uid. Leave it out for the API key's workspace, or the provider's `workspace_uid` with a company token.",
			},
			"name":                       schema.StringAttribute{Computed: true, MarkdownDescription: "The workspace's name."},
			"created_at":                 schema.StringAttribute{Computed: true, MarkdownDescription: "When it was created."},
			"dbt_version":                schema.StringAttribute{Computed: true, MarkdownDescription: "The workspace's dbt version."},
			"supported_dbt_versions":     schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The dbt versions the workspace can use."},
			"dbt_partial_parsing":        schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether dbt partial parsing is on."},
			"default_branch":             schema.StringAttribute{Computed: true, MarkdownDescription: "The repository's default branch."},
			"schedule_deployment_branch": schema.StringAttribute{Computed: true, MarkdownDescription: "The branch Bolt schedules deploy from."},
		},
	}
}

func (d *workspaceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *workspaceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model workspaceDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, err := d.client.GetWorkspace(ctx, model.UID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Paradime workspace", err)
		return
	}
	if ws == nil {
		resp.Diagnostics.AddError("Paradime workspace not found", "The API returned no workspace.")
		return
	}
	versions := ws.SupportedDbtVersions
	if versions == nil {
		versions = []string{}
	}
	supported, diags := types.ListValueFrom(ctx, types.StringType, versions)
	resp.Diagnostics.Append(diags...)

	model.UID = types.StringValue(ws.UID)
	model.Name = types.StringValue(ws.Name)
	model.CreatedAt = stringPtrValue(ws.CreatedAt)
	model.DbtVersion = stringPtrValue(ws.DbtVersion)
	model.SupportedDbtVersions = supported
	model.DbtPartialParsing = boolPtrValue(ws.DbtPartialParsing)
	model.DefaultBranch = stringPtrValue(ws.DefaultBranch)
	model.ScheduleDeploymentBranch = stringPtrValue(ws.ScheduleDeploymentBranch)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func pathRoot(name string) path.Path { return path.Root(name) }
