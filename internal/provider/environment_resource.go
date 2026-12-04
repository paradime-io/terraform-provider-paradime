package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*environmentResource)(nil)
	_ resource.ResourceWithConfigure      = (*environmentResource)(nil)
	_ resource.ResourceWithImportState    = (*environmentResource)(nil)
	_ resource.ResourceWithValidateConfig = (*environmentResource)(nil)
)

// The API trims a name and refuses a blank one: refuse surrounding whitespace too, so the
// stored name always equals the configured one.
var trimmedName = regexp.MustCompile(`^\S(?:.*\S)?$`)

// NewEnvironmentResource builds the paradime_environment resource.
func NewEnvironmentResource() resource.Resource {
	return &environmentResource{}
}

type environmentResource struct {
	client *client.Client
}

type environmentResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	WorkspaceUID       types.String `tfsdk:"workspace_uid"`
	Slug               types.String `tfsdk:"slug"`
	Type               types.String `tfsdk:"type"`
	Name               types.String `tfsdk:"name"`
	Branch             types.String `tfsdk:"branch"`
	DbtVersion         types.String `tfsdk:"dbt_version"`
	IsDefault          types.Bool   `tfsdk:"is_default"`
	DeferToEnvironment types.String `tfsdk:"defer_to_environment"`
	DeferToSchedule    types.String `tfsdk:"defer_to_schedule"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *environmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (r *environmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Bolt (`SCHEDULER`) or DinoAI agent (`AGENT`) environment in a Paradime workspace.\n\n" +
			"Every workspace has a default Bolt environment and a default agent environment. Import them to manage " +
			"them: their slugs are the `default_bolt_environment` and `default_agent_environment` of `paradime_workspace`. " +
			"In older workspaces, the default Bolt environment is the built-in `production`, which can't be created or " +
			"deleted; in workspaces created since, the slugs are generated.\n\n" +
			"Paradime keeps a default environment of each type: destroying the default leaves it in Paradime, with a " +
			"warning, and removes it from the Terraform state; it goes when its workspace is deleted. To delete it, " +
			"set `is_default = true` on another environment of its type. " +
			"Paradime refuses to delete a Bolt environment an agent environment defers to: point the agent elsewhere first. " +
			"To remove a Bolt environment and point its agents elsewhere in one apply, give the Bolt environment " +
			"`lifecycle { create_before_destroy = true }`: Terraform then updates the agents before deleting it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The environment's slug.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the environment belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the environment.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The environment's slug: its id in the API, in schedules and in connections. " +
					"Lowercase letters and digits in groups joined by single hyphens, at most 80 characters. " +
					"Paradime makes one from the name when left out; set it so that a retried apply finds the environment " +
					"it created instead of creating another. Changing it replaces the environment.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, client.SlugMaxLength),
					stringvalidator.RegexMatches(regexp.MustCompile(client.SlugPattern),
						"must be lowercase letters and digits in groups joined by single hyphens"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIfConfigured(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "`SCHEDULER` for Bolt, `AGENT` for DinoAI agents. Changing it replaces the environment.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(client.EnvironmentTypeScheduler, client.EnvironmentTypeAgent)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The display name.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(trimmedName, "must not be blank, or start or end with whitespace"),
				},
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "The git branch the environment's runs use. Left out, they use the workspace's default branch.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"dbt_version": schema.StringAttribute{
				MarkdownDescription: "The dbt version the environment's runs use: one of the workspace's `supported_dbt_versions`. " +
					"Left out, they use the workspace's dbt version. Changing a Bolt environment's version redeploys the workspace's Bolt schedules.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether runs of its type use this environment when they name none. Only `true` can be set: to move " +
					"the default, set `is_default = true` on another environment. Left out, it is read from Paradime.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"defer_to_environment": schema.StringAttribute{
				MarkdownDescription: "For an `AGENT` environment: the slug of the Bolt environment whose latest run its runs defer to. " +
					"Conflicts with `defer_to_schedule`. When neither is set, a new agent environment defers to the default Bolt " +
					"environment, as in the Paradime UI, and later changes made outside Terraform are kept.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.ConflictsWith(path.MatchRoot("defer_to_schedule")),
					stringvalidator.LengthAtLeast(1),
				},
				PlanModifiers: []planmodifier.String{deferTarget{other: "defer_to_schedule"}},
			},
			"defer_to_schedule": schema.StringAttribute{
				MarkdownDescription: "For an `AGENT` environment: the slug of the Bolt schedule whose runs its runs defer to. Conflicts with `defer_to_environment`.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{deferTarget{other: "defer_to_environment"}},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the environment was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *environmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *environmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg environmentResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.IsDefault.IsNull() && !cfg.IsDefault.IsUnknown() && !cfg.IsDefault.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("is_default"), "is_default can only be true",
			"An environment stops being the default when another one becomes it. Set is_default = true on the environment that should be the default, and leave it out here.")
	}
	if !cfg.Type.IsUnknown() && cfg.Type.ValueString() != client.EnvironmentTypeAgent {
		for _, attr := range []struct {
			name  string
			value types.String
		}{{"defer_to_environment", cfg.DeferToEnvironment}, {"defer_to_schedule", cfg.DeferToSchedule}} {
			if !attr.value.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(attr.name), "Only agent environments defer",
					attr.name+" can only be set on an environment of type AGENT.")
			}
		}
	}
}

func (r *environmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan environmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()

	if plan.Slug.ValueString() == client.ProductionSlug {
		detail := "The slug `production` is reserved."
		if plan.Type.ValueString() == client.EnvironmentTypeScheduler {
			detail = "The slug `production` is reserved: older workspaces have a built-in Bolt environment with it, which can't be created. " +
				"Import it to manage it: `terraform import <address> production`, or an `import` block. In a newer workspace, " +
				"import the default Bolt environment by its slug: `default_bolt_environment` of `paradime_workspace`."
		}
		resp.Diagnostics.AddAttributeError(path.Root("slug"), "Can't create the production environment", detail)
		return
	}

	env, err := r.client.CreateEnvironment(ctx, ws, client.CreateEnvironmentInput{
		Type:       plan.Type.ValueString(),
		Name:       plan.Name.ValueString(),
		Slug:       optionalString(plan.Slug),
		Branch:     optionalString(plan.Branch),
		DbtVersion: optionalString(plan.DbtVersion),
	})
	if err != nil {
		if client.HasCode(err, client.CodeConflict) && !plan.Slug.IsUnknown() {
			resp.Diagnostics.AddError("Could not create the Paradime environment",
				fmt.Sprintf("%s\n\nAn environment with the slug %q may already exist with other settings. To manage it, import it "+
					"(`terraform import <address> %s`), or give it the same settings in the configuration.",
					err, plan.Slug.ValueString(), plan.Slug.ValueString()))
			return
		}
		apiError(&resp.Diagnostics, "Could not create the Paradime environment", err)
		return
	}

	// Save the environment now: if a later step fails, Terraform tracks it as tainted
	// instead of losing it.
	state := plan
	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.IsDefault.ValueBool() && !boolValue(env.IsDefault) {
		env, err = r.client.SetDefaultEnvironment(ctx, ws, env.Slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not make the Paradime environment the default", err)
			return
		}
	}
	if isSet(plan.DeferToEnvironment) || isSet(plan.DeferToSchedule) {
		env, err = r.client.SetAgentEnvironmentDeferTarget(ctx, ws, env.Slug, plan.DeferToEnvironment.ValueString(), plan.DeferToSchedule.ValueString())
		if err != nil {
			apiError(&resp.Diagnostics, "Could not set what the Paradime environment defers to", err)
			return
		}
	}

	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *environmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state environmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The type is unknown right after an import.
	env, err := r.client.GetEnvironment(ctx, state.WorkspaceUID.ValueString(), state.Slug.ValueString(), state.Type.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the Paradime environment", err)
		return
	}
	if env == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *environmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state environmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	slug := state.Slug.ValueString()

	var env *client.Environment
	var err error

	// A field set to null falls back to the workspace's branch or dbt version.
	changes := map[string]*string{}
	if !plan.Name.Equal(state.Name) {
		changes["name"] = optionalString(plan.Name)
	}
	if !plan.Branch.Equal(state.Branch) {
		changes["branch"] = optionalString(plan.Branch)
	}
	if !plan.DbtVersion.Equal(state.DbtVersion) {
		changes["dbtVersion"] = optionalString(plan.DbtVersion)
	}
	if len(changes) > 0 {
		env, err = r.client.UpdateEnvironment(ctx, ws, client.UpdateEnvironmentInput{Slug: slug, Set: changes})
		if err != nil {
			apiError(&resp.Diagnostics, "Could not update the Paradime environment", err)
			return
		}
	}

	if plan.IsDefault.ValueBool() && !state.IsDefault.ValueBool() {
		env, err = r.client.SetDefaultEnvironment(ctx, ws, slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not make the Paradime environment the default", err)
			return
		}
	}

	if !plan.DeferToEnvironment.Equal(state.DeferToEnvironment) || !plan.DeferToSchedule.Equal(state.DeferToSchedule) {
		env, err = r.client.SetAgentEnvironmentDeferTarget(ctx, ws, slug, plan.DeferToEnvironment.ValueString(), plan.DeferToSchedule.ValueString())
		if err != nil {
			apiError(&resp.Diagnostics, "Could not set what the Paradime environment defers to", err)
			return
		}
	}

	if env == nil {
		env, err = r.client.GetEnvironment(ctx, ws, slug, state.Type.ValueString())
		if err != nil {
			apiError(&resp.Diagnostics, "Could not read the Paradime environment", err)
			return
		}
		if env == nil {
			resp.Diagnostics.AddError("Paradime environment not found", fmt.Sprintf("The environment %q no longer exists.", slug))
			return
		}
	}
	plan.fromAPI(env)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state environmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	if slug == client.ProductionSlug && state.Type.ValueString() == client.EnvironmentTypeScheduler {
		resp.Diagnostics.AddWarning("The production environment was not deleted",
			"The built-in `production` Bolt environment can't be deleted. It was removed from the Terraform state and stays in Paradime as it is.")
		return
	}
	ws := state.WorkspaceUID.ValueString()
	err := r.client.DeleteEnvironment(ctx, ws, slug)

	// Paradime refuses to delete the default environment of a type, and a Bolt environment
	// an agent environment defers to. Another environment can take the default, or the
	// agents move elsewhere, in the same apply: when they don't reference this resource,
	// Terraform runs those changes at the same time as this delete, so wait briefly for them.
	// When an agent referenced this resource, Terraform updates it only after this delete,
	// unless this resource has create_before_destroy: no wait helps, and the error says so.
	var deferring []string
	isDefault := false
	deadline := time.Now().Add(deferWaitTimeout)
	for client.HasCode(err, client.CodeConflict) {
		env, getErr := r.client.GetEnvironment(ctx, ws, slug, state.Type.ValueString())
		isDefault, deferring = getErr == nil && env != nil && boolValue(env.IsDefault), nil
		if !isDefault && state.Type.ValueString() == client.EnvironmentTypeScheduler {
			deferring, _ = r.agentsDeferringTo(ctx, ws, slug)
		}
		if (!isDefault && len(deferring) == 0) || time.Now().After(deadline) {
			break
		}
		tflog.Debug(ctx, "Waiting for the environment to stop being the default or a defer target", map[string]any{"slug": slug, "agents": deferring})
		select {
		case <-ctx.Done():
			apiError(&resp.Diagnostics, "Could not delete the Paradime environment", ctx.Err())
			return
		case <-time.After(deferPollInterval):
		}
		err = r.client.DeleteEnvironment(ctx, ws, slug)
	}
	if isDefault && client.HasCode(err, client.CodeConflict) {
		resp.Diagnostics.AddWarning("The default environment was not deleted",
			fmt.Sprintf("Paradime keeps a default environment of each type, and %q is still the default after %s. It was removed from the Terraform state and stays in Paradime; "+
				"it goes when its workspace is deleted. To delete it, set `is_default = true` on another environment of its type first.", slug, deferWaitTimeout))
		return
	}

	if err != nil && !client.IsNotFound(err) {
		if len(deferring) > 0 {
			err = fmt.Errorf("%w\n\nAgent environments %s still defer to it after %s. If this apply points them elsewhere, "+
				"Terraform deletes this environment before it updates them: add `lifecycle { create_before_destroy = true }` "+
				"to this environment so Terraform updates the agents first, or apply in two steps", err, strings.Join(deferring, ", "), deferWaitTimeout)
		}
		apiError(&resp.Diagnostics, "Could not delete the Paradime environment", err)
	}
}

// deferWaitTimeout is how long a delete waits for agent environments to stop deferring to
// the environment; deferPollInterval is how often it checks.
var (
	deferWaitTimeout  = 30 * time.Second
	deferPollInterval = 2 * time.Second
)

// agentsDeferringTo lists the agent environments that defer to the Bolt environment slug.
func (r *environmentResource) agentsDeferringTo(ctx context.Context, ws, slug string) ([]string, error) {
	agents, err := r.client.ListEnvironments(ctx, ws, client.EnvironmentTypeAgent)
	if err != nil {
		return nil, err
	}
	var deferring []string
	for _, agent := range agents {
		if agent.DeferEnvironment != nil && agent.DeferEnvironment.Slug == slug {
			deferring = append(deferring, fmt.Sprintf("%q", agent.Slug))
		}
	}
	return deferring, nil
}

// ImportState takes the environment's slug, or `<workspace_uid>/<slug>` for a company token
// managing another workspace than the provider's.
func (r *environmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, slug, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, slug = "", req.ID
	}
	if slug == "" || (found && workspaceUID == "") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <slug> or <workspace_uid>/<slug>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

// fromAPI copies what the API returned into m, keeping m's configuration-only fields.
func (m *environmentResourceModel) fromAPI(env *client.Environment) {
	m.ID = types.StringValue(env.Slug)
	m.Slug = types.StringValue(env.Slug)
	m.Type = types.StringValue(env.Type)
	m.Name = types.StringValue(env.Name)
	m.Branch = stringPtrValue(env.Branch)
	m.DbtVersion = stringPtrValue(env.DbtVersion)
	m.IsDefault = types.BoolValue(boolValue(env.IsDefault))
	m.CreatedAt = stringPtrValue(env.CreatedAt)
	// Only agent environments defer.
	if env.Type == client.EnvironmentTypeAgent {
		m.DeferToEnvironment = linkSlug(env.DeferEnvironment)
		m.DeferToSchedule = linkSlug(env.DeferSchedule)
	} else {
		m.DeferToEnvironment = types.StringNull()
		m.DeferToSchedule = types.StringNull()
	}
}

// deferTarget plans one of the two defer attributes when the configuration leaves it out:
// null when the configuration sets the other one, else the current value, or, for a new
// agent environment, unknown, as Paradime sets it to the default Bolt environment.
type deferTarget struct {
	other string
}

func (m deferTarget) Description(context.Context) string {
	return "Keeps the current defer target unless the configuration sets the other one."
}

func (m deferTarget) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (m deferTarget) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	var other, envType types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(m.other), &other)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("type"), &envType)...)
	if resp.Diagnostics.HasError() {
		return
	}
	switch {
	case !other.IsNull():
		resp.PlanValue = types.StringNull()
	case !envType.IsUnknown() && envType.ValueString() != client.EnvironmentTypeAgent:
		resp.PlanValue = types.StringNull()
	case req.State.Raw.IsNull():
		// A new agent environment: Paradime picks the target.
		resp.PlanValue = types.StringUnknown()
	default:
		resp.PlanValue = req.StateValue
	}
}

func isSet(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func boolValue(b *bool) bool {
	return b != nil && *b
}
