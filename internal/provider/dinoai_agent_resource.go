package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*dinoAIAgentResource)(nil)
	_ resource.ResourceWithConfigure   = (*dinoAIAgentResource)(nil)
	_ resource.ResourceWithImportState = (*dinoAIAgentResource)(nil)
)

var (
	// notBlank refuses a value with nothing but whitespace, as Paradime does.
	notBlank = regexp.MustCompile(`\S`)
	// httpsURL is a Slack bot icon Paradime takes: https with a host. Paradime trims the
	// URL; refuse whitespace so the stored URL equals the configured one.
	httpsURL = regexp.MustCompile(`^https://[^\s/?#]+[^\s]*$`)
)

// fromCodeHint explains why Terraform can't manage an agent from `.dinoai/agents/`.
const fromCodeHint = "It comes from `.dinoai/agents/` in the workspace's repository, by a sync from code, and Paradime " +
	"refuses to change or delete it through the API: a later sync would undo the change. Change its YAML file " +
	"instead, and leave it out of the Terraform configuration, or give this agent another slug."

// NewDinoAIAgentResource builds the paradime_dinoai_agent resource.
func NewDinoAIAgentResource() resource.Resource {
	return &dinoAIAgentResource{}
}

type dinoAIAgentResource struct {
	client *client.Client
}

type dinoAIAgentModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	Slug            types.String `tfsdk:"slug"`
	Name            types.String `tfsdk:"name"`
	Role            types.String `tfsdk:"role"`
	Goal            types.String `tfsdk:"goal"`
	Backstory       types.String `tfsdk:"backstory"`
	Version         types.Int64  `tfsdk:"version"`
	Model           types.String `tfsdk:"model"`
	ModelFamily     types.String `tfsdk:"model_family"`
	Fallback        types.String `tfsdk:"fallback"`
	Environment     types.String `tfsdk:"environment"`
	Tools           types.Object `tfsdk:"tools"`
	McpTools        types.Object `tfsdk:"mcp_tools"`
	Slack           types.Object `tfsdk:"slack"`
	MsTeams         types.Object `tfsdk:"ms_teams"`
	Jira            types.Object `tfsdk:"jira"`
	GitWrites       types.Object `tfsdk:"git_writes"`
	SlackBotName    types.String `tfsdk:"slack_bot_name"`
	SlackBotIconURL types.String `tfsdk:"slack_bot_icon_url"`
	CreatedAt       types.String `tfsdk:"created_at"`
}

type toolGateModel struct {
	Mode  types.String `tfsdk:"mode"`
	Names types.Set    `tfsdk:"names"`
}

type slackModel struct {
	Channel  types.String `tfsdk:"channel"`
	AnswerIn types.String `tfsdk:"answer_in"`
	Updates  types.String `tfsdk:"updates"`
}

type msTeamsModel struct {
	Team     types.String `tfsdk:"team"`
	Channel  types.String `tfsdk:"channel"`
	AnswerIn types.String `tfsdk:"answer_in"`
	Updates  types.String `tfsdk:"updates"`
}

type jiraModel struct {
	DefaultWatchers types.Set `tfsdk:"default_watchers"`
}

type gitWritesModel struct {
	Comment types.Bool `tfsdk:"comment"`
	Edit    types.Bool `tfsdk:"edit"`
	Approve types.Bool `tfsdk:"approve"`
	Merge   types.Bool `tfsdk:"merge"`
}

var (
	stringSetType     = types.SetType{ElemType: types.StringType}
	toolGateAttrTypes = map[string]attr.Type{"mode": types.StringType, "names": stringSetType}
	slackAttrTypes    = map[string]attr.Type{"channel": types.StringType, "answer_in": types.StringType, "updates": types.StringType}
	msTeamsAttrTypes  = map[string]attr.Type{
		"team": types.StringType, "channel": types.StringType, "answer_in": types.StringType, "updates": types.StringType,
	}
	jiraAttrTypes      = map[string]attr.Type{"default_watchers": stringSetType}
	gitWritesAttrTypes = map[string]attr.Type{
		"comment": types.BoolType, "edit": types.BoolType, "approve": types.BoolType, "merge": types.BoolType,
	}
)

const (
	answerInThread = "THREAD"
	updatesAll     = "ALL"
)

func (r *dinoAIAgentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dinoai_agent"
}

func toolGateSchema(what string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "Which " + what + " the agent may call. Left out, it may call all of them.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"mode": schema.StringAttribute{
				MarkdownDescription: "`ALLOWLIST`: only the tools in `names`. `DENYLIST`: every tool except those in `names`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf("ALLOWLIST", "DENYLIST")},
			},
			"names": schema.SetAttribute{
				MarkdownDescription: "The tool names. Defaults to none.",
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
		},
	}
}

// toolGate notes on the tools gate what Paradime does to it for delegation.
func toolGate(a schema.SingleNestedAttribute) schema.SingleNestedAttribute {
	a.MarkdownDescription += " An agent with delegates needs `invoke_agent`: Paradime adds it to the allowlist, or " +
		"takes it out of the denylist, and leaves it when the delegates go. The provider ignores that difference: list " +
		"`invoke_agent` only to allow or deny it yourself."
	return a
}

func postingAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"answer_in": schema.StringAttribute{
			MarkdownDescription: "`THREAD`, in a thread under the message that started the agent, or `CHANNEL`, in the channel itself. Paradime's default: `THREAD`.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(answerInThread),
			Validators:          []validator.String{stringvalidator.OneOf(answerInThread, "CHANNEL")},
		},
		"updates": schema.StringAttribute{
			MarkdownDescription: "`ALL`, progress updates and the final answer, or `FINAL`, the final answer only. Paradime's default: `ALL`.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(updatesAll),
			Validators:          []validator.String{stringvalidator.OneOf(updatesAll, "FINAL")},
		},
	}
}

func gitWriteAttribute(description string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: description + " Defaults to false.",
		Optional:            true,
		Computed:            true,
		Default:             booldefault.StaticBool(false),
	}
}

func (r *dinoAIAgentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	slack := postingAttributes()
	slack["channel"] = schema.StringAttribute{
		MarkdownDescription: "The Slack channel, by name or id.",
		Required:            true,
		Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
	}
	teams := postingAttributes()
	teams["team"] = schema.StringAttribute{
		MarkdownDescription: "The team, by name or id.",
		Required:            true,
		Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
	}
	teams["channel"] = schema.StringAttribute{
		MarkdownDescription: "The channel in the team, by name or id.",
		Required:            true,
		Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
	}
	nonBlank := []validator.String{stringvalidator.RegexMatches(notBlank, "must not be blank")}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A DinoAI agent definition in a Paradime workspace: who the agent is, the model and environment it " +
			"runs in, the tools it may call, and where it posts. Needs the `dinoai:admin:read` and `dinoai:admin:write` " +
			"capabilities, and `environments:read` to check `environment`.\n\n" +
			"Agents can also come from `.dinoai/agents/` in the workspace's repository, by a sync from code. Paradime refuses " +
			"to change or delete those through the API, so this resource refuses to create, import or manage one: change its " +
			"YAML file instead. A sync from code replaces an agent with the same slug, even one Terraform manages; Terraform " +
			"then removes it from the state with a warning.\n\n" +
			"Set which agents delegate to which with `paradime_dinoai_agent_graph`. Paradime refuses to delete an agent another " +
			"agent delegates to. To remove an agent and the delegations to it in one apply, give the agent " +
			"`lifecycle { create_before_destroy = true }`: Terraform then updates the graph before it deletes the agent.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The agent's slug.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the agent belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the agent.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The agent's slug: how other agents, Bolt schedules and the API name it, unique among the " +
					"workspace's agents. Lowercase letters and digits in groups joined by single hyphens, at most 80 characters; " +
					"Paradime refuses the slugs of its built-in agents. Left out, Paradime makes one from the name. Changing it " +
					"replaces the agent.",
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
			"name": schema.StringAttribute{
				MarkdownDescription: "The agent's display name.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(trimmedName, "must not be blank, or start or end with whitespace")},
			},
			"role": schema.StringAttribute{
				MarkdownDescription: "Who the agent is.",
				Required:            true,
				Validators:          nonBlank,
			},
			"goal": schema.StringAttribute{
				MarkdownDescription: "What the agent works towards.",
				Required:            true,
				Validators:          nonBlank,
			},
			"backstory": schema.StringAttribute{
				MarkdownDescription: "The context the agent works with.",
				Required:            true,
				Validators:          nonBlank,
			},
			"version": schema.Int64Attribute{
				MarkdownDescription: "The definition format version. Paradime's default: 1.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(1),
			},
			"model": schema.StringAttribute{
				MarkdownDescription: "The model tier: `HAIKU`, the fastest; `SONNET`, balanced; or `OPUS`, the most capable. Left out, Paradime's default.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("HAIKU", "SONNET", "OPUS")},
			},
			"model_family": schema.StringAttribute{
				MarkdownDescription: "The model family, such as `anthropic`. Paradime refuses a family the company can't use, and lists those it can. Left out, the workspace's default.",
				Optional:            true,
				Validators:          nonBlank,
			},
			"fallback": schema.StringAttribute{
				MarkdownDescription: "`NONE`: only the model family's own models answer, and no fallback model answers when one fails. Left out, another model may answer.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("NONE")},
			},
			"environment": schema.StringAttribute{
				MarkdownDescription: "The slug of the agent environment (`paradime_environment` of type `AGENT`) the agent runs in. " +
					"Left out, it runs in the workspace's default agent environment. Paradime saves any slug but reads back none for " +
					"one that names no agent environment, so the provider refuses such a slug.",
				Optional:   true,
				Validators: nonBlank,
			},
			"tools":     toolGate(toolGateSchema("Paradime tools")),
			"mcp_tools": toolGateSchema("MCP server tools"),
			"slack": schema.SingleNestedAttribute{
				MarkdownDescription: "Where the agent posts in Slack.",
				Optional:            true,
				Attributes:          slack,
			},
			"ms_teams": schema.SingleNestedAttribute{
				MarkdownDescription: "Where the agent posts in Microsoft Teams.",
				Optional:            true,
				Attributes:          teams,
			},
			"jira": schema.SingleNestedAttribute{
				MarkdownDescription: "How the agent files Jira issues.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"default_watchers": schema.SetAttribute{
						MarkdownDescription: "The people added as watchers to every issue the agent files.",
						ElementType:         types.StringType,
						Required:            true,
						Validators: []validator.Set{setvalidator.ValueStringsAre(stringvalidator.RegexMatches(trimmedName,
							"must not be blank, or start or end with whitespace"))},
					},
				},
			},
			"git_writes": schema.SingleNestedAttribute{
				MarkdownDescription: "What the agent may do to pull requests. Left out, it may comment and push changes, but not " +
					"approve or merge. Set, each write left out is refused.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"comment": gitWriteAttribute("Whether it may comment."),
					"edit":    gitWriteAttribute("Whether it may push changes."),
					"approve": gitWriteAttribute("Whether it may approve."),
					"merge":   gitWriteAttribute("Whether it may merge."),
				},
			},
			"slack_bot_name": schema.StringAttribute{
				MarkdownDescription: "The name the agent's Slack messages show.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(trimmedName, "must not be blank, or start or end with whitespace")},
			},
			"slack_bot_icon_url": schema.StringAttribute{
				MarkdownDescription: "The https URL of the icon the agent's Slack messages show.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(httpsURL, "must be an https:// URL")},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the agent was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *dinoAIAgentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *dinoAIAgentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dinoAIAgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()

	// Paradime returns an agent that holds the slug with the same settings in place of
	// creating one: refuse to take one over, which a destroy would then delete.
	if isSet(plan.Slug) {
		slug := plan.Slug.ValueString()
		existing, err := r.client.GetDinoAIAgent(ctx, ws, slug)
		if err != nil {
			apiError(&resp.Diagnostics, "Could not read the DinoAI agents", err)
			return
		}
		if existing != nil {
			if existing.FromCode() {
				resp.Diagnostics.AddAttributeError(path.Root("slug"), "DinoAI agent comes from code",
					fmt.Sprintf("An agent with the slug %q already exists. %s", slug, fromCodeHint))
				return
			}
			resp.Diagnostics.AddAttributeError(path.Root("slug"), "DinoAI agent already exists",
				fmt.Sprintf("An agent with the slug %q already exists. Import it to manage it: `terraform import <address> %s`, or an `import` block.", slug, importIDOf(ws, slug)))
			return
		}
	}
	if !r.checkEnvironment(ctx, ws, plan.Environment, &resp.Diagnostics) {
		return
	}
	input, diags := plan.input(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	agent, err := r.client.CreateDinoAIAgent(ctx, ws, input)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) && isSet(plan.Slug) {
			err = fmt.Errorf("%w\n\nAn agent with the slug %q was created meanwhile. To manage it, import it: `terraform import <address> %s`", err, plan.Slug.ValueString(), importIDOf(ws, plan.Slug.ValueString()))
		}
		apiError(&resp.Diagnostics, "Could not create the DinoAI agent", err)
		return
	}
	state := plan
	resp.Diagnostics.Append(state.fromAPI(ctx, agent, &plan)...)
	keepSentEnvironment(&state, agent, plan.Environment)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dinoAIAgentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dinoAIAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, slug := state.WorkspaceUID.ValueString(), state.Slug.ValueString()
	agent, err := r.client.GetDinoAIAgent(ctx, ws, slug)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the DinoAI agent", err)
		return
	}
	if agent == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	if agent.FromCode() {
		// Right after an import, the state holds only the slug.
		if state.Name.IsNull() {
			resp.Diagnostics.AddError("Can't import a DinoAI agent from code", fmt.Sprintf("Agent %q can't be managed with Terraform. %s", slug, fromCodeHint))
			return
		}
		resp.Diagnostics.AddWarning("DinoAI agent now comes from code",
			fmt.Sprintf("A sync from code replaced agent %q with the one in %s, and Paradime refuses to change or delete it through the API. "+
				"It was removed from the Terraform state and stays in Paradime. Remove it from the configuration, or change its YAML file.", slug, stringOr(agent.GitPath, "`.dinoai/agents/`")))
		resp.State.RemoveResource(ctx)
		return
	}
	prior := state
	resp.Diagnostics.Append(state.fromAPI(ctx, agent, &prior)...)
	if agent.Environment == nil && isSet(prior.Environment) && r.environmentUnreadable(ctx, ws, prior.Environment.ValueString()) {
		state.Environment = prior.Environment
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dinoAIAgentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dinoAIAgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	if !plan.Environment.Equal(state.Environment) && !r.checkEnvironment(ctx, ws, plan.Environment, &resp.Diagnostics) {
		return
	}
	input, diags := plan.input(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	input.Slug = &slug
	// The update replaces every field: one left out is cleared.
	agent, err := r.client.UpdateDinoAIAgent(ctx, ws, input)
	if err != nil {
		if client.HasCode(err, client.CodeConflict) {
			err = fmt.Errorf("%w\n\n%s", err, fromCodeHint)
		}
		apiError(&resp.Diagnostics, "Could not update the DinoAI agent", err)
		return
	}
	updated := plan
	resp.Diagnostics.Append(updated.fromAPI(ctx, agent, &plan)...)
	keepSentEnvironment(&updated, agent, plan.Environment)
	resp.Diagnostics.Append(resp.State.Set(ctx, &updated)...)
}

func (r *dinoAIAgentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dinoAIAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteDinoAIAgent(ctx, state.WorkspaceUID.ValueString(), state.Slug.ValueString())
	if err != nil && !client.IsNotFound(err) {
		if client.HasCode(err, client.CodeConflict) && strings.Contains(err.Error(), "delegate") {
			err = fmt.Errorf("%w\n\nIf this apply removes the delegations to it from `paradime_dinoai_agent_graph`, Terraform deletes "+
				"the agent first: add `lifecycle { create_before_destroy = true }` to the agent so Terraform updates the graph "+
				"first, or apply in two steps", err)
		}
		apiError(&resp.Diagnostics, "Could not delete the DinoAI agent", err)
	}
}

// ImportState takes the agent's slug, or `<workspace_uid>/<slug>` for a company token
// managing another workspace than the provider's.
func (r *dinoAIAgentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceUID, slug, found := strings.Cut(req.ID, "/")
	if !found {
		workspaceUID, slug = "", req.ID
	}
	if slug == "" || (found && workspaceUID == "") || strings.Contains(slug, "/") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <slug> or <workspace_uid>/<slug>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), slug)...)
	if workspaceUID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), workspaceUID)...)
	}
}

func importIDOf(ws, slug string) string {
	if ws == "" {
		return slug
	}
	return ws + "/" + slug
}

func stringOr(s *string, fallback string) string {
	if s == nil || *s == "" {
		return fallback
	}
	return "`" + *s + "`"
}

// checkEnvironment checks that slug, when set, names an agent environment of the
// workspace: Paradime saves any slug, but reads back no environment for one that names
// none, which would leave a change in every plan. A key that can't read environments
// skips the check.
func (r *dinoAIAgentResource) checkEnvironment(ctx context.Context, ws string, slug types.String, diags *diag.Diagnostics) bool {
	if !isSet(slug) {
		return true
	}
	environments, err := r.client.ListEnvironments(ctx, ws, "")
	if client.HasCode(err, client.CodeMissingCapability) {
		return true
	}
	if err != nil {
		diags.AddError("Could not read the workspace's environments", err.Error())
		return false
	}
	for _, env := range environments {
		if env.Slug != slug.ValueString() {
			continue
		}
		if env.Type == client.EnvironmentTypeAgent {
			return true
		}
		diags.AddAttributeError(path.Root("environment"), "Not an agent environment",
			fmt.Sprintf("%q is a Bolt environment. Agents run in agent environments: a `paradime_environment` of type AGENT.", slug.ValueString()))
		return false
	}
	diags.AddAttributeError(path.Root("environment"), "No such agent environment",
		fmt.Sprintf("The workspace has no agent environment %q. Create it with a `paradime_environment` of type AGENT, and give its `slug` here.", slug.ValueString()))
	return false
}

// keepSentEnvironment keeps the environment slug just saved when Paradime reads back
// none: the key can't read environments, as checkEnvironment found the slug otherwise.
func keepSentEnvironment(m *dinoAIAgentModel, a *client.DinoAIAgent, sent types.String) {
	if a.Environment == nil {
		m.Environment = sent
	}
}

// environmentUnreadable reports whether the agent environment slug can't be read with the
// provider's key, so a null environment read from Paradime says nothing about it.
func (r *dinoAIAgentResource) environmentUnreadable(ctx context.Context, ws, slug string) bool {
	_, err := r.client.GetEnvironment(ctx, ws, slug, client.EnvironmentTypeAgent)
	return client.HasCode(err, client.CodeMissingCapability)
}

// input builds the agent's definition from the plan. The slug is set only when known.
func (m *dinoAIAgentModel) input(ctx context.Context) (client.DinoAIAgentInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	spec := client.DinoAIAgentSpec{
		Role:        m.Role.ValueString(),
		Goal:        m.Goal.ValueString(),
		Backstory:   m.Backstory.ValueString(),
		Model:       optionalString(m.Model),
		ModelFamily: optionalString(m.ModelFamily),
		Fallback:    optionalString(m.Fallback),
		Environment: optionalString(m.Environment),
	}
	if !m.Version.IsNull() && !m.Version.IsUnknown() {
		version := m.Version.ValueInt64()
		spec.Version = &version
	}
	spec.Tools = toolGateInput(ctx, m.Tools, &diags)
	spec.McpTools = toolGateInput(ctx, m.McpTools, &diags)
	if isObjectSet(m.Slack) {
		var s slackModel
		diags.Append(m.Slack.As(ctx, &s, basetypes.ObjectAsOptions{})...)
		spec.Slack = &client.DinoAISlack{Channel: s.Channel.ValueString(), AnswerIn: s.AnswerIn.ValueString(), Updates: s.Updates.ValueString()}
	}
	if isObjectSet(m.MsTeams) {
		var t msTeamsModel
		diags.Append(m.MsTeams.As(ctx, &t, basetypes.ObjectAsOptions{})...)
		spec.MsTeams = &client.DinoAIMsTeams{Team: t.Team.ValueString(), Channel: t.Channel.ValueString(), AnswerIn: t.AnswerIn.ValueString(), Updates: t.Updates.ValueString()}
	}
	if isObjectSet(m.Jira) {
		var j jiraModel
		diags.Append(m.Jira.As(ctx, &j, basetypes.ObjectAsOptions{})...)
		watchers := []string{}
		diags.Append(j.DefaultWatchers.ElementsAs(ctx, &watchers, false)...)
		spec.Jira = &client.DinoAIJira{DefaultWatchers: watchers}
	}
	if isObjectSet(m.GitWrites) {
		var g gitWritesModel
		diags.Append(m.GitWrites.As(ctx, &g, basetypes.ObjectAsOptions{})...)
		spec.GitWrites = &client.DinoAIGitWrites{
			Comment: boolPtr(g.Comment), Edit: boolPtr(g.Edit), Approve: boolPtr(g.Approve), Merge: boolPtr(g.Merge),
		}
	}
	return client.DinoAIAgentInput{
		Slug:            optionalString(m.Slug),
		Name:            m.Name.ValueString(),
		Spec:            spec,
		SlackBotName:    optionalString(m.SlackBotName),
		SlackBotIconURL: optionalString(m.SlackBotIconURL),
	}, diags
}

func toolGateInput(ctx context.Context, obj types.Object, diags *diag.Diagnostics) *client.DinoAIToolGate {
	if !isObjectSet(obj) {
		return nil
	}
	var g toolGateModel
	diags.Append(obj.As(ctx, &g, basetypes.ObjectAsOptions{})...)
	names := []string{}
	if !g.Names.IsNull() && !g.Names.IsUnknown() {
		diags.Append(g.Names.ElementsAs(ctx, &names, false)...)
	}
	return &client.DinoAIToolGate{Mode: g.Mode.ValueString(), Names: names}
}

// fromAPI copies what the API returned into m. prior is the plan or state it replaces: the
// provider keeps its choice of listing `invoke_agent` in `tools`, which Paradime adds and
// removes with the agent's delegates.
func (m *dinoAIAgentModel) fromAPI(ctx context.Context, a *client.DinoAIAgent, prior *dinoAIAgentModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(a.Slug)
	m.Slug = types.StringValue(a.Slug)
	m.Name = types.StringValue(a.Name)
	m.Role = stringPtrValue(a.Role)
	m.Goal = stringPtrValue(a.Goal)
	m.Backstory = stringPtrValue(a.Backstory)
	if a.Version != nil {
		m.Version = types.Int64Value(*a.Version)
	} else {
		m.Version = types.Int64Null()
	}
	m.Model = stringPtrValue(a.Model)
	m.ModelFamily = stringPtrValue(a.ModelFamily)
	m.Fallback = stringPtrValue(a.Fallback)
	m.Environment = linkSlug(a.Environment)
	m.SlackBotName = stringPtrValue(a.SlackBotName)
	m.SlackBotIconURL = stringPtrValue(a.SlackBotIconURL)
	m.CreatedAt = stringPtrValue(a.CreatedAt)

	var priorTools types.Object
	if prior != nil {
		priorTools = prior.Tools
	}
	m.Tools = toolGateValue(ctx, a.Tools, priorTools, &diags)
	m.McpTools = toolGateValue(ctx, a.McpTools, types.ObjectNull(toolGateAttrTypes), &diags)

	m.Slack = types.ObjectNull(slackAttrTypes)
	if a.Slack != nil {
		obj, d := types.ObjectValueFrom(ctx, slackAttrTypes, slackModel{
			Channel: types.StringValue(a.Slack.Channel), AnswerIn: types.StringValue(a.Slack.AnswerIn), Updates: types.StringValue(a.Slack.Updates),
		})
		diags.Append(d...)
		m.Slack = obj
	}
	m.MsTeams = types.ObjectNull(msTeamsAttrTypes)
	if a.MsTeams != nil {
		obj, d := types.ObjectValueFrom(ctx, msTeamsAttrTypes, msTeamsModel{
			Team: types.StringValue(a.MsTeams.Team), Channel: types.StringValue(a.MsTeams.Channel),
			AnswerIn: types.StringValue(a.MsTeams.AnswerIn), Updates: types.StringValue(a.MsTeams.Updates),
		})
		diags.Append(d...)
		m.MsTeams = obj
	}
	m.Jira = types.ObjectNull(jiraAttrTypes)
	if a.Jira != nil {
		watchers, d := types.SetValueFrom(ctx, types.StringType, nonNil(a.Jira.DefaultWatchers))
		diags.Append(d...)
		obj, d := types.ObjectValueFrom(ctx, jiraAttrTypes, jiraModel{DefaultWatchers: watchers})
		diags.Append(d...)
		m.Jira = obj
	}
	m.GitWrites = types.ObjectNull(gitWritesAttrTypes)
	if a.GitWrites != nil {
		obj, d := types.ObjectValueFrom(ctx, gitWritesAttrTypes, gitWritesModel{
			Comment: types.BoolValue(boolValue(a.GitWrites.Comment)), Edit: types.BoolValue(boolValue(a.GitWrites.Edit)),
			Approve: types.BoolValue(boolValue(a.GitWrites.Approve)), Merge: types.BoolValue(boolValue(a.GitWrites.Merge)),
		})
		diags.Append(d...)
		m.GitWrites = obj
	}
	return diags
}

// toolGateValue renders a tool gate. With a prior gate, `invoke_agent` is listed only when
// the prior one lists it: Paradime adds it to the allowlist, and takes it out of the
// denylist, of an agent with delegates, and leaves it when the delegates go.
func toolGateValue(ctx context.Context, gate *client.DinoAIToolGate, prior types.Object, diags *diag.Diagnostics) types.Object {
	if gate == nil {
		return types.ObjectNull(toolGateAttrTypes)
	}
	names := nonNil(gate.Names)
	if isObjectSet(prior) {
		var p toolGateModel
		diags.Append(prior.As(ctx, &p, basetypes.ObjectAsOptions{})...)
		var priorNames []string
		if !p.Names.IsNull() && !p.Names.IsUnknown() {
			diags.Append(p.Names.ElementsAs(ctx, &priorNames, false)...)
		}
		kept := make([]string, 0, len(names)+1)
		for _, name := range names {
			if name != client.DinoAIInvokeAgentTool {
				kept = append(kept, name)
			}
		}
		for _, name := range priorNames {
			if name == client.DinoAIInvokeAgentTool {
				kept = append(kept, name)
			}
		}
		names = kept
	}
	set, d := types.SetValueFrom(ctx, types.StringType, names)
	diags.Append(d...)
	obj, d := types.ObjectValueFrom(ctx, toolGateAttrTypes, toolGateModel{Mode: types.StringValue(gate.Mode), Names: set})
	diags.Append(d...)
	return obj
}

func isObjectSet(o types.Object) bool {
	return !o.IsNull() && !o.IsUnknown()
}

func boolPtr(b types.Bool) *bool {
	if b.IsNull() || b.IsUnknown() {
		return nil
	}
	v := b.ValueBool()
	return &v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
