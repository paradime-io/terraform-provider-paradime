package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ action.Action              = (*boltRunAction)(nil)
	_ action.ActionWithConfigure = (*boltRunAction)(nil)
)

const (
	boltRunDefaultTimeout = time.Hour
	boltRunDefaultReason  = "terraform"
	// boltRunOutputLines is how many of a failed command's last output lines the error shows.
	boltRunOutputLines = 30
)

// boltRunPollInterval is how often the action reads a run it waits for, and
// boltRunHeartbeat how long it goes without a progress event while the run is unchanged.
var (
	boltRunPollInterval = 10 * time.Second
	boltRunHeartbeat    = time.Minute
	// boltRunCancelTimeout bounds the request that cancels a run once Terraform stops waiting.
	boltRunCancelTimeout = 30 * time.Second
)

// NewBoltRunAction builds the paradime_bolt_run action.
func NewBoltRunAction() action.Action {
	return &boltRunAction{}
}

type boltRunAction struct {
	client *client.Client
}

type boltRunActionModel struct {
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	Schedule        types.String `tfsdk:"schedule"`
	Commands        types.List   `tfsdk:"commands"`
	Branch          types.String `tfsdk:"branch"`
	Reason          types.String `tfsdk:"reason"`
	Wait            types.Bool   `tfsdk:"wait"`
	Timeout         types.String `tfsdk:"timeout"`
	CancelOnTimeout types.Bool   `tfsdk:"cancel_on_timeout"`
}

func (a *boltRunAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bolt_run"
}

func (a *boltRunAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Starts a run of a Bolt schedule, and with `wait` waits for it to end. Needs Terraform 1.14 or later.\n\n" +
			"With `wait`, the action fails when the run does not succeed, with the output of the command that failed, " +
			"and reports each command as it starts and ends. Without it, the action ends once Paradime has started the run.\n\n" +
			"Paradime runs only deployed schedules. A schedule created through the API or in the UI is deployed from the " +
			"workspace's git repository: in a workspace with none, Paradime saves the schedule but can't run it. " +
			"Paradime also refuses a suspended schedule, and one that has a run in progress.",
		Attributes: map[string]schema.Attribute{
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace the schedule belongs to, for a company token. Defaults to the provider's `workspace_uid`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"schedule": schema.StringAttribute{
				MarkdownDescription: "The schedule's slug, or its display name when no other schedule in the workspace has that name.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"commands": schema.ListAttribute{
				MarkdownDescription: "Commands to run in place of the schedule's, for this run only. Paradime takes `dbt` commands and the " +
					"third-party CLIs Bolt supports, and refuses the run when one is anything else.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "The branch or commit to run on in place of the schedule's. A run on another branch does not start the schedules that run after this one.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"reason": schema.StringAttribute{
				MarkdownDescription: "A label for the run, shown in Bolt. Paradime keeps the first 500 characters. Defaults to `" + boltRunDefaultReason + "`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"wait": schema.BoolAttribute{
				MarkdownDescription: "Whether to wait for the run to end, and fail when it does not succeed. Defaults to `false`.",
				Optional:            true,
			},
			"timeout": schema.StringAttribute{
				MarkdownDescription: "How long to wait for the run with `wait`, as a Go duration such as `30m` or `2h`. Defaults to `1h`.",
				Optional:            true,
				Validators:          []validator.String{durationValidator{}},
			},
			"cancel_on_timeout": schema.BoolAttribute{
				MarkdownDescription: "Whether to cancel the run when `timeout` passes, or Terraform is interrupted, before it ends. Defaults to `true`.",
				Optional:            true,
			},
		},
	}
}

func (a *boltRunAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (a *boltRunAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var cfg boltRunActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var commands []string
	if !cfg.Commands.IsNull() {
		resp.Diagnostics.Append(cfg.Commands.ElementsAs(ctx, &commands, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	reason := boltRunDefaultReason
	if !cfg.Reason.IsNull() {
		reason = cfg.Reason.ValueString()
	}
	timeout := boltRunDefaultTimeout
	if !cfg.Timeout.IsNull() {
		timeout, _ = time.ParseDuration(cfg.Timeout.ValueString())
	}
	ws := cfg.WorkspaceUID.ValueString()
	schedule := cfg.Schedule.ValueString()

	runID, err := a.client.TriggerBoltRun(ctx, ws, client.BoltRunInput{
		Schedule: schedule,
		Commands: commands,
		Branch:   optionalString(cfg.Branch),
		Reason:   &reason,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error starting a Bolt run", a.triggerError(ctx, ws, schedule, err))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Started Bolt run %d of schedule %q.", runID, schedule)})
	if !cfg.Wait.ValueBool() {
		return
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	progress := newRunProgress(runID, resp.SendProgress)
	status, err := a.client.WatchBoltRun(waitCtx, ws, runID, boltRunPollInterval, progress.seen)
	if err != nil {
		if waitCtx.Err() == nil {
			apiError(&resp.Diagnostics, "Error reading a Bolt run", fmt.Errorf("run %d: %w", runID, err))
			return
		}
		why := fmt.Sprintf("did not end within %s", timeout)
		if ctx.Err() != nil {
			why = "was still running when Terraform stopped waiting"
		}
		detail := fmt.Sprintf("Bolt run %d of schedule %q %s.", runID, schedule, why)
		if cfg.CancelOnTimeout.IsNull() || cfg.CancelOnTimeout.ValueBool() {
			// Cancel with a context of its own: the action's may be done already.
			cancelCtx, done := context.WithTimeout(context.WithoutCancel(ctx), boltRunCancelTimeout)
			defer done()
			if err := a.client.CancelBoltRun(cancelCtx, ws, runID); err != nil {
				detail += fmt.Sprintf(" Canceling it failed: %s", err)
			} else {
				detail += " It was canceled."
			}
		} else {
			detail += " It keeps running in Paradime."
		}
		resp.Diagnostics.AddError("Bolt run did not end", detail)
		return
	}
	if status.State == client.BoltRunSuccess {
		return
	}
	resp.Diagnostics.AddError("Bolt run did not succeed", a.failureDetail(ctx, ws, schedule, runID, status))
}

// triggerError explains why Paradime refused to start a run, telling a schedule saved but
// not deployed from one that does not exist.
func (a *boltRunAction) triggerError(ctx context.Context, ws, schedule string, err error) string {
	if !client.IsUndeployedSchedule(err) {
		return err.Error()
	}
	// An error reading them leaves the list empty, and the message general.
	saved, _ := a.client.ListBoltSchedules(ctx, ws)
	for _, s := range saved {
		if s.Slug != schedule && s.Name != schedule {
			continue
		}
		return fmt.Sprintf("Schedule %q is saved but Paradime has not deployed it, so it can't run. Paradime deploys schedules "+
			"from the workspace's git repository: connect one, or check the deploy in Bolt.", schedule)
	}
	return fmt.Sprintf("Paradime has no deployed schedule with slug or name %q in this workspace.", schedule)
}

// failureDetail describes a run that ended without success, with the output of the command
// that failed when Paradime has it.
func (a *boltRunAction) failureDetail(ctx context.Context, ws, schedule string, runID int64, status *client.BoltRunStatus) string {
	detail := fmt.Sprintf("Bolt run %d of schedule %q ended %s", runID, schedule, status.State)
	if why := client.BoltRunStateDescriptions[status.State]; why != "" {
		detail += ": " + why
	}
	detail += "."
	full, err := a.client.GetBoltRunStatus(ctx, ws, runID, true)
	if err != nil {
		tflog.Warn(ctx, "Could not read the failed run's output", map[string]any{"run": runID, "error": err.Error()})
		return detail
	}
	failed := lastFailedCommand(full.Commands)
	if failed == nil {
		return detail
	}
	detail += fmt.Sprintf("\n\n`%s` exited with code %d.", failed.Command, *failed.ReturnCode)
	if output := tailLines(strings.TrimSpace(failed.Stdout+"\n"+failed.Stderr), boltRunOutputLines); output != "" {
		detail += "\n\n" + output
	}
	return detail
}

func lastFailedCommand(commands []client.BoltRunCommand) *client.BoltRunCommand {
	for i := len(commands) - 1; i >= 0; i-- {
		if rc := commands[i].ReturnCode; rc != nil && *rc != 0 {
			return &commands[i]
		}
	}
	return nil
}

// tailLines returns the last n lines of s, saying how many it left out.
func tailLines(s string, n int) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return fmt.Sprintf("[%d earlier lines left out]\n%s", len(lines)-n, strings.Join(lines[len(lines)-n:], "\n"))
}

// runProgress turns the statuses of a run into progress events: a command starting, a
// command ending, and, while nothing changes, that the run is still going.
type runProgress struct {
	runID    int64
	send     func(action.InvokeProgressEvent)
	started  time.Time
	last     time.Time
	commands map[int64]bool // command id -> whether its end was reported
}

func newRunProgress(runID int64, send func(action.InvokeProgressEvent)) *runProgress {
	now := time.Now()
	return &runProgress{runID: runID, send: send, started: now, last: now, commands: map[int64]bool{}}
}

func (p *runProgress) seen(status *client.BoltRunStatus) {
	sent := false
	emit := func(format string, args ...any) {
		p.send(action.InvokeProgressEvent{Message: fmt.Sprintf("Bolt run %d: ", p.runID) + fmt.Sprintf(format, args...)})
		sent = true
	}
	for _, c := range status.Commands {
		ended, known := p.commands[c.ID]
		if !known {
			p.commands[c.ID] = false
			if c.ReturnCode == nil {
				emit("running `%s`.", c.Command)
			}
		}
		if !ended && c.ReturnCode != nil {
			p.commands[c.ID] = true
			emit("`%s` exited with code %d.", c.Command, *c.ReturnCode)
		}
	}
	switch {
	case status.Done():
		emit("ended %s after %s.", status.State, time.Since(p.started).Round(time.Second))
	case !sent && time.Since(p.last) >= boltRunHeartbeat:
		emit("%s after %s.", strings.ToLower(status.State), time.Since(p.started).Round(time.Second))
	}
	if sent {
		p.last = time.Now()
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
