package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*consumptionBudgetResource)(nil)
	_ resource.ResourceWithConfigure      = (*consumptionBudgetResource)(nil)
	_ resource.ResourceWithImportState    = (*consumptionBudgetResource)(nil)
	_ resource.ResourceWithValidateConfig = (*consumptionBudgetResource)(nil)
)

var budgetScopes = []string{
	client.BudgetScopePlatform, client.BudgetScopeWorkspace, client.BudgetScopeUser,
	client.BudgetScopeAllAgents, client.BudgetScopeAgent,
}

// noSurroundingSpace refuses values Paradime would save trimmed.
var noSurroundingSpace = regexp.MustCompile(`^\S(?:.*\S)?$`)

// NewConsumptionBudgetResource builds the paradime_consumption_budget resource.
func NewConsumptionBudgetResource() resource.Resource {
	return &consumptionBudgetResource{}
}

type consumptionBudgetResource struct {
	client *client.Client
}

type consumptionBudgetModel struct {
	ID               types.String `tfsdk:"id"`
	WorkspaceUID     types.String `tfsdk:"workspace_uid"`
	Scope            types.String `tfsdk:"scope"`
	UserUID          types.String `tfsdk:"user_uid"`
	AgentSlug        types.String `tfsdk:"agent_slug"`
	Unit             types.String `tfsdk:"unit"`
	MonthlyAllowance types.Int64  `tfsdk:"monthly_allowance"`
	UpdatedAt        types.String `tfsdk:"updated_at"`
}

func (r *consumptionBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_consumption_budget"
}

func (r *consumptionBudgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A monthly cap on DinoAI consumption. A person's use counts against their `USER` budget, then their " +
			"workspace's and the company's; an agent's against its `AGENT` budget, then `ALL_AGENTS`, the workspace's and " +
			"the company's. Use stops when any budget on its path runs out, on companies where DinoAI budgets are turned " +
			"on. A target with no budget is unlimited: destroying the resource deletes the budget.\n\n" +
			"`PLATFORM` needs a company token granted every workspace of the company, and `WORKSPACE` a company token " +
			"granted that workspace: Paradime refuses others with `MISSING_CAPABILITY`. The other scopes act on the " +
			"workspace in `workspace_uid`, or the provider's.\n\n" +
			"Creating the resource is refused when the target already has a budget: import it to manage it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<scope>`, `AGENT/<agent_slug>` or `USER/<user_uid>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace: the one capped, for `WORKSPACE`; the one the user or agents belong to, for `USER`, `ALL_AGENTS` and `AGENT`. " +
					"Not used for `PLATFORM`. Defaults to the provider's `workspace_uid`. Changing it replaces the budget.",
				Optional:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"scope": schema.StringAttribute{
				MarkdownDescription: "What the budget caps: `PLATFORM`, the whole company, every workspace together; `WORKSPACE`, one workspace; " +
					"`USER`, one person's own use in one workspace; `ALL_AGENTS`, every DinoAI agent of one workspace together; " +
					"or `AGENT`, one DinoAI agent of one workspace. Changing it replaces the budget.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(budgetScopes...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"user_uid": schema.StringAttribute{
				MarkdownDescription: "`USER` only: the uid of a person who is or was a member of the workspace. Paradime refuses anyone else with `NOT_FOUND`. Changing it replaces the budget.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"agent_slug": schema.StringAttribute{
				MarkdownDescription: "`AGENT` only: the slug runs name the agent by. The agent need not be defined yet. Lowercase letters, digits and single hyphens, " +
					"at most 80 characters, unless an agent of the workspace already has the slug. Changing it replaces the budget.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(noSurroundingSpace, "must not start or end with a space"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"unit": schema.StringAttribute{
				MarkdownDescription: "What the budget counts: `DINOAI_CREDITS`, the default and only unit. Changing it replaces the budget.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(client.BudgetUnitDinoAICredits),
				Validators:          []validator.String{stringvalidator.OneOf(client.BudgetUnitDinoAICredits)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"monthly_allowance": schema.Int64Attribute{
				MarkdownDescription: "How many units the target may spend in a month, 0 or more. 0 stops all spend.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the budget was last set.",
				Computed:            true,
			},
		},
	}
}

func (r *consumptionBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *consumptionBudgetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config consumptionBudgetModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Scope.IsUnknown() {
		return
	}
	scope := config.Scope.ValueString()
	for name, rule := range map[string]struct {
		value types.String
		scope string
	}{
		"user_uid":   {config.UserUID, client.BudgetScopeUser},
		"agent_slug": {config.AgentSlug, client.BudgetScopeAgent},
	} {
		switch {
		case scope == rule.scope && rule.value.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(name), "Missing attribute", fmt.Sprintf("A %s budget needs `%s`.", scope, name))
		case scope != rule.scope && !rule.value.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(name), "Not used by "+scope, fmt.Sprintf("Only a %s budget has `%s`: leave it out.", rule.scope, name))
		}
	}
	if scope == client.BudgetScopePlatform && !config.WorkspaceUID.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("workspace_uid"), "Not used by PLATFORM", "A PLATFORM budget caps the whole company: leave `workspace_uid` out.")
	}
}

// target returns what m caps; an error when a WORKSPACE budget names no workspace.
func (r *consumptionBudgetResource) target(m *consumptionBudgetModel) (client.BudgetTarget, error) {
	target := client.BudgetTarget{
		Scope:        m.Scope.ValueString(),
		WorkspaceUID: m.WorkspaceUID.ValueString(),
		UserUID:      m.UserUID.ValueString(),
		AgentSlug:    m.AgentSlug.ValueString(),
	}
	switch target.Scope {
	case client.BudgetScopePlatform:
		target.WorkspaceUID = ""
	case client.BudgetScopeWorkspace:
		target.WorkspaceUID = r.client.Workspace(target.WorkspaceUID)
		if target.WorkspaceUID == "" {
			return target, fmt.Errorf("a WORKSPACE budget names its workspace: set `workspace_uid`, or the provider's")
		}
	}
	return target, nil
}

func (m *consumptionBudgetModel) importID() string {
	switch m.Scope.ValueString() {
	case client.BudgetScopeUser:
		return client.BudgetScopeUser + "/" + m.UserUID.ValueString()
	case client.BudgetScopeAgent:
		return client.BudgetScopeAgent + "/" + m.AgentSlug.ValueString()
	}
	return m.Scope.ValueString()
}

func (m *consumptionBudgetModel) fromAPI(b *client.ConsumptionBudget) {
	m.ID = types.StringValue(m.importID())
	m.Unit = types.StringValue(b.Unit)
	if b.MonthlyAllowance != nil {
		m.MonthlyAllowance = types.Int64Value(*b.MonthlyAllowance)
	}
	m.UpdatedAt = stringPtrValue(b.UpdatedAt)
}

func (r *consumptionBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan consumptionBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	target, err := r.target(&plan)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("workspace_uid"), "Missing workspace", err.Error())
		return
	}
	unit := plan.Unit.ValueString()

	// setConsumptionBudget replaces an existing budget: refuse to take one over, which a
	// destroy would then delete.
	existing, err := r.client.GetConsumptionBudget(ctx, unit, target)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the consumption budget", err)
		return
	}
	if existing != nil {
		id := plan.importID()
		if ws := plan.WorkspaceUID.ValueString(); ws != "" {
			id = ws + "/" + id
		}
		resp.Diagnostics.AddError("Budget already exists",
			fmt.Sprintf("The target %s already has a monthly budget. Import it to manage it: `terraform import <address> %s`, or an `import` block.", plan.importID(), id))
		return
	}

	budget, err := r.client.SetConsumptionBudget(ctx, unit, target, plan.MonthlyAllowance.ValueInt64())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not set the consumption budget", err)
		return
	}
	plan.fromAPI(budget)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *consumptionBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state consumptionBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	target, err := r.target(&state)
	if err != nil {
		resp.Diagnostics.AddError("Missing workspace", err.Error())
		return
	}
	budget, err := r.client.GetConsumptionBudget(ctx, state.Unit.ValueString(), target)
	if workspaceGone(ctx, r.client, target.WorkspaceUID, err) || (err == nil && budget == nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the consumption budget", err)
		return
	}
	state.fromAPI(budget)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *consumptionBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan consumptionBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	target, err := r.target(&plan)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("workspace_uid"), "Missing workspace", err.Error())
		return
	}
	budget, err := r.client.SetConsumptionBudget(ctx, plan.Unit.ValueString(), target, plan.MonthlyAllowance.ValueInt64())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not set the consumption budget", err)
		return
	}
	plan.fromAPI(budget)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *consumptionBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state consumptionBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	target, err := r.target(&state)
	if err != nil {
		resp.Diagnostics.AddError("Missing workspace", err.Error())
		return
	}
	err = r.client.DeleteConsumptionBudget(ctx, state.Unit.ValueString(), target)
	if err != nil && !workspaceGone(ctx, r.client, target.WorkspaceUID, err) {
		apiError(&resp.Diagnostics, "Could not delete the consumption budget", err)
	}
}

// ImportState takes `PLATFORM`, or `[<workspace_uid>/]<scope>` for `WORKSPACE` and
// `ALL_AGENTS`, `[<workspace_uid>/]AGENT/<agent_slug>` or `[<workspace_uid>/]USER/<user_uid>`.
func (r *consumptionBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	ws := ""
	if len(parts) > 1 && !isBudgetScope(parts[0]) {
		ws, parts = parts[0], parts[1:]
	}
	set := map[string]string{}
	switch {
	case len(parts) == 1 && parts[0] == client.BudgetScopePlatform && ws == "":
	case len(parts) == 1 && (parts[0] == client.BudgetScopeWorkspace || parts[0] == client.BudgetScopeAllAgents):
	case len(parts) == 2 && parts[0] == client.BudgetScopeAgent && parts[1] != "":
		set["agent_slug"] = parts[1]
	case len(parts) == 2 && parts[0] == client.BudgetScopeUser && parts[1] != "":
		set["user_uid"] = parts[1]
	default:
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf(
			"Expected PLATFORM, [<workspace_uid>/]WORKSPACE, [<workspace_uid>/]ALL_AGENTS, [<workspace_uid>/]AGENT/<agent_slug> or [<workspace_uid>/]USER/<user_uid>; got %q.", req.ID))
		return
	}
	set["scope"] = parts[0]
	set["unit"] = client.BudgetUnitDinoAICredits
	if ws != "" {
		set["workspace_uid"] = ws
	}
	for name, value := range set {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
	}
}

func isBudgetScope(s string) bool {
	for _, scope := range budgetScopes {
		if s == scope {
			return true
		}
	}
	return false
}
