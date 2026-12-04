package client

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"
)

// Bolt run states, as boltRunStatus reports them (State in the backend's
// gql/queries/external_api/bolt.py).
const (
	BoltRunStarting = "STARTING"
	BoltRunRunning  = "RUNNING"
	BoltRunSuccess  = "SUCCESS"
	BoltRunError    = "ERROR"
	BoltRunFailed   = "FAILED"
	BoltRunCanceled = "CANCELED"
	BoltRunSkipped  = "SKIPPED"
)

// BoltRunStateDescriptions says what each final state means, in the backend's words.
var BoltRunStateDescriptions = map[string]string{
	BoltRunSuccess:  "the run completed successfully",
	BoltRunError:    "the run completed unsuccessfully",
	BoltRunFailed:   "there was an error and the run did not complete",
	BoltRunCanceled: "the run was canceled",
	BoltRunSkipped:  "the run was skipped",
}

// BoltRunCommand is one command of a Bolt run. Stdout and Stderr are read only when asked.
type BoltRunCommand struct {
	ID      int64  `json:"id"`
	Command string `json:"command"`
	// ReturnCode is null while the command runs.
	ReturnCode *int   `json:"returnCode"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
}

// BoltRunStatus is where a Bolt run is, and its commands so far, oldest first.
type BoltRunStatus struct {
	State    string           `json:"state"`
	Commands []BoltRunCommand `json:"commands"`
}

// Done reports whether the run ended, successfully or not.
func (s *BoltRunStatus) Done() bool {
	return s.State != BoltRunStarting && s.State != BoltRunRunning
}

// BoltRunInput is a run to start. A nil or empty field takes the schedule's own.
type BoltRunInput struct {
	// Schedule is the schedule's slug, or its display name when no other schedule has it.
	Schedule string
	// Commands replace the schedule's commands for this run.
	Commands []string
	// Branch is the branch or commit to run on in place of the schedule's.
	Branch *string
	// Reason is a label shown on the run; Paradime keeps the first 500 characters.
	Reason *string
}

// TriggerBoltRun starts a run of a deployed schedule and returns its id. Paradime refuses
// a suspended schedule, and one with a run in progress.
func (c *Client) TriggerBoltRun(ctx context.Context, workspaceUID string, in BoltRunInput) (int64, error) {
	variables := map[string]any{"slug": in.Schedule}
	if len(in.Commands) > 0 {
		variables["commands"] = in.Commands
	}
	if in.Branch != nil {
		variables["branch"] = *in.Branch
	}
	if in.Reason != nil {
		variables["reason"] = *in.Reason
	}
	var data struct {
		TriggerBoltRun *struct {
			RunID int64 `json:"runId"`
		} `json:"triggerBoltRun"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation triggerBoltRun($slug: String, $commands: [String!], $branch: String, $reason: String) {
				triggerBoltRun(slug: $slug, commands: $commands, branch: $branch, reason: $reason) {
					runId
				}
			}`,
		Variables:    variables,
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return 0, err
	}
	if data.TriggerBoltRun == nil {
		return 0, fmt.Errorf("the API returned no run for triggerBoltRun")
	}
	return data.TriggerBoltRun.RunID, nil
}

// missingSchedule is the message triggerBoltRun gives for a slug with no deployed schedule.
var missingSchedule = regexp.MustCompile(`^Schedule name \('[^']*'\) does not exist in database$`)

// IsUndeployedSchedule reports whether err, from TriggerBoltRun, is because Paradime has no
// deployed schedule with the slug or name: none exists, or it has not been deployed.
func IsUndeployedSchedule(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && missingSchedule.MatchString(apiErr.Message)
}

// GetBoltRunStatus reads a run's state and its commands; with output, their stdout and
// stderr too, which can be large.
func (c *Client) GetBoltRunStatus(ctx context.Context, workspaceUID string, runID int64, output bool) (*BoltRunStatus, error) {
	fields := "id command returnCode"
	if output {
		fields += " stdout stderr"
	}
	var data struct {
		BoltRunStatus *BoltRunStatus `json:"boltRunStatus"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query boltRunStatus($runId: Int!) {
				boltRunStatus(runId: $runId) {
					state
					commands { ` + fields + ` }
				}
			}`,
		Variables:    map[string]any{"runId": runID},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.BoltRunStatus == nil {
		return nil, &APIError{Code: CodeNotFound, Message: fmt.Sprintf("No Bolt run %d in this workspace.", runID)}
	}
	sort.SliceStable(data.BoltRunStatus.Commands, func(i, j int) bool {
		return data.BoltRunStatus.Commands[i].ID < data.BoltRunStatus.Commands[j].ID
	})
	return data.BoltRunStatus, nil
}

// WatchBoltRun reads a run's status every interval, passing each to seen, until the run
// ends, and returns its last status; an error when ctx is done first.
func (c *Client) WatchBoltRun(ctx context.Context, workspaceUID string, runID int64, interval time.Duration, seen func(*BoltRunStatus)) (*BoltRunStatus, error) {
	for {
		status, err := c.GetBoltRunStatus(ctx, workspaceUID, runID, false)
		if err != nil {
			return nil, err
		}
		seen(status)
		if status.Done() {
			return status, nil
		}
		if err := c.sleep(ctx, interval); err != nil {
			return status, err
		}
	}
}

// CancelBoltRun cancels a run.
func (c *Client) CancelBoltRun(ctx context.Context, workspaceUID string, runID int64) error {
	var data struct {
		CancelBoltRun *struct {
			OK bool `json:"ok"`
		} `json:"cancelBoltRun"`
	}
	return c.Execute(ctx, Request{
		Query: `
			mutation CancelBoltRun($runId: Int!) {
				cancelBoltRun(scheduleRunId: $runId) {
					ok
				}
			}`,
		Variables:    map[string]any{"runId": runID},
		WorkspaceUID: workspaceUID,
	}, &data)
}

// DeployBoltSchedules starts a job that reads the YAML schedules from the workspace's
// schedule deployment branch and deploys them with the UI schedules. With a branch, a
// deployment branch other than it is VALIDATION_FAILED before anything starts.
func (c *Client) DeployBoltSchedules(ctx context.Context, workspaceUID string, branch *string) (*Job, error) {
	input := map[string]any{}
	if branch != nil {
		input["branch"] = *branch
	}
	var data struct {
		DeployBoltSchedules *struct {
			Job *Job `json:"job"`
		} `json:"deployBoltSchedules"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminDeployBoltSchedules($input: DeployBoltSchedulesInput!) {
				deployBoltSchedules(input: $input) {
					job {` + jobFields + `}
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.DeployBoltSchedules == nil || data.DeployBoltSchedules.Job == nil {
		return nil, fmt.Errorf("the API returned no job for deployBoltSchedules")
	}
	return data.DeployBoltSchedules.Job, nil
}

// DeployedSchedule is one schedule a deploy read.
type DeployedSchedule struct {
	Slug string `json:"slug"`
	// Source is YAML or UI; null for a source this client doesn't know.
	Source *string `json:"source"`
	// FailureReason is why the schedule was not deployed; null when it was.
	FailureReason *string `json:"failureReason"`
}

// DeployResult is what a succeeded deployBoltSchedules job reports.
type DeployResult struct {
	ScheduleParseID *int64 `json:"scheduleParseId"`
	// GitHash is the commit the YAML schedules were read from; null when none was recorded.
	GitHash   *string            `json:"gitHash"`
	Schedules []DeployedSchedule `json:"schedules"`
}

// GetDeployResult reads the result of a succeeded deployBoltSchedules job, with every
// schedule it read; nil when the job has none, as before it succeeds.
func (c *Client) GetDeployResult(ctx context.Context, workspaceUID, jobID string) (*DeployResult, error) {
	var result *DeployResult
	schedules, err := collect(ctx, func(ctx context.Context, after *string) (*Connection[DeployedSchedule], error) {
		var data struct {
			AdminJob *struct {
				Result *struct {
					ScheduleParseID *int64                        `json:"scheduleParseId"`
					GitHash         *string                       `json:"gitHash"`
					Schedules       *Connection[DeployedSchedule] `json:"schedules"`
				} `json:"result"`
			} `json:"adminJob"`
		}
		err := c.Execute(ctx, Request{
			Query: `
				query adminDeployBoltSchedulesJob($jobId: String!, $first: Int, $after: String) {
					adminJob(jobId: $jobId) {
						result {
							... on DeployBoltSchedulesResult {
								scheduleParseId
								gitHash
								schedules(first: $first, after: $after) {
									edges {
										node { slug source failureReason }
									}` + connectionFields + `
								}
							}
						}
					}
				}`,
			Variables:    map[string]any{"jobId": jobID, "first": MaxPageSize, "after": after},
			WorkspaceUID: workspaceUID,
		}, &data)
		if err != nil {
			return nil, err
		}
		if data.AdminJob == nil || data.AdminJob.Result == nil {
			return nil, nil
		}
		if result == nil {
			result = &DeployResult{ScheduleParseID: data.AdminJob.Result.ScheduleParseID, GitHash: data.AdminJob.Result.GitHash}
		}
		return data.AdminJob.Result.Schedules, nil
	})
	if err != nil || result == nil {
		return nil, err
	}
	result.Schedules = schedules
	return result, nil
}
