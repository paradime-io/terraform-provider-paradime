package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                   = (*integrationResource)(nil)
	_ resource.ResourceWithConfigure      = (*integrationResource)(nil)
	_ resource.ResourceWithImportState    = (*integrationResource)(nil)
	_ resource.ResourceWithValidateConfig = (*integrationResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*integrationResource)(nil)
)

// NewIntegrationResource builds the paradime_integration resource.
func NewIntegrationResource() resource.Resource {
	return &integrationResource{}
}

type integrationResource struct {
	client *client.Client
}

type integrationModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Status       types.String `tfsdk:"status"`
	UpdatedAt    types.String `tfsdk:"updated_at"`

	Looker      types.Object `tfsdk:"looker"`
	Fivetran    types.Object `tfsdk:"fivetran"`
	Datadog     types.Object `tfsdk:"datadog"`
	Tableau     types.Object `tfsdk:"tableau"`
	PowerBI     types.Object `tfsdk:"power_bi"`
	DataHub     types.Object `tfsdk:"datahub"`
	Sigma       types.Object `tfsdk:"sigma"`
	ThoughtSpot types.Object `tfsdk:"thoughtspot"`
	Lightdash   types.Object `tfsdk:"lightdash"`
	Omni        types.Object `tfsdk:"omni"`
	Metabase    types.Object `tfsdk:"metabase"`
	Airbyte     types.Object `tfsdk:"airbyte"`
	Hightouch   types.Object `tfsdk:"hightouch"`
	NewRelic    types.Object `tfsdk:"new_relic"`
	PagerDuty   types.Object `tfsdk:"pagerduty"`
	IncidentIO  types.Object `tfsdk:"incident_io"`
	Rootly      types.Object `tfsdk:"rootly"`
}

// blocks returns the integration attributes by name.
func (m *integrationModel) blocks() map[string]*types.Object {
	return map[string]*types.Object{
		"looker": &m.Looker, "fivetran": &m.Fivetran, "datadog": &m.Datadog, "tableau": &m.Tableau,
		"power_bi": &m.PowerBI, "datahub": &m.DataHub, "sigma": &m.Sigma, "thoughtspot": &m.ThoughtSpot,
		"lightdash": &m.Lightdash, "omni": &m.Omni, "metabase": &m.Metabase, "airbyte": &m.Airbyte,
		"hightouch": &m.Hightouch, "new_relic": &m.NewRelic, "pagerduty": &m.PagerDuty,
		"incident_io": &m.IncidentIO, "rootly": &m.Rootly,
	}
}

// spec returns the integration whose attribute is set; else, as after an import, the one
// the id names. Nil when neither is known.
func (m *integrationModel) spec() *integrationSpec {
	blocks := m.blocks()
	for i := range integrationSpecs {
		if obj := blocks[integrationSpecs[i].name]; !obj.IsNull() && !obj.IsUnknown() {
			return &integrationSpecs[i]
		}
	}
	if isSet(m.ID) {
		return integrationNamed(m.ID.ValueString())
	}
	return nil
}

func (r *integrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func integrationAttrTypes(spec integrationSpec) map[string]attr.Type {
	attrTypes := map[string]attr.Type{}
	for _, f := range spec.fields {
		if f.kind == integrationStringSet {
			attrTypes[f.name] = types.SetType{ElemType: types.StringType}
		} else {
			attrTypes[f.name] = types.StringType
		}
	}
	return attrTypes
}

func integrationSchema(spec integrationSpec) schema.SingleNestedAttribute {
	attributes := map[string]schema.Attribute{}
	for _, f := range spec.fields {
		if f.kind == integrationStringSet {
			validators := []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))}
			if f.required {
				validators = append(validators, setvalidator.SizeAtLeast(1))
			}
			attributes[f.name] = schema.SetAttribute{
				MarkdownDescription: f.description, ElementType: types.StringType,
				Required: f.required, Optional: !f.required, Validators: validators,
			}
			continue
		}
		validators := []validator.String{stringvalidator.LengthAtLeast(1)}
		if len(f.values) > 0 {
			validators = []validator.String{stringvalidator.OneOf(f.values...)}
		}
		attributes[f.name] = schema.StringAttribute{
			MarkdownDescription: f.description, Required: f.required, Optional: !f.required,
			Sensitive: f.secret || f.hint != "", Validators: validators,
		}
	}
	var others []path.Expression
	for _, other := range integrationSpecs {
		if other.name != spec.name {
			others = append(others, path.MatchRoot(other.name))
		}
	}
	return schema.SingleNestedAttribute{
		MarkdownDescription: spec.description + " Set exactly one integration.",
		Optional:            true,
		Attributes:          attributes,
		Validators:          []validator.Object{objectvalidator.ConflictsWith(others...)},
	}
}

func (r *integrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "The integration's attribute name, such as `looker`: a workspace has at most one of each integration.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"workspace_uid": schema.StringAttribute{
			MarkdownDescription: "The workspace the integration belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the integration.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"status": schema.StringAttribute{
			MarkdownDescription: "`CONNECTED`, or `SYNCING` while the first import runs.",
			Computed:            true,
		},
		"updated_at": schema.StringAttribute{
			MarkdownDescription: "When the credentials were last saved.",
			Computed:            true,
		},
	}
	for _, spec := range integrationSpecs {
		attributes[spec.name] = integrationSchema(spec)
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A credential-based integration of a Paradime workspace, such as Looker, Fivetran or Datadog. " +
			"Set exactly one integration attribute. A workspace has at most one of each integration: switching to another " +
			"integration replaces the resource.\n\n" +
			"Paradime tests the credentials before it saves them, on create and on every change: refused credentials fail " +
			"the apply with `CONNECTION_TEST_FAILED`, and nothing is saved. Saving starts what connecting starts in the " +
			"settings page, such as the first import. Paradime refuses URLs and hosts that don't resolve to a public " +
			"address. Destroying the resource disconnects the integration.\n\n" +
			"Secrets are write-only in Paradime: Terraform keeps the values you set, in the state, and can't see a secret " +
			"changed outside Terraform. Paradime refuses to change an endpoint setting, such as a host or a client id, " +
			"unless the secrets are sent again: keep them in the configuration.\n\n" +
			"Creating the resource is refused when the integration is already connected: import it to manage it.",
		Attributes: attributes,
	}
}

func (r *integrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *integrationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config integrationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, obj := range config.blocks() {
		if !obj.IsNull() {
			return
		}
	}
	names := make([]string, len(integrationSpecs))
	for i, spec := range integrationSpecs {
		names[i] = "`" + spec.name + "`"
	}
	resp.Diagnostics.AddError("Missing integration", "Set one of "+strings.Join(names, ", ")+".")
}

// ModifyPlan replaces the resource when the configuration switches to another integration:
// they are different objects in Paradime.
func (r *integrationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan integrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := plan.spec()
	if spec == nil {
		return
	}
	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), spec.name)...)
		return
	}
	var state integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if prior := state.spec(); prior != nil && prior.name != spec.name {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root(spec.name), path.Root(prior.name))
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), spec.name)...)
	}
}

// config returns the integration's IntegrationConfigInput: its configured values, by
// GraphQL name.
func (m *integrationModel) config(ctx context.Context, spec *integrationSpec) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	settings := map[string]any{}
	obj := m.blocks()[spec.name]
	if obj.IsNull() || obj.IsUnknown() {
		return map[string]any{spec.gql: settings}, diags
	}
	values := obj.Attributes()
	for _, f := range spec.fields {
		v, ok := values[f.name]
		if !ok || v.IsNull() || v.IsUnknown() {
			continue
		}
		switch val := v.(type) {
		case types.String:
			settings[f.gql] = val.ValueString()
		case types.Set:
			var list []string
			diags.Append(val.ElementsAs(ctx, &list, false)...)
			sort.Strings(list)
			settings[f.gql] = list
		}
	}
	return map[string]any{spec.gql: settings}, diags
}

func (r *integrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan integrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := plan.spec()
	if spec == nil {
		resp.Diagnostics.AddError("Missing integration", "Set one integration attribute.")
		return
	}
	ws := plan.WorkspaceUID.ValueString()

	// setIntegration replaces the credentials of a connected integration: refuse to take one
	// over, which a destroy would then disconnect.
	existing, err := r.client.GetIntegration(ctx, ws, spec.enum)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the integration", err)
		return
	}
	if existing != nil && existing.Connected() {
		id := spec.name
		if ws != "" {
			id = ws + "/" + id
		}
		resp.Diagnostics.AddAttributeError(path.Root(spec.name), "Integration already connected",
			fmt.Sprintf("%s is already connected in this workspace. Import it to manage it: `terraform import <address> %s`, or an `import` block.", spec.enum, id))
		return
	}

	config, diags := plan.config(ctx, spec)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	integration, err := r.client.SetIntegration(ctx, ws, config)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not connect the integration", err)
		return
	}
	created := plan
	resp.Diagnostics.Append(created.fromAPI(ctx, spec, integration, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &created)...)
}

func (r *integrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := state.spec()
	if spec == nil {
		resp.Diagnostics.AddError("Unknown integration", fmt.Sprintf("The state names no integration this provider knows (id %q).", state.ID.ValueString()))
		return
	}
	ws := state.WorkspaceUID.ValueString()
	integration, err := r.client.GetIntegration(ctx, ws, spec.enum)
	if workspaceGone(ctx, r.client, ws, err) || (err == nil && (integration == nil || !integration.Connected())) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the integration", err)
		return
	}
	prior := state
	resp.Diagnostics.Append(state.fromAPI(ctx, spec, integration, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *integrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan integrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := plan.spec()
	if spec == nil {
		resp.Diagnostics.AddError("Missing integration", "Set one integration attribute.")
		return
	}
	config, diags := plan.config(ctx, spec)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	integration, err := r.client.SetIntegration(ctx, plan.WorkspaceUID.ValueString(), config)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not update the integration", err)
		return
	}
	updated := plan
	resp.Diagnostics.Append(updated.fromAPI(ctx, spec, integration, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &updated)...)
}

func (r *integrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := state.spec()
	if spec == nil {
		return
	}
	ws := state.WorkspaceUID.ValueString()
	_, err := r.client.DisconnectIntegration(ctx, ws, spec.enum)
	if err != nil && !workspaceGone(ctx, r.client, ws, err) {
		apiError(&resp.Diagnostics, "Could not disconnect the integration", err)
	}
}

// ImportState takes `[<workspace_uid>/]<integration>`, where the integration is its
// attribute name, such as `power_bi`, or its Paradime name, such as `POWER_BI`.
func (r *integrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ws, name := "", req.ID
	if i := strings.LastIndex(req.ID, "/"); i >= 0 {
		ws, name = req.ID[:i], req.ID[i+1:]
	}
	spec := integrationNamed(name)
	if spec == nil || (ws == "" && strings.Contains(req.ID, "/")) {
		names := make([]string, len(integrationSpecs))
		for i, s := range integrationSpecs {
			names[i] = s.name
		}
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf(
			"Expected [<workspace_uid>/]<integration>, where the integration is one of %s; got %q.", strings.Join(names, ", "), req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), spec.name)...)
	if ws != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), ws)...)
	}
}

// workspaceGone reports whether err says the workspace uid is gone, and what it held with
// it. A request naming a deleted workspace in X-Paradime-Workspace is MISSING_CAPABILITY,
// as for a workspace the key may not use: then the workspace is read by its uid, which is
// NOT_FOUND once it is deleted.
func workspaceGone(ctx context.Context, c *client.Client, uid string, err error) bool {
	if client.IsNotFound(err) {
		return true
	}
	if !client.HasCode(err, client.CodeMissingCapability) {
		return false
	}
	if uid = c.Workspace(uid); uid == "" {
		return false
	}
	_, wsErr := c.GetWorkspace(ctx, uid)
	return client.IsNotFound(wsErr)
}

// secretHint is secret_hint in the backend: the last four characters of a value, masked.
func secretHint(value string) string {
	if len(value) > 8 {
		return "****" + value[len(value)-4:]
	}
	return "****"
}

// fromAPI copies what the API returned into m. prior is what Terraform holds: the plan
// after a change, the state on a read. The API never returns secrets, so they keep
// prior's values, unless the API reports none saved. A setting the API saves in another
// form, such as a host given as a URL, keeps prior's value while it saves as the API's.
// On import, when prior holds no settings, every setting the API returns is taken.
func (m *integrationModel) fromAPI(ctx context.Context, spec *integrationSpec, integration *client.Integration, prior *integrationModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(spec.name)
	m.Status = types.StringValue(integration.Status)
	m.UpdatedAt = stringPtrValue(integration.UpdatedAt)

	blocks, priorBlocks := m.blocks(), prior.blocks()
	for _, s := range integrationSpecs {
		*blocks[s.name] = types.ObjectNull(integrationAttrTypes(s))
	}
	var priorValues map[string]attr.Value
	if obj := priorBlocks[spec.name]; !obj.IsNull() && !obj.IsUnknown() {
		priorValues = obj.Attributes()
	}
	settings := integration.Settings
	values := map[string]attr.Value{}
	for _, f := range spec.fields {
		priorValue, ok := priorValues[f.name]
		if !ok || priorValue.IsUnknown() {
			priorValue = integrationNull(f)
		}
		switch {
		case f.secret:
			if stored, _ := settings[f.has].(bool); stored {
				values[f.name] = priorValue
			} else {
				values[f.name] = types.StringNull()
			}
		case f.hint != "":
			hint, _ := settings[f.hint].(string)
			if s, isString := priorValue.(types.String); isString && !s.IsNull() && secretHint(s.ValueString()) == hint {
				values[f.name] = priorValue
			} else {
				values[f.name] = types.StringNull()
			}
		case f.kind == integrationStringSet:
			raw, _ := settings[f.gql].([]any)
			strs := make([]string, 0, len(raw))
			for _, v := range raw {
				strs = append(strs, fmt.Sprint(v))
			}
			if len(strs) == 0 && priorValue.IsNull() {
				values[f.name] = priorValue
				continue
			}
			set, d := types.SetValueFrom(ctx, types.StringType, strs)
			diags.Append(d...)
			values[f.name] = set
		default:
			saved, _ := settings[f.gql].(string)
			s, _ := priorValue.(types.String)
			switch {
			case saved == "":
				values[f.name] = types.StringNull()
			case !s.IsNull() && normalized(f, s.ValueString()) == saved:
				values[f.name] = s
			default:
				values[f.name] = types.StringValue(saved)
			}
		}
	}
	obj, d := types.ObjectValue(integrationAttrTypes(*spec), values)
	diags.Append(d...)
	*blocks[spec.name] = obj
	return diags
}

func normalized(f integrationField, value string) string {
	if f.normalize == nil {
		return value
	}
	return f.normalize(value)
}

func integrationNull(f integrationField) attr.Value {
	if f.kind == integrationStringSet {
		return types.SetNull(types.StringType)
	}
	return types.StringNull()
}
