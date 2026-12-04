package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*dinoAIAgentGraphResource)(nil)
	_ resource.ResourceWithConfigure      = (*dinoAIAgentGraphResource)(nil)
	_ resource.ResourceWithImportState    = (*dinoAIAgentGraphResource)(nil)
	_ resource.ResourceWithValidateConfig = (*dinoAIAgentGraphResource)(nil)
)

// NewDinoAIAgentGraphResource builds the paradime_dinoai_agent_graph resource.
func NewDinoAIAgentGraphResource() resource.Resource {
	return &dinoAIAgentGraphResource{}
}

type dinoAIAgentGraphResource struct {
	client *client.Client
}

type dinoAIAgentGraphModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Edges        types.Set    `tfsdk:"edges"`
}

type agentEdgeModel struct {
	From types.String `tfsdk:"from_slug"`
	To   types.String `tfsdk:"to_slug"`
}

var agentEdgeAttrTypes = map[string]attr.Type{"from_slug": types.StringType, "to_slug": types.StringType}

func (r *dinoAIAgentGraphResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dinoai_agent_graph"
}

func (r *dinoAIAgentGraphResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	slug := []validator.String{stringvalidator.LengthAtLeast(1)}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Which DinoAI agents of a workspace may delegate to which: every delegation of the workspace, " +
			"in one resource. Declare at most one per workspace. Creating it replaces the workspace's delegations; " +
			"destroying it removes them all. Needs the `dinoai:admin:read` and `dinoai:admin:write` capabilities.\n\n" +
			"Paradime refuses a delegation cycle, an agent delegating to itself, and an agent that doesn't exist: name " +
			"agents by the `slug` of `paradime_dinoai_agent` so Terraform creates them first. An agent with delegates gets " +
			"the `invoke_agent` tool: Paradime adds it to the agent's `tools` allowlist, or takes it out of its denylist.\n\n" +
			"Agents from `.dinoai/agents/` in the repository take their delegates from their YAML file's `agents_squad`, " +
			"which Paradime keeps: the provider refuses edges from them, and leaves theirs out of `edges`.",
		Attributes: map[string]schema.Attribute{
			"id":            singletonIDAttribute(),
			"workspace_uid": singletonWorkspaceAttribute("agent delegations"),
			"edges": schema.SetNestedAttribute{
				MarkdownDescription: "The delegations: the agent `from_slug` may invoke the agent `to_slug`. Empty for none.",
				Required:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"from_slug": schema.StringAttribute{
							MarkdownDescription: "The slug of the delegating agent.",
							Required:            true,
							Validators:          slug,
						},
						"to_slug": schema.StringAttribute{
							MarkdownDescription: "The slug of the agent it may invoke.",
							Required:            true,
							Validators:          slug,
						},
					},
				},
			},
		},
	}
}

func (r *dinoAIAgentGraphResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig refuses what Paradime would: an agent delegating to itself, and a cycle.
func (r *dinoAIAgentGraphResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var edges types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("edges"), &edges)...)
	if resp.Diagnostics.HasError() || edges.IsNull() || edges.IsUnknown() {
		return
	}
	var models []agentEdgeModel
	resp.Diagnostics.Append(edges.ElementsAs(ctx, &models, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	adjacency := map[string][]string{}
	for _, e := range models {
		if e.From.IsUnknown() || e.To.IsUnknown() {
			return
		}
		from, to := e.From.ValueString(), e.To.ValueString()
		if from == to {
			resp.Diagnostics.AddAttributeError(path.Root("edges"), "An agent can't delegate to itself",
				fmt.Sprintf("Agent %q delegates to itself: Paradime refuses it.", from))
			return
		}
		adjacency[from] = append(adjacency[from], to)
	}
	if cycle := findCycle(adjacency); cycle != nil {
		resp.Diagnostics.AddAttributeError(path.Root("edges"), "Delegation cycle",
			fmt.Sprintf("The delegations form a cycle, %s, which Paradime refuses.", strings.Join(cycle, " -> ")))
	}
}

// findCycle returns a cycle of adjacency, its first agent repeated at its end; nil when
// there is none.
func findCycle(adjacency map[string][]string) []string {
	const (
		unseen = iota
		open
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(node string) []string
	visit = func(node string) []string {
		state[node] = open
		stack = append(stack, node)
		next := append([]string(nil), adjacency[node]...)
		sort.Strings(next)
		for _, to := range next {
			switch state[to] {
			case open:
				for i, n := range stack {
					if n == to {
						return append(append([]string(nil), stack[i:]...), to)
					}
				}
			case unseen:
				if cycle := visit(to); cycle != nil {
					return cycle
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[node] = done
		return nil
	}
	nodes := make([]string, 0, len(adjacency))
	for node := range adjacency {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		if state[node] == unseen {
			if cycle := visit(node); cycle != nil {
				return cycle
			}
		}
	}
	return nil
}

func (r *dinoAIAgentGraphResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dinoAIAgentGraphModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, err := resolveWorkspace(ctx, r.client, plan.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the provider's workspace", err)
		return
	}
	plan.ID = types.StringValue(ws)
	resp.Diagnostics.Append(r.set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dinoAIAgentGraphResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dinoAIAgentGraphModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	agents, err := r.client.ListDinoAIAgents(ctx, state.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the DinoAI agents", err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, agents)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dinoAIAgentGraphResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan dinoAIAgentGraphModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes every delegation Terraform can set. Agents from code keep theirs.
func (r *dinoAIAgentGraphResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dinoAIAgentGraphModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.SetDinoAIAgentGraph(ctx, state.WorkspaceUID.ValueString(), nil)
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not remove the DinoAI agent delegations", err)
	}
}

// ImportState takes the workspace's uid.
func (r *dinoAIAgentGraphResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleton(ctx, r.client, req, resp)
}

// set sends m's edges, then reads the delegations back into m.
func (r *dinoAIAgentGraphResource) set(ctx context.Context, m *dinoAIAgentGraphModel) (diags diag.Diagnostics) {
	var models []agentEdgeModel
	diags.Append(m.Edges.ElementsAs(ctx, &models, false)...)
	if diags.HasError() {
		return diags
	}
	ws := m.WorkspaceUID.ValueString()
	agents, err := r.client.ListDinoAIAgents(ctx, ws)
	if err != nil {
		diags.AddError("Could not read the DinoAI agents", err.Error())
		return diags
	}
	fromCode := map[string]bool{}
	for _, a := range agents {
		if a.FromCode() {
			fromCode[a.Slug] = true
		}
	}
	edges := make([]client.DinoAIAgentEdge, 0, len(models))
	for _, e := range models {
		edge := client.DinoAIAgentEdge{From: e.From.ValueString(), To: e.To.ValueString()}
		if fromCode[edge.From] {
			diags.AddAttributeError(path.Root("edges"), "Agent from code",
				fmt.Sprintf("Agent %q comes from `.dinoai/agents/` in the repository: its delegates come from its YAML file's `agents_squad`, which Paradime keeps. Leave its edges out.", edge.From))
		}
		edges = append(edges, edge)
	}
	if diags.HasError() {
		return diags
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	if err := r.client.SetDinoAIAgentGraph(ctx, ws, edges); err != nil {
		diags.AddError("Could not set the DinoAI agent delegations", err.Error())
		return diags
	}
	if agents, err = r.client.ListDinoAIAgents(ctx, ws); err != nil {
		diags.AddError("Could not read the DinoAI agents", err.Error())
		return diags
	}
	diags.Append(m.fromAPI(ctx, agents)...)
	return diags
}

// fromAPI sets the edges of the agents Terraform can manage: not those from code.
func (m *dinoAIAgentGraphModel) fromAPI(ctx context.Context, agents []client.DinoAIAgent) diag.Diagnostics {
	edges := []agentEdgeModel{}
	for i := range agents {
		if agents[i].FromCode() {
			continue
		}
		for _, to := range agents[i].Squad() {
			edges = append(edges, agentEdgeModel{From: types.StringValue(agents[i].Slug), To: types.StringValue(to)})
		}
	}
	set, diags := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: agentEdgeAttrTypes}, edges)
	m.Edges = set
	return diags
}
