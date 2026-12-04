package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*setupStatusDataSource)(nil)

// NewSetupStatusDataSource builds the paradime_setup_status data source.
func NewSetupStatusDataSource() datasource.DataSource { return &setupStatusDataSource{} }

type setupStatusDataSource struct{ client *client.Client }

type setupStatusModel struct {
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	IsComplete   types.Bool   `tfsdk:"is_complete"`
	Steps        types.List   `tfsdk:"steps"`
	Products     types.Object `tfsdk:"products"`
}

type setupStepModel struct {
	Step             types.String `tfsdk:"step"`
	Status           types.String `tfsdk:"status"`
	IsRequired       types.Bool   `tfsdk:"is_required"`
	EnvironmentSlug  types.String `tfsdk:"environment_slug"`
	AgentIntegration types.String `tfsdk:"agent_integration"`
	InstallURL       types.String `tfsdk:"install_url"`
	Detail           types.String `tfsdk:"detail"`
}

type productReadinessModel struct {
	Status           types.String `tfsdk:"status"`
	Missing          []string     `tfsdk:"missing"`
	MissingSuggested []string     `tfsdk:"missing_suggested"`
}

type setupProductsModel struct {
	CodeIDE productReadinessModel `tfsdk:"code_ide"`
	Bolt    productReadinessModel `tfsdk:"bolt"`
	Agent   productReadinessModel `tfsdk:"agent"`
}

var (
	setupStepAttrTypes = map[string]attr.Type{
		"step": types.StringType, "status": types.StringType, "is_required": types.BoolType,
		"environment_slug": types.StringType, "agent_integration": types.StringType,
		"install_url": types.StringType, "detail": types.StringType,
	}
	productReadinessAttrTypes = map[string]attr.Type{
		"status": types.StringType, "missing": types.ListType{ElemType: types.StringType},
		"missing_suggested": types.ListType{ElemType: types.StringType},
	}
	setupProductsAttrTypes = map[string]attr.Type{
		"code_ide": types.ObjectType{AttrTypes: productReadinessAttrTypes},
		"bolt":     types.ObjectType{AttrTypes: productReadinessAttrTypes},
		"agent":    types.ObjectType{AttrTypes: productReadinessAttrTypes},
	}
)

func (d *setupStatusDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_setup_status"
}

func productReadinessSchema(product string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: product + ".",
		Computed:            true,
		Attributes: map[string]schema.Attribute{
			"status": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "`DONE` when the product is active, as the Paradime app shows it; `PENDING_USER_ACTION` when only steps a " +
					"person finishes in a browser are left; `MISSING` otherwise.",
			},
			"missing":           schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The steps the product needs that are not done."},
			"missing_suggested": schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The steps the product works better with that are not done."},
		},
	}
}

func (d *setupStatusDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a workspace's onboarding checklist: which steps are done, which are missing, which wait for a person " +
			"in a browser, and whether the Code IDE, Bolt and DinoAI agents can run. Needs the `workspaces:list` capability. Reading it changes nothing.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The workspace. Leave it out for the API key's workspace, or the provider's `workspace_uid` with a company token.",
			},
			"is_complete": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether every required step is done."},
			"steps": schema.ListNestedAttribute{
				Computed: true,
				MarkdownDescription: "Every step, in onboarding order: one per step, one `SCHEDULER_CONNECTION` per Bolt environment, and one " +
					"`AGENT_INTEGRATION` per DinoAI agent integration the workspace connected (only for an API key that holds `integration_settings:read`).",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"step": schema.StringAttribute{Computed: true, MarkdownDescription: "The step: `GIT_REPOSITORY`, `GITHUB_APP`, `DEVELOPMENT_CONNECTION`, " +
						"`SCHEDULER_CONNECTION`, `AGENT_CONNECTION`, `AGENT_INTEGRATION`, `ENVIRONMENT_VARIABLES`, `SCHEDULES_DEPLOYED`, `NOTIFICATIONS` or `FIRST_BOLT_RUN`."},
					"status":            schema.StringAttribute{Computed: true, MarkdownDescription: "`DONE`, `MISSING`, or `PENDING_USER_ACTION`: a person finishes it in a browser, at `install_url` when there is one."},
					"is_required":       schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the workspace needs the step to count as set up."},
					"environment_slug":  schema.StringAttribute{Computed: true, MarkdownDescription: "The environment the step is about; null for a workspace-wide step."},
					"agent_integration": schema.StringAttribute{Computed: true, MarkdownDescription: "The DinoAI agent integration the step is about; null for other steps."},
					"install_url":       schema.StringAttribute{Computed: true, MarkdownDescription: "The page where a person finishes the step; null unless `status` is `PENDING_USER_ACTION` and there is one."},
					"detail":            schema.StringAttribute{Computed: true, MarkdownDescription: "What is missing, for a person to read; null when the step is done. Its wording can change: test `step` and `status` instead."},
				}},
			},
			"products": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Whether each product can run, and what it still needs.",
				Attributes: map[string]schema.Attribute{
					"code_ide": productReadinessSchema("The Code IDE"),
					"bolt":     productReadinessSchema("Bolt, the scheduler"),
					"agent":    productReadinessSchema("DinoAI agents"),
				},
			},
		},
	}
}

func (d *setupStatusDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *setupStatusDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model setupStatusModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	status, err := d.client.GetSetupStatus(ctx, model.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace's setup status", err)
		return
	}
	if status == nil {
		resp.Diagnostics.AddError("No setup status", "The API returned no workspace or no setup status.")
		return
	}
	model.IsComplete = types.BoolValue(status.IsComplete)
	steps := make([]setupStepModel, 0, len(status.Steps))
	for _, s := range status.Steps {
		steps = append(steps, setupStepModel{
			Step: types.StringValue(s.Step), Status: types.StringValue(s.Status), IsRequired: types.BoolValue(s.IsRequired),
			EnvironmentSlug: stringPtrValue(s.EnvironmentSlug), AgentIntegration: stringPtrValue(s.AgentIntegration),
			InstallURL: stringPtrValue(s.InstallURL), Detail: stringPtrValue(s.Detail),
		})
	}
	var diags diag.Diagnostics
	model.Steps, diags = types.ListValueFrom(ctx, types.ObjectType{AttrTypes: setupStepAttrTypes}, steps)
	resp.Diagnostics.Append(diags...)
	model.Products, diags = types.ObjectValueFrom(ctx, setupProductsAttrTypes, setupProductsModel{
		CodeIDE: readiness(status.Products.CodeIDE), Bolt: readiness(status.Products.Bolt), Agent: readiness(status.Products.Agent),
	})
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func readiness(p client.ProductReadiness) productReadinessModel {
	m := productReadinessModel{Status: types.StringValue(p.Status), Missing: p.Missing, MissingSuggested: p.MissingSuggested}
	if m.Missing == nil {
		m.Missing = []string{}
	}
	if m.MissingSuggested == nil {
		m.MissingSuggested = []string{}
	}
	return m
}
