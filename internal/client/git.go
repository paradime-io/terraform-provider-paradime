package client

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Git providers: the services that host a repository.
const (
	GitProviderGitHub      = "GITHUB"
	GitProviderGitLab      = "GITLAB"
	GitProviderBitbucket   = "BITBUCKET"
	GitProviderAzureDevOps = "AZURE_DEVOPS"
)

// GitProviders lists the git providers the API takes.
var GitProviders = []string{GitProviderGitHub, GitProviderGitLab, GitProviderBitbucket, GitProviderAzureDevOps}

// Git connection modes: how Paradime reaches a repository.
const (
	GitModeDeployKey = "SSH_DEPLOY_KEY"
	GitModeGitHubApp = "GITHUB_APP"
	GitModeGitLabApp = "GITLAB_APP"
)

// Git repository states.
const (
	GitStateNotConnected      = "NOT_CONNECTED"
	GitStatePendingUserAction = "PENDING_USER_ACTION"
	GitStatePendingValidation = "PENDING_VALIDATION"
	GitStateConnected         = "CONNECTED"
	GitStateDegraded          = "DEGRADED"
	GitStateDisconnected      = "DISCONNECTED"
)

// gitRepositoryFields leaves out the deploy key: reading it creates the workspace's first one.
const gitRepositoryFields = `
	mode
	state
	provider
	uri
	dbtProjectDir
	isVerified
	githubApp {
		installationId
		repositoryId
		repositoryFullName
	}
	gitlabApp {
		projectId
		projectPath
	}
	githubAppInstallUrl
`

// GitRepository is a workspace's git repository and how Paradime reaches it.
type GitRepository struct {
	Mode                string            `json:"mode"`
	State               string            `json:"state"`
	Provider            *string           `json:"provider"`
	URI                 *string           `json:"uri"`
	DbtProjectDir       *string           `json:"dbtProjectDir"`
	IsVerified          *bool             `json:"isVerified"`
	GitHubApp           *GitHubAppRepo    `json:"githubApp"`
	GitLabApp           *GitLabAppProject `json:"gitlabApp"`
	GitHubAppInstallURL *string           `json:"githubAppInstallUrl"`
}

// GitHubAppRepo is the repository the Paradime GitHub App reaches.
type GitHubAppRepo struct {
	InstallationID     *string `json:"installationId"`
	RepositoryID       *string `json:"repositoryId"`
	RepositoryFullName *string `json:"repositoryFullName"`
}

// GitLabAppProject is the project the company's GitLab connection reaches.
type GitLabAppProject struct {
	ProjectID   *string `json:"projectId"`
	ProjectPath *string `json:"projectPath"`
}

// IsConnected reports whether the workspace has a repository saved, cloned or not.
func (r *GitRepository) IsConnected() bool {
	return r != nil && r.URI != nil && *r.URI != ""
}

// workspaceQuery sends the uid as an argument, not in X-Paradime-Workspace, so a deleted
// workspace is NOT_FOUND rather than MISSING_CAPABILITY.
func (c *Client) workspaceQuery(ctx context.Context, workspaceUID, query string, out any) error {
	uid := c.Workspace(workspaceUID)
	return c.Execute(ctx, Request{
		Query:       query,
		Variables:   map[string]any{"workspaceUid": nullable(uid)},
		AccountWide: uid != "",
	}, out)
}

// GetGitRepository reads a workspace's git repository; nil when the server returned none.
func (c *Client) GetGitRepository(ctx context.Context, workspaceUID string) (*GitRepository, error) {
	var data struct {
		Workspace *struct {
			GitRepository *GitRepository `json:"gitRepository"`
		} `json:"workspace"`
	}
	err := c.workspaceQuery(ctx, workspaceUID, `
		query adminGitRepository($workspaceUid: String) {
			workspace(workspaceUid: $workspaceUid) {
				gitRepository {`+gitRepositoryFields+`}
			}
		}`, &data)
	if err != nil || data.Workspace == nil {
		return nil, err
	}
	return data.Workspace.GitRepository, nil
}

// GetGitDeployKey reads the public key of a workspace's deploy key, which Paradime creates on
// first read when the API key holds git:write; empty otherwise until then.
func (c *Client) GetGitDeployKey(ctx context.Context, workspaceUID string) (string, error) {
	var data struct {
		Workspace *struct {
			GitRepository *struct {
				DeployKey *struct {
					PublicKey string `json:"publicKey"`
				} `json:"deployKey"`
			} `json:"gitRepository"`
		} `json:"workspace"`
	}
	err := c.workspaceQuery(ctx, workspaceUID, `
		query adminGitDeployKey($workspaceUid: String) {
			workspace(workspaceUid: $workspaceUid) {
				gitRepository {
					deployKey { publicKey }
				}
			}
		}`, &data)
	if err != nil || data.Workspace == nil || data.Workspace.GitRepository == nil || data.Workspace.GitRepository.DeployKey == nil {
		return "", err
	}
	return data.Workspace.GitRepository.DeployKey.PublicKey, nil
}

// RotateGitDeployKey replaces a workspace's deploy key and returns the new public key.
func (c *Client) RotateGitDeployKey(ctx context.Context, workspaceUID string, force bool) (string, error) {
	var data struct {
		RotateGitDeployKey *struct {
			DeployKey *struct {
				PublicKey string `json:"publicKey"`
			} `json:"deployKey"`
		} `json:"rotateGitDeployKey"`
	}
	input := map[string]any{}
	if force {
		input["force"] = true
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminRotateGitDeployKey($input: RotateGitDeployKeyInput!) {
				rotateGitDeployKey(input: $input) {
					deployKey { publicKey }
				}
			}`,
		Variables:    map[string]any{"input": input},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return "", err
	}
	if data.RotateGitDeployKey == nil || data.RotateGitDeployKey.DeployKey == nil {
		return "", fmt.Errorf("the API returned no deploy key for rotateGitDeployKey")
	}
	return data.RotateGitDeployKey.DeployKey.PublicKey, nil
}

// GitConnection says how to reach a repository. Set exactly one field.
type GitConnection struct {
	DeployKey *DeployKeyConnection
	GitHubApp *GitHubAppConnection
	GitLabApp *GitLabAppConnection
}

// DeployKeyConnection connects a repository with the workspace's deploy key.
type DeployKeyConnection struct {
	Provider      string
	URI           string
	DbtProjectDir *string
	// Force replaces a clone of another repository.
	Force bool
}

// GitHubAppConnection connects a repository through the Paradime GitHub App. Leave both
// ids empty to move the workspace's current repository to the App.
type GitHubAppConnection struct {
	InstallationID string
	RepositoryID   string
}

// GitLabAppConnection connects a project through the company's GitLab connection. Leave
// both empty to move the workspace's current repository to the connection.
type GitLabAppConnection struct {
	BaseURL   string
	ProjectID string
}

func (g GitConnection) input() map[string]any {
	connection := map[string]any{}
	switch {
	case g.DeployKey != nil:
		dk := map[string]any{"provider": g.DeployKey.Provider, "uri": g.DeployKey.URI, "validate": true}
		if g.DeployKey.DbtProjectDir != nil {
			dk["dbtProjectDir"] = *g.DeployKey.DbtProjectDir
		}
		if g.DeployKey.Force {
			dk["force"] = true
		}
		connection["deployKey"] = dk
	case g.GitHubApp != nil:
		connection["githubApp"] = nonEmpty(map[string]string{
			"installationId": g.GitHubApp.InstallationID, "repositoryId": g.GitHubApp.RepositoryID,
		})
	case g.GitLabApp != nil:
		connection["gitlabApp"] = nonEmpty(map[string]string{
			"baseUrl": g.GitLabApp.BaseURL, "projectId": g.GitLabApp.ProjectID,
		})
	}
	return map[string]any{"connection": connection}
}

func nonEmpty(fields map[string]string) map[string]any {
	kept := map[string]any{}
	for name, value := range fields {
		if value != "" {
			kept[name] = value
		}
	}
	return kept
}

// ConnectGitRepository connects a workspace's repository, and returns it and the job cloning
// it, nil when nothing needed cloning.
func (c *Client) ConnectGitRepository(ctx context.Context, workspaceUID string, connection GitConnection) (*GitRepository, *Job, error) {
	var data struct {
		ConnectGitRepository *struct {
			GitRepository *GitRepository `json:"gitRepository"`
			Job           *Job           `json:"job"`
		} `json:"connectGitRepository"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminConnectGitRepository($input: ConnectGitRepositoryInput!) {
				connectGitRepository(input: $input) {
					gitRepository {` + gitRepositoryFields + `}
					job {` + jobFields + `}
				}
			}`,
		Variables:    map[string]any{"input": connection.input()},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, nil, err
	}
	if data.ConnectGitRepository == nil {
		return nil, nil, fmt.Errorf("the API returned nothing for connectGitRepository")
	}
	return data.ConnectGitRepository.GitRepository, data.ConnectGitRepository.Job, nil
}

// Job statuses.
const (
	JobQueued    = "QUEUED"
	JobRunning   = "RUNNING"
	JobSucceeded = "SUCCEEDED"
	JobFailed    = "FAILED"
)

const jobFields = `
	id
	kind
	status
	failure {
		code
		reason
	}
	createdAt
	updatedAt
`

// Job is the work an async Admin operation started.
type Job struct {
	ID      string      `json:"id"`
	Kind    string      `json:"kind"`
	Status  string      `json:"status"`
	Failure *JobFailure `json:"failure"`
}

// JobFailure is why a job failed.
type JobFailure struct {
	Code   ErrorCode `json:"code"`
	Reason string    `json:"reason"`
}

// Done reports whether the job finished, failed or not.
func (j *Job) Done() bool {
	return j.Status == JobSucceeded || j.Status == JobFailed
}

// Err is the job's failure as an APIError, without SSH debug lines; nil unless it failed.
func (j *Job) Err() error {
	if j.Status != JobFailed {
		return nil
	}
	if j.Failure == nil {
		return &APIError{Code: CodeInternal, Message: fmt.Sprintf("Job %s failed and Paradime gave no reason.", j.ID)}
	}
	return &APIError{Code: j.Failure.Code, Message: CleanJobReason(j.Failure.Reason)}
}

var sshDebugLine = regexp.MustCompile(`^debug\d*: `)

// CleanJobReason drops an SSH client's debug lines and blank lines from a job's failure reason.
func CleanJobReason(reason string) string {
	var kept []string
	for _, line := range strings.Split(strings.ReplaceAll(reason, "\r", ""), "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || sshDebugLine.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return strings.TrimSpace(reason)
	}
	return strings.Join(kept, "\n")
}

// GetJob reads a job the client started; another API key's job is NOT_FOUND.
func (c *Client) GetJob(ctx context.Context, workspaceUID, id string) (*Job, error) {
	var data struct {
		AdminJob *Job `json:"adminJob"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminJob($jobId: String!) {
				adminJob(jobId: $jobId) {` + jobFields + `}
			}`,
		Variables:    map[string]any{"jobId": id},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.AdminJob == nil {
		return nil, &APIError{Code: CodeNotFound, Message: fmt.Sprintf("No job with id %q.", id)}
	}
	return data.AdminJob, nil
}

// WaitForJob polls a job every interval until it finishes; an error when it failed or ctx is done.
func (c *Client) WaitForJob(ctx context.Context, workspaceUID string, job *Job, interval time.Duration) (*Job, error) {
	for !job.Done() {
		if err := c.sleep(ctx, interval); err != nil {
			return job, fmt.Errorf("job %s did not finish: %w", job.ID, err)
		}
		next, err := c.GetJob(ctx, workspaceUID, job.ID)
		if err != nil {
			return job, err
		}
		job = next
	}
	return job, job.Err()
}
