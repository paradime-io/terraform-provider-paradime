package client

import (
	"context"
	"fmt"
)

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
