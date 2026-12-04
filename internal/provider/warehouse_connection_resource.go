package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*warehouseConnectionResource)(nil)
	_ resource.ResourceWithConfigure      = (*warehouseConnectionResource)(nil)
	_ resource.ResourceWithImportState    = (*warehouseConnectionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*warehouseConnectionResource)(nil)
)

// NewWarehouseConnectionResource builds the paradime_warehouse_connection resource.
func NewWarehouseConnectionResource() resource.Resource {
	return &warehouseConnectionResource{}
}

type warehouseConnectionResource struct {
	client *client.Client
}

type warehouseConnectionModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	Scope           types.String `tfsdk:"scope"`
	EnvironmentSlug types.String `tfsdk:"environment_slug"`
	ConnectionID    types.String `tfsdk:"connection_id"`
	Name            types.String `tfsdk:"name"`
	TargetName      types.String `tfsdk:"target_name"`
	Threads         types.Int64  `tfsdk:"threads"`
	IsDefault       types.Bool   `tfsdk:"is_default"`
	Type            types.String `tfsdk:"type"`

	Snowflake         types.Object `tfsdk:"snowflake"`
	BigQuery          types.Object `tfsdk:"bigquery"`
	Databricks        types.Object `tfsdk:"databricks"`
	Redshift          types.Object `tfsdk:"redshift"`
	DuckDB            types.Object `tfsdk:"duckdb"`
	Firebolt          types.Object `tfsdk:"firebolt"`
	ProfileConnection types.Object `tfsdk:"profile_connection"`
}

// adapters returns the adapter attributes by name.
func (m *warehouseConnectionModel) adapters() map[string]*types.Object {
	return map[string]*types.Object{
		"snowflake": &m.Snowflake, "bigquery": &m.BigQuery, "databricks": &m.Databricks,
		"redshift": &m.Redshift, "duckdb": &m.DuckDB, "firebolt": &m.Firebolt,
		"profile_connection": &m.ProfileConnection,
	}
}

func (m *warehouseConnectionModel) key() client.ConnectionKey {
	return client.ConnectionKey{
		Scope:           m.Scope.ValueString(),
		EnvironmentSlug: m.EnvironmentSlug.ValueString(),
		ConnectionID:    m.ConnectionID.ValueString(),
	}
}

func (r *warehouseConnectionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_warehouse_connection"
}

func adapterAttrTypes(spec adapterSpec) map[string]attr.Type {
	types_ := map[string]attr.Type{}
	for _, f := range spec.fields {
		switch f.kind {
		case kindBool:
			types_[f.name] = types.BoolType
		case kindStringList:
			types_[f.name] = types.ListType{ElemType: types.StringType}
		default:
			types_[f.name] = types.StringType
		}
	}
	return types_
}

func adapterSchema(spec adapterSpec) schema.SingleNestedAttribute {
	attributes := map[string]schema.Attribute{}
	for _, f := range spec.fields {
		switch f.kind {
		case kindBool:
			attributes[f.name] = schema.BoolAttribute{MarkdownDescription: f.description, Optional: true}
		case kindStringList:
			attributes[f.name] = schema.ListAttribute{MarkdownDescription: f.description, Optional: true, ElementType: types.StringType}
		default:
			validators := []validator.String{stringvalidator.LengthAtLeast(1)}
			if len(f.values) > 0 {
				validators = []validator.String{stringvalidator.OneOf(f.values...)}
			}
			attributes[f.name] = schema.StringAttribute{
				MarkdownDescription: f.description, Optional: true, Sensitive: f.secret, Validators: validators,
			}
		}
	}
	var others []path.Expression
	for _, other := range adapterSpecs {
		if other.name != spec.name {
			others = append(others, path.MatchRoot(other.name))
		}
	}
	return schema.SingleNestedAttribute{
		MarkdownDescription: spec.description + " Set exactly one warehouse.",
		Optional:            true,
		Attributes:          attributes,
		Validators:          []validator.Object{objectvalidator.ConflictsWith(others...)},
	}
}

func (r *warehouseConnectionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "`<scope>/<environment_slug>/<connection_id>`, or `<scope>/<connection_id>` for a workspace-level connection.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"workspace_uid": schema.StringAttribute{
			MarkdownDescription: "The workspace the connection belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the connection.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"scope": schema.StringAttribute{
			MarkdownDescription: "Who uses the connection: `SCHEDULER`, the Bolt runs of a Bolt environment; `AGENT`, the DinoAI agent of an agent environment; " +
				"`DEVELOPMENT_SHARED`, the part of the Code IDE connection every user shares, such as the Snowflake account (never a user's own settings or credentials, which each user enters in their IDE onboarding); " +
				"or `COST`, the connection Radar reads warehouse cost through (BigQuery, Firebolt, Redshift or Snowflake). Changing it replaces the connection.",
			Required:      true,
			Validators:    []validator.String{stringvalidator.OneOf(connectionScopes...)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"environment_slug": schema.StringAttribute{
			MarkdownDescription: "The slug of the connection's environment: required for `SCHEDULER` and `AGENT`, not used otherwise. Changing it replaces the connection.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"connection_id": schema.StringAttribute{
			MarkdownDescription: "The connection's id within its environment; `default` when left out. An environment can hold several connections. A `COST` connection's is always `default`. Changing it replaces the connection.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(client.DefaultConnectionID),
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"name": schema.StringAttribute{
			MarkdownDescription: "The connection's name. Required, except for `COST`, which doesn't use it.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"target_name": schema.StringAttribute{
			MarkdownDescription: "The dbt target name runs see. Required, except for `COST`, which doesn't use it.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"threads": schema.Int64Attribute{
			MarkdownDescription: "How many threads dbt runs with. Required for `SCHEDULER` and `AGENT`; each user sets their own for `DEVELOPMENT_SHARED`.",
			Optional:            true,
			Validators:          []validator.Int64{int64validator.AtLeast(1)},
		},
		"is_default": schema.BoolAttribute{
			MarkdownDescription: "Whether the connection is its environment's default. An environment's first connection is its default. " +
				"Set it to `true` to make this one the default; to move the default away, set it on another connection. " +
				"Paradime refuses to delete the default while the environment has other connections.",
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		},
		"type": schema.StringAttribute{
			MarkdownDescription: "The warehouse the connection opens, such as `SNOWFLAKE`.",
			Computed:            true,
		},
	}
	for _, spec := range adapterSpecs {
		attributes[spec.name] = adapterSchema(spec)
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A data warehouse connection of a Paradime workspace: for a Bolt or agent environment, the shared part of " +
			"the Code IDE connection, or Radar's cost connection. Set exactly one warehouse attribute.\n\n" +
			"Paradime tests a connection before it saves it, on create and on every change: a refused connection fails " +
			"the apply with `CONNECTION_TEST_FAILED`, and nothing is saved. A `DEVELOPMENT_SHARED` connection is saved " +
			"without a test, and changing one rewrites every user's dbt profile.\n\n" +
			"Secrets are write-only in Paradime: Terraform keeps the values you set, in the state, and can't see a secret " +
			"changed outside Terraform. Use external-secret references to keep them out of the state.\n\n" +
			"Paradime refuses to delete an environment's default connection while the environment has other connections. " +
			"To remove the default and make another connection the default in one apply, set `is_default = true` on the " +
			"other one: the delete waits for it. If the other one references the old default, Terraform deletes the old " +
			"default first: give the old default `lifecycle { create_before_destroy = true }`.",
		Attributes: attributes,
	}
}

func (r *warehouseConnectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *warehouseConnectionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config warehouseConnectionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Scope.IsUnknown() {
		return
	}
	scope := config.Scope.ValueString()
	hasEnvironment := client.ScopeHasEnvironment(scope)
	switch {
	case hasEnvironment && config.EnvironmentSlug.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("environment_slug"), "Missing environment", fmt.Sprintf("A %s connection names its environment.", scope))
	case !hasEnvironment && !config.EnvironmentSlug.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("environment_slug"), "Unexpected environment", fmt.Sprintf("A %s connection belongs to no environment: leave `environment_slug` out.", scope))
	}
	if scope == client.ScopeCost {
		if isSet(config.ConnectionID) && config.ConnectionID.ValueString() != client.DefaultConnectionID {
			resp.Diagnostics.AddAttributeError(path.Root("connection_id"), "Invalid connection id", "A COST connection's id is always `default`.")
		}
		for name, v := range map[string]attr.Value{"name": config.Name, "target_name": config.TargetName, "threads": config.Threads} {
			if !v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Not used by COST", fmt.Sprintf("A COST connection has no `%s`: leave it out.", name))
			}
		}
	} else {
		for name, v := range map[string]attr.Value{"name": config.Name, "target_name": config.TargetName} {
			if v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Missing attribute", fmt.Sprintf("A %s connection needs `%s`.", scope, name))
			}
		}
	}
	if hasEnvironment && config.Threads.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("threads"), "Missing attribute", fmt.Sprintf("A %s connection needs `threads`.", scope))
	}
	if scope == client.ScopeDevelopmentShared && !config.Threads.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("threads"), "Not used by DEVELOPMENT_SHARED", "Each user sets their own threads: leave `threads` out.")
	}
	if !config.IsDefault.IsNull() && !config.IsDefault.IsUnknown() && !config.IsDefault.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("is_default"), "Invalid is_default",
			"A connection stops being the default only when another becomes it: set `is_default = true` on that one, and leave this one's out.")
	}
	set, unknown := 0, false
	for name, adapter := range config.adapters() {
		switch {
		case adapter.IsUnknown():
			unknown = true
		case !adapter.IsNull():
			set++
			if scope == client.ScopeDevelopmentShared {
				values := adapter.Attributes()
				for _, field := range developmentPersonalFields[name] {
					if v, ok := values[field]; ok && !v.IsNull() {
						resp.Diagnostics.AddAttributeError(path.Root(name).AtName(field), "Set by each user",
							"Each user sets this in their own IDE onboarding: a DEVELOPMENT_SHARED connection holds only what the workspace shares. Leave it out.")
					}
				}
			}
		}
	}
	if set == 0 && !unknown {
		names := make([]string, len(adapterSpecs))
		for i, spec := range adapterSpecs {
			names[i] = "`" + spec.name + "`"
		}
		resp.Diagnostics.AddError("Missing warehouse", "Set one of "+strings.Join(names, ", ")+".")
	}
}

func (r *warehouseConnectionResource) input(ctx context.Context, m *warehouseConnectionModel) (client.WarehouseConnectionInput, diag.Diagnostics) {
	input := client.WarehouseConnectionInput{
		Key:        m.key(),
		Name:       optionalString(m.Name),
		TargetName: optionalString(m.TargetName),
	}
	if !m.Threads.IsNull() && !m.Threads.IsUnknown() {
		threads := m.Threads.ValueInt64()
		input.Threads = &threads
	}
	var diags diag.Diagnostics
	adapters := m.adapters()
	for _, spec := range adapterSpecs {
		obj := adapters[spec.name]
		if obj.IsNull() || obj.IsUnknown() {
			continue
		}
		settings := map[string]any{}
		values := obj.Attributes()
		for _, f := range spec.fields {
			v, ok := values[f.name]
			if !ok || v.IsNull() || v.IsUnknown() {
				continue
			}
			switch val := v.(type) {
			case types.String:
				settings[f.gql] = val.ValueString()
			case types.Bool:
				settings[f.gql] = val.ValueBool()
			case types.List:
				var list []string
				diags.Append(val.ElementsAs(ctx, &list, false)...)
				settings[f.gql] = list
			}
		}
		input.Adapter = map[string]any{spec.gql: settings}
	}
	return input, diags
}

func (r *warehouseConnectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan warehouseConnectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	input, diags := r.input(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	conn, err := r.client.CreateWarehouseConnection(ctx, ws, input)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) {
			err = fmt.Errorf("%w\n\nTo manage the connection that exists, import it: terraform import <address> %s, or give it the same settings", err, plan.importID())
		}
		apiError(&resp.Diagnostics, "Could not create the warehouse connection", err)
		return
	}
	// Save it right away, so a failure below leaves it in the state.
	created := plan
	resp.Diagnostics.Append(created.fromAPI(ctx, conn, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &created)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.IsDefault.ValueBool() && !boolValue(conn.IsDefault) {
		if conn, err = r.client.SetDefaultWarehouseConnection(ctx, ws, plan.key()); err != nil {
			apiError(&resp.Diagnostics, "Could not make the connection its environment's default", err)
			return
		}
		resp.Diagnostics.Append(created.fromAPI(ctx, conn, &plan)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &created)...)
	}
}

func (r *warehouseConnectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state warehouseConnectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	conn, err := r.client.GetWarehouseConnection(ctx, state.WorkspaceUID.ValueString(), state.key())
	if client.IsNotFound(err) || (err == nil && conn == nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the warehouse connection", err)
		return
	}
	prior := state
	resp.Diagnostics.Append(state.fromAPI(ctx, conn, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *warehouseConnectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state warehouseConnectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	var conn *client.WarehouseConnection
	var err error
	if !plan.Name.Equal(state.Name) || !plan.TargetName.Equal(state.TargetName) || !plan.Threads.Equal(state.Threads) || !adaptersEqual(&plan, &state) {
		input, diags := r.input(ctx, &plan)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if conn, err = r.client.UpdateWarehouseConnection(ctx, ws, input); err != nil {
			apiError(&resp.Diagnostics, "Could not update the warehouse connection", err)
			return
		}
	}
	if plan.IsDefault.ValueBool() && !state.IsDefault.ValueBool() {
		if conn, err = r.client.SetDefaultWarehouseConnection(ctx, ws, plan.key()); err != nil {
			apiError(&resp.Diagnostics, "Could not make the connection its environment's default", err)
			return
		}
	}
	if conn == nil {
		if conn, err = r.client.GetWarehouseConnection(ctx, ws, plan.key()); err == nil && conn == nil {
			err = fmt.Errorf("the connection %s no longer exists", plan.ID.ValueString())
		}
		if err != nil {
			apiError(&resp.Diagnostics, "Could not read the warehouse connection", err)
			return
		}
	}
	updated := plan
	resp.Diagnostics.Append(updated.fromAPI(ctx, conn, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &updated)...)
}

// defaultWaitTimeout is how long a delete of an environment's default connection waits for
// the environment's other connections to be deleted, or another to become the default, in
// the same apply; defaultPollInterval is how often it tries.
var (
	defaultWaitTimeout  = 30 * time.Second
	defaultPollInterval = 2 * time.Second
)

func (r *warehouseConnectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state warehouseConnectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, key := state.WorkspaceUID.ValueString(), state.key()
	deadline := time.Now().Add(defaultWaitTimeout)
	for {
		err := r.client.DeleteWarehouseConnection(ctx, ws, key)
		switch {
		case err == nil, client.IsNotFound(err):
			// NOT_FOUND: the environment, or the workspace, is gone, and the connection with it.
			return
		case !client.HasCode(err, client.CodeConflict) || time.Now().After(deadline):
			if client.HasCode(err, client.CodeConflict) {
				err = fmt.Errorf("%w\n\nThe environment still had other connections after %s. Delete them, or set `is_default = true` on one of them, first", err, defaultWaitTimeout)
			}
			apiError(&resp.Diagnostics, "Could not delete the warehouse connection", err)
			return
		}
		tflog.Debug(ctx, "Waiting for the environment's other connections to go", map[string]any{"id": state.ID.ValueString()})
		select {
		case <-ctx.Done():
			apiError(&resp.Diagnostics, "Could not delete the warehouse connection", ctx.Err())
			return
		case <-time.After(defaultPollInterval):
		}
	}
}

// ImportState takes `[<workspace_uid>/]<scope>/<environment_slug>/<connection_id>`, or
// `[<workspace_uid>/]<scope>/<connection_id>` for a workspace-level connection.
func (r *warehouseConnectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	var ws string
	if len(parts) > 1 && !isScope(parts[0]) {
		ws, parts = parts[0], parts[1:]
	}
	var key client.ConnectionKey
	switch {
	case len(parts) == 3 && client.ScopeHasEnvironment(parts[0]):
		key = client.ConnectionKey{Scope: parts[0], EnvironmentSlug: parts[1], ConnectionID: parts[2]}
	case len(parts) == 2 && isScope(parts[0]) && !client.ScopeHasEnvironment(parts[0]):
		key = client.ConnectionKey{Scope: parts[0], ConnectionID: parts[1]}
	}
	if key.Scope == "" || key.ConnectionID == "" || (key.EnvironmentSlug == "" && client.ScopeHasEnvironment(key.Scope)) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf(
			"Expected [<workspace_uid>/]<scope>/<environment_slug>/<connection_id> for SCHEDULER and AGENT, or [<workspace_uid>/]<scope>/<connection_id> for DEVELOPMENT_SHARED and COST; got %q.", req.ID))
		return
	}
	set := map[string]any{"scope": key.Scope, "connection_id": key.ConnectionID}
	if key.EnvironmentSlug != "" {
		set["environment_slug"] = key.EnvironmentSlug
	}
	if ws != "" {
		set["workspace_uid"] = ws
	}
	for name, value := range set {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
	}
}

func isScope(s string) bool {
	for _, scope := range connectionScopes {
		if s == scope {
			return true
		}
	}
	return false
}

func (m *warehouseConnectionModel) importID() string {
	k := m.key()
	if client.ScopeHasEnvironment(k.Scope) {
		return k.Scope + "/" + k.EnvironmentSlug + "/" + k.ConnectionID
	}
	return k.Scope + "/" + k.ConnectionID
}

func adaptersEqual(a, b *warehouseConnectionModel) bool {
	as, bs := a.adapters(), b.adapters()
	for name := range as {
		if !as[name].Equal(*bs[name]) {
			return false
		}
	}
	return true
}

// fromAPI copies what the API returned into m. prior is what Terraform holds: the plan
// after a change, the state on a read. The API never returns secrets, so they keep prior's
// values, unless the API reports none stored. A setting prior leaves unset stays unset when
// the API holds Paradime's default for it, so leaving a setting out of the configuration
// shows no change; on import, when prior holds no warehouse settings, every setting the API
// returns is taken.
func (m *warehouseConnectionModel) fromAPI(ctx context.Context, conn *client.WarehouseConnection, prior *warehouseConnectionModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(prior.importID())
	m.Type = types.StringValue(conn.Type)
	m.IsDefault = types.BoolValue(boolValue(conn.IsDefault))
	importing := true
	for _, obj := range prior.adapters() {
		if !obj.IsNull() && !obj.IsUnknown() {
			importing = false
		}
	}
	keep := func(priorValue attr.Value) bool { return importing || !priorValue.IsNull() }
	if keep(prior.Name) {
		m.Name = stringPtrValue(conn.Name)
	}
	if keep(prior.TargetName) {
		m.TargetName = stringPtrValue(conn.TargetName)
	}
	if keep(prior.Threads) {
		if conn.Threads == nil {
			m.Threads = types.Int64Null()
		} else {
			m.Threads = types.Int64Value(*conn.Threads)
		}
	}

	spec := adapterForType(conn.Type)
	adapters, priorAdapters := m.adapters(), prior.adapters()
	for _, s := range adapterSpecs {
		*adapters[s.name] = types.ObjectNull(adapterAttrTypes(s))
	}
	if spec == nil {
		diags.AddWarning("Unknown warehouse type", fmt.Sprintf("Paradime reports a %s connection, which this version of the provider doesn't know: upgrade the provider to manage its settings.", conn.Type))
		return diags
	}
	var priorValues map[string]attr.Value
	if obj := priorAdapters[spec.name]; !obj.IsNull() && !obj.IsUnknown() {
		priorValues = obj.Attributes()
	}
	values := map[string]attr.Value{}
	for _, f := range spec.fields {
		priorValue, ok := priorValues[f.name]
		if !ok {
			priorValue = nullOf(f)
		}
		if f.secret {
			if stored, _ := conn.Settings[f.has].(bool); !stored {
				values[f.name] = nullOf(f)
			} else {
				values[f.name] = priorValue
			}
			continue
		}
		if priorValues != nil && priorValue.IsNull() {
			values[f.name] = priorValue
			continue
		}
		raw := conn.Settings[f.gql]
		switch f.kind {
		case kindBool:
			b, isBool := raw.(bool)
			if !isBool {
				values[f.name] = types.BoolNull()
			} else {
				values[f.name] = types.BoolValue(b)
			}
		case kindStringList:
			list, _ := raw.([]any)
			if raw == nil {
				values[f.name] = types.ListNull(types.StringType)
				continue
			}
			strs := make([]string, 0, len(list))
			for _, v := range list {
				strs = append(strs, fmt.Sprint(v))
			}
			lv, d := types.ListValueFrom(ctx, types.StringType, strs)
			diags.Append(d...)
			values[f.name] = lv
		default:
			s, isString := raw.(string)
			if !isString {
				values[f.name] = types.StringNull()
			} else {
				values[f.name] = types.StringValue(s)
			}
		}
	}
	obj, d := types.ObjectValue(adapterAttrTypes(*spec), values)
	diags.Append(d...)
	*adapters[spec.name] = obj
	return diags
}

func nullOf(f adapterField) attr.Value {
	switch f.kind {
	case kindBool:
		return types.BoolNull()
	case kindStringList:
		return types.ListNull(types.StringType)
	default:
		return types.StringNull()
	}
}
