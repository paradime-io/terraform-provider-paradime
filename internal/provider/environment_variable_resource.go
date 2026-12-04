package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*environmentVariableResource)(nil)
	_ resource.ResourceWithConfigure   = (*environmentVariableResource)(nil)
	_ resource.ResourceWithImportState = (*environmentVariableResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*environmentVariableResource)(nil)
)

// NewEnvironmentVariableResource builds the paradime_environment_variable resource.
func NewEnvironmentVariableResource() resource.Resource {
	return &environmentVariableResource{}
}

type environmentVariableResource struct {
	client *client.Client
}

type environmentVariableModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	EnvironmentSlug types.String `tfsdk:"environment_slug"`
	Name            types.String `tfsdk:"name"`
	Value           types.String `tfsdk:"value"`
}

// variableID is `WORKSPACE/<name>`, or `ENVIRONMENT/<environment_slug>/<name>`.
func variableID(environmentSlug, name string) string {
	if environmentSlug == "" {
		return client.VariableScopeWorkspace + "/" + name
	}
	return client.VariableScopeEnvironment + "/" + environmentSlug + "/" + name
}

func (r *environmentVariableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment_variable"
}

func (r *environmentVariableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One environment variable of a Paradime workspace, or of one of its Bolt or agent environments.\n\n" +
			"A workspace's variables reach every environment, Bolt schedule, agent and editor of the workspace; an " +
			"environment's variables override the workspace's of the same name. Changing a workspace's or a Bolt " +
			"environment's variables redeploys the workspace's Bolt schedules; changing the workspace's also rewrites " +
			"its editors' settings.\n\n" +
			"Values are write-only in Paradime: Terraform keeps the value you set, in the state, and can't see a value " +
			"changed outside Terraform. It sees a variable deleted outside Terraform, and creates it again. A value can " +
			"be an external-secret reference, such as an AWS Secrets Manager ARN: Paradime resolves it when Bolt runs " +
			"(see `paradime_external_secrets_provider`).\n\n" +
			"Terraform refuses to create a variable that already exists in Paradime: import it to manage it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`WORKSPACE/<name>`, or `ENVIRONMENT/<environment_slug>/<name>` for an environment's variable.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the variable belongs to, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the variable.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"environment_slug": schema.StringAttribute{
				MarkdownDescription: "The slug of the Bolt or agent environment the variable belongs to. Left out, the variable is the workspace's. Changing it replaces the variable.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The variable's name: a letter or `_`, then letters, digits and `_`. Case-sensitive. " +
					"Changing it renames the variable in place, keeping its value; Paradime refuses a name another variable of the scope has.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(regexp.MustCompile(client.VariableNamePattern),
						"must start with a letter or `_`, then use letters, digits and `_`"),
				},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "The variable's value. It can't be empty or contain a NUL character. Write-only in Paradime.",
				Required:            true,
				Sensitive:           true,
				Validators:          []validator.String{variableValue{}},
			},
		},
	}
}

func (r *environmentVariableResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the id from the name, which can change in place.
func (r *environmentVariableResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan environmentVariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := types.StringUnknown()
	if !plan.Name.IsUnknown() && !plan.EnvironmentSlug.IsUnknown() {
		id = types.StringValue(variableID(plan.EnvironmentSlug.ValueString(), plan.Name.ValueString()))
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), id)...)
}

func (r *environmentVariableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan environmentVariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, env, name := plan.WorkspaceUID.ValueString(), plan.EnvironmentSlug.ValueString(), plan.Name.ValueString()

	// Setting a variable that exists overwrites it, and a destroy would then delete it:
	// refuse to take it over.
	existing, err := r.client.ListEnvironmentVariables(ctx, ws, env)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the environment variables", err)
		return
	}
	for _, v := range existing {
		if v.Name == name {
			id := variableID(env, name)
			if ws != "" {
				id = ws + "/" + id
			}
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Environment variable already exists",
				fmt.Sprintf("Paradime already has a variable %q here. Import it to manage it: `terraform import <address> %s`, or an `import` block.", name, id))
			return
		}
	}

	if err := r.set(ctx, ws, env, name, plan.Value.ValueString()); err != nil {
		apiError(&resp.Diagnostics, "Could not set the environment variable", err)
		return
	}
	plan.ID = types.StringValue(variableID(env, name))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentVariableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state environmentVariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	variables, err := r.client.ListEnvironmentVariables(ctx, state.WorkspaceUID.ValueString(), state.EnvironmentSlug.ValueString())
	if client.IsNotFound(err) {
		// The environment is gone, and its variables with it.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the environment variables", err)
		return
	}
	for _, v := range variables {
		if v.Name == state.Name.ValueString() {
			state.ID = types.StringValue(variableID(state.EnvironmentSlug.ValueString(), v.Name))
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *environmentVariableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state environmentVariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, env, name := plan.WorkspaceUID.ValueString(), plan.EnvironmentSlug.ValueString(), plan.Name.ValueString()

	if !plan.Name.Equal(state.Name) {
		// A rename keeps the value, and a retry of a finished one succeeds.
		_, err := r.client.RenameEnvironmentVariable(ctx, ws, env, state.Name.ValueString(), name)
		if err != nil {
			if client.HasCode(err, client.CodeConflict) {
				err = fmt.Errorf("%w\n\nAnother variable already has the name %q. Delete it first, or import it and remove this resource", err, name)
			}
			apiError(&resp.Diagnostics, "Could not rename the environment variable", err)
			return
		}
		// Save the rename now: if setting the value fails, the state names the variable
		// Paradime has.
		renamed := state
		renamed.Name, renamed.ID = plan.Name, types.StringValue(variableID(env, name))
		resp.Diagnostics.Append(resp.State.Set(ctx, &renamed)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if !plan.Value.Equal(state.Value) {
		if err := r.set(ctx, ws, env, name, plan.Value.ValueString()); err != nil {
			apiError(&resp.Diagnostics, "Could not set the environment variable", err)
			return
		}
	}
	plan.ID = types.StringValue(variableID(env, name))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentVariableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state environmentVariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := retryWhileScopeBusy(ctx, func() error {
		_, err := r.client.DeleteEnvironmentVariables(ctx, state.WorkspaceUID.ValueString(), state.EnvironmentSlug.ValueString(), []string{state.Name.ValueString()})
		return err
	})
	// NOT_FOUND: the environment is gone, and the variable with it.
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not delete the environment variable", err)
	}
}

// set writes one variable, keeping the scope's others.
func (r *environmentVariableResource) set(ctx context.Context, ws, env, name, value string) error {
	return retryWhileScopeBusy(ctx, func() error {
		_, err := r.client.SetEnvironmentVariables(ctx, ws, env, map[string]string{name: value}, client.VariableModeMerge)
		return err
	})
}

// scopeBusyTimeout is how long a write retries while Paradime reports another write to the
// same scope in progress; scopeBusyInterval is how often it tries.
var (
	scopeBusyTimeout  = 60 * time.Second
	scopeBusyInterval = 2 * time.Second
)

// retryWhileScopeBusy runs write until it succeeds, fails otherwise, or scopeBusyTimeout
// passes. Paradime writes a scope's variables as one set, one write at a time: a write that
// waits too long for another, or that another changed under it, is a CONFLICT with no field,
// asking for a retry. Terraform writes the variables of one scope in parallel, and no
// ordering in the configuration can prevent that, so retry here. A CONFLICT about an input
// field (an ambiguous environment slug) is not retried.
func retryWhileScopeBusy(ctx context.Context, write func() error) error {
	deadline := time.Now().Add(scopeBusyTimeout)
	for {
		err := write()
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != client.CodeConflict || len(apiErr.Field) > 0 || time.Now().After(deadline) {
			return err
		}
		tflog.Debug(ctx, "Retrying an environment variable write while another is in progress", map[string]any{"error": err.Error()})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(scopeBusyInterval):
		}
	}
}

// ImportState takes `[<workspace_uid>/]WORKSPACE/<name>`, or
// `[<workspace_uid>/]ENVIRONMENT/<environment_slug>/<name>` for an environment's variable.
func (r *environmentVariableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	var ws, env, name string
	if len(parts) > 1 && parts[0] != client.VariableScopeWorkspace && parts[0] != client.VariableScopeEnvironment {
		ws, parts = parts[0], parts[1:]
	}
	switch {
	case len(parts) == 2 && parts[0] == client.VariableScopeWorkspace:
		name = parts[1]
	case len(parts) == 3 && parts[0] == client.VariableScopeEnvironment:
		env, name = parts[1], parts[2]
	}
	if name == "" || (len(parts) == 3 && env == "") || (ws == "" && strings.HasPrefix(req.ID, "/")) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf(
			"Expected [<workspace_uid>/]WORKSPACE/<name> for a workspace's variable, or [<workspace_uid>/]ENVIRONMENT/<environment_slug>/<name> for an environment's; got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), variableID(env, name))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
	if env != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("environment_slug"), env)...)
	}
	if ws != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), ws)...)
	}
}

// variableValue refuses a value Paradime refuses, without showing the value.
type variableValue struct{}

func (variableValue) Description(context.Context) string {
	return "must not be empty or contain a NUL character"
}

func (v variableValue) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (variableValue) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	switch value := req.ConfigValue.ValueString(); {
	case value == "":
		resp.Diagnostics.AddAttributeError(req.Path, "Empty value",
			"Paradime refuses an empty value. To remove the variable, remove the resource.")
	case strings.ContainsRune(value, 0):
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "Paradime refuses a value with a NUL character.")
	}
}
