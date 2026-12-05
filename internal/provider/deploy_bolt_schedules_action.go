package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ action.Action              = (*deployBoltSchedulesAction)(nil)
	_ action.ActionWithConfigure = (*deployBoltSchedulesAction)(nil)
)

// Paradime fails a deploy job after 15 minutes.
const deployDefaultTimeout = 20 * time.Minute

// deployPollInterval is how often the action reads the deploy job.
var deployPollInterval = 5 * time.Second

// NewDeployBoltSchedulesAction builds the paradime_deploy_bolt_schedules action.
func NewDeployBoltSchedulesAction() action.Action {
	return &deployBoltSchedulesAction{}
}

type deployBoltSchedulesAction struct {
	client *client.Client
}

type deployBoltSchedulesActionModel struct {
	WorkspaceUID types.String `tfsdk:"workspace_uid"`
	Branch       types.String `tfsdk:"branch"`
	Timeout      types.String `tfsdk:"timeout"`
}

func (a *deployBoltSchedulesAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deploy_bolt_schedules"
}

func (a *deployBoltSchedulesAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Deploys a workspace's Bolt schedules now: Paradime reads the schedules defined in YAML (`paradime_schedules.yml`) " +
			"from the workspace's schedule deployment branch and deploys them with the schedules created in the UI or through the API. " +
			"Paradime also does this on its own, on a schedule; use the action to deploy right away and see the result in the apply. " +
			"Needs Terraform 1.14 or later.\n\n" +
			"The action waits for the deploy and fails when it fails, with Paradime's error code and message. It also fails when the deploy " +
			"succeeds but leaves schedules out, naming each one and why.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace to deploy, for a company token. Defaults to the provider's `workspace_uid`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "The branch you expect the schedules to deploy from. Paradime refuses the deploy, before it starts, when " +
					"the workspace deploys from another branch; set the branch with `paradime_workspace`'s `schedule_deployment_branch`.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"timeout": schema.StringAttribute{
				MarkdownDescription: "How long to wait for the deploy, as a Go duration such as `10m`. Defaults to `20m`; Paradime fails a deploy after 15 minutes.",
				Optional:            true,
				Validators:          []validator.String{durationValidator{}},
			},
		},
	}
}

func (a *deployBoltSchedulesAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (a *deployBoltSchedulesAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var cfg deployBoltSchedulesActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout := deployDefaultTimeout
	if !cfg.Timeout.IsNull() {
		timeout, _ = time.ParseDuration(cfg.Timeout.ValueString())
	}
	ws := cfg.WorkspaceUID.ValueString()

	job, err := a.client.DeployBoltSchedules(ctx, ws, optionalString(cfg.Branch))
	if err != nil {
		apiError(&resp.Diagnostics, "Error deploying Bolt schedules", err)
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Deploying Bolt schedules (job %s).", job.ID)})

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := a.client.WaitForJob(waitCtx, ws, job, deployPollInterval); err != nil {
		if waitCtx.Err() != nil {
			resp.Diagnostics.AddError("Bolt schedules deploy did not finish",
				fmt.Sprintf("The deploy (job %s) did not finish within %s. It may still finish in Paradime.", job.ID, timeout))
			return
		}
		apiError(&resp.Diagnostics, "Bolt schedules were not deployed", err)
		return
	}
	result, err := a.client.GetDeployResult(ctx, ws, job.ID)
	if err != nil {
		apiError(&resp.Diagnostics, "Error reading the Bolt schedules deploy", err)
		return
	}
	if result == nil {
		resp.SendProgress(action.InvokeProgressEvent{Message: "Deployed the Bolt schedules."})
		return
	}
	var failed []string
	for _, s := range result.Schedules {
		if s.FailureReason != nil {
			failed = append(failed, fmt.Sprintf("- %s: %s", s.Slug, *s.FailureReason))
		}
	}
	from := ""
	if result.GitHash != nil {
		from = " from commit " + *result.GitHash
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Deployed %d of %d Bolt schedules%s.",
		len(result.Schedules)-len(failed), len(result.Schedules), from)})
	if len(failed) > 0 {
		resp.Diagnostics.AddError("Some Bolt schedules were not deployed",
			fmt.Sprintf("Paradime left out %d of the %d schedules it read:\n%s", len(failed), len(result.Schedules), strings.Join(failed, "\n")))
	}
}

// durationValidator checks that a string is a positive Go duration, such as 30m.
type durationValidator struct{}

func (durationValidator) Description(context.Context) string {
	return "must be a positive duration, such as 30m or 2h"
}

func (v durationValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v durationValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if d, err := time.ParseDuration(req.ConfigValue.ValueString()); err != nil || d <= 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid duration",
			fmt.Sprintf("%q %s.", req.ConfigValue.ValueString(), v.Description(ctx)))
	}
}
