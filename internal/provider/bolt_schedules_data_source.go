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

var _ datasource.DataSourceWithConfigure = (*boltSchedulesDataSource)(nil)

// NewBoltSchedulesDataSource builds the paradime_bolt_schedules data source.
func NewBoltSchedulesDataSource() datasource.DataSource { return &boltSchedulesDataSource{} }

type boltSchedulesDataSource struct{ client *client.Client }

type boltSchedulesDataSourceModel struct {
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Schedules    types.List   `tfsdk:"schedules"`
}

var boltScheduleObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"slug":               types.StringType,
	"name":               types.StringType,
	"schedule":           types.StringType,
	"timezone":           types.StringType,
	"environment":        types.StringType,
	"commands":           types.ListType{ElemType: types.StringType},
	"git_branch":         types.StringType,
	"owner_email":        types.StringType,
	"description":        types.StringType,
	"sla_seconds":        types.Int64Type,
	"trigger_on_merge":   types.BoolType,
	"trigger_on_webhook": types.BoolType,
	"suspended":          types.BoolType,
	"updated_at":         types.StringType,
}}

func (d *boltSchedulesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bolt_schedules"
}

func (d *boltSchedulesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	text := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: description}
	}
	flag := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{Computed: true, MarkdownDescription: description}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists a workspace's Bolt schedules created in the UI or through the API, ordered by slug. " +
			"Paradime's API doesn't list schedules defined in the repository's `paradime_schedules.yml`.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{Optional: true, MarkdownDescription: "The workspace to read, for a company token. Defaults to the provider's."},
			"schedules": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The schedules.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"slug":               text("The schedule's slug."),
					"name":               text("The display name."),
					"schedule":           text("The cron expression, or `OFF`."),
					"timezone":           text("The timezone the cron expression runs in; null for UTC."),
					"environment":        text("The slug of the Bolt environment it runs in; null when that environment no longer exists."),
					"commands":           schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The commands each run runs."},
					"git_branch":         text("The git branch it runs; null for the environment's."),
					"owner_email":        text("The email of its owner."),
					"description":        text("What it is for."),
					"sla_seconds":        schema.Int64Attribute{Computed: true, MarkdownDescription: "How long a run may take, in seconds, before it breaches its SLA."},
					"trigger_on_merge":   flag("Whether a merge to its branch starts a run."),
					"trigger_on_webhook": flag("Whether its Trigger URLs start it."),
					"suspended":          flag("Whether it is paused."),
					"updated_at":         text("When it was last saved."),
				}},
			},
		},
	}
}

func (d *boltSchedulesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *boltSchedulesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model boltSchedulesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	schedules, err := d.client.ListBoltSchedules(ctx, model.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not list the Bolt schedules", err)
		return
	}
	objects := make([]attr.Value, 0, len(schedules))
	for i := range schedules {
		obj, diags := boltScheduleObject(ctx, &schedules[i])
		resp.Diagnostics.Append(diags...)
		objects = append(objects, obj)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	list, diags := types.ListValue(boltScheduleObjectType, objects)
	resp.Diagnostics.Append(diags...)
	model.Schedules = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func boltScheduleObject(ctx context.Context, s *client.BoltSchedule) (types.Object, diag.Diagnostics) {
	commands := s.Commands
	if commands == nil {
		commands = []string{}
	}
	list, diags := types.ListValueFrom(ctx, types.StringType, commands)
	if diags.HasError() {
		return types.ObjectNull(boltScheduleObjectType.AttrTypes), diags
	}
	return types.ObjectValue(boltScheduleObjectType.AttrTypes, map[string]attr.Value{
		"slug":               types.StringValue(s.Slug),
		"name":               types.StringValue(s.Name),
		"schedule":           stringPtrValue(s.Schedule),
		"timezone":           stringPtrValue(s.Timezone),
		"environment":        linkSlug(s.Environment),
		"commands":           list,
		"git_branch":         stringPtrValue(s.GitBranch),
		"owner_email":        stringPtrValue(s.OwnerEmail),
		"description":        stringPtrValue(s.Description),
		"sla_seconds":        types.Int64PointerValue(s.SLASeconds),
		"trigger_on_merge":   boolPtrValue(s.TriggerOnMerge),
		"trigger_on_webhook": boolPtrValue(s.TriggerOnWebhook),
		"suspended":          boolPtrValue(s.IsSuspended),
		"updated_at":         stringPtrValue(s.UpdatedAt),
	})
}
