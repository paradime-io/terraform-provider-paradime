package provider

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's git repositories, deploy keys, Admin jobs and setup status. Their rules
// follow business_logic/external_api/admin/git.py, jobs.py and setup_status.py in the
// backend.

func init() {
	fakeAccountHandlers = append(fakeAccountHandlers, (*fakeAPI).handleGitQueries)
	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, (*fakeAPI).handleGitMutations)
}

const (
	fakeNoDeployKey      = "This workspace has no deploy key yet: read `gitRepository { deployKey { publicKey } }` with a key that holds `git:write`, and add it to the repository first."
	fakeKeyInUse         = "The workspace's repository is connected with this deploy key: a new key breaks clone and push until it is added to the repository. Send `force: true` to rotate it anyway."
	fakeClonedElsewhere  = "This workspace already has a clone of another repository. Send `force: true` to replace it."
	fakeChangeNeedsValid = "This workspace has a clone: changing its repository, provider or dbt project directory needs `validate: true`."
	fakeSSHURI           = "Use an SSH git URL, `user@host:path` or `ssh://user@host/path`, e.g. git@github.com:org/repo.git."
	fakeNoDbtProjectDir  = "We could not find 'dbt_project.yml' in the specified directory. Please check the path and try again."
	fakeNoRootDbtProject = "The repository has no dbt_project.yml at its root: give the folder that holds it in `dbtProjectDir`."
	fakeGitLabBaseURL    = "https://gitlab.com"
)

// fakeGit is a workspace's repository and deploy key.
type fakeGit struct {
	Key                            string
	Mode                           string
	Provider, URI, DbtProjectDir   *string
	Status                         string // "", "PENDING" or "VERIFIED"
	Origin                         string // the URI of the clone; "" for none
	State                          string // the App connection's: CONNECTED, DEGRADED or DISCONNECTED
	InstallationID, RepositoryID   string
	ProjectID                      string
	jobs                           map[string]*fakeJob
	installRequest, githubDisabled bool
}

type fakeJob struct {
	ID, Kind string
	// polls is how many more reads find it running; finish runs its work then.
	polls   int
	status  string
	failure *fakeError
	finish  func() *fakeError
}

// fakeRemote is a repository on a git host: the deploy keys it holds (true for write
// access) and the folders that hold dbt_project.yml ("" for the root).
type fakeRemote struct {
	Keys    map[string]bool
	DbtDirs map[string]bool
}

// fakeGitHost holds the repositories outside Paradime: on GitHub and GitLab, the GitHub
// App installations linked to the company, and the GitLab projects its connection reaches.
type fakeGitHost struct {
	Remotes       map[string]*fakeRemote
	Installations map[string]map[string]string // installation id -> repository id -> URI
	Projects      map[string]string            // GitLab project id -> URI
	nextKey       int
	nextJob       int
}

// fakeJobPolls is how many reads find a new connect job still running.
var fakeJobPolls = 1

var fakeGitHosts sync.Map // *fakeAPI -> *fakeGitHost

func (f *fakeAPI) gitHost() *fakeGitHost {
	host, _ := fakeGitHosts.LoadOrStore(f, &fakeGitHost{
		Remotes: map[string]*fakeRemote{
			"git@github.com:acme/analytics.git": {Keys: map[string]bool{}, DbtDirs: map[string]bool{"": true}},
			"git@github.com:acme/monorepo.git":  {Keys: map[string]bool{}, DbtDirs: map[string]bool{"dbt": true}},
			"git@github.com:acme/notes.git":     {Keys: map[string]bool{}, DbtDirs: map[string]bool{}},
			"git@gitlab.com:acme/analytics.git": {Keys: map[string]bool{}, DbtDirs: map[string]bool{"": true}},
		},
		Installations: map[string]map[string]string{"1001": {"2002": "git@github.com:acme/analytics.git"}},
		Projects:      map[string]string{"3003": "git@gitlab.com:acme/analytics.git"},
	})
	return host.(*fakeGitHost)
}

// authorize adds a deploy key with write access to a remote, as a git host's deploy key
// settings do.
func (f *fakeAPI) authorize(uri, key string) {
	f.do(func() { f.gitHost().Remotes[uri].Keys[key] = true })
}

func gitOf(ws *fakeWorkspace) *fakeGit {
	return extState(ws, "git", func() *fakeGit {
		return &fakeGit{Mode: client.GitModeDeployKey, State: "CONNECTED", jobs: map[string]*fakeJob{}}
	})
}

// handleGitQueries answers the queries on workspace(workspaceUid:), which a uid argument
// sends with no workspace header.
func (f *fakeAPI) handleGitQueries(op, header string, variables map[string]any) (any, *fakeError, bool) {
	switch op {
	case "adminGitRepository", "adminGitDeployKey", "adminWorkspaceSetupStatus":
	default:
		return nil, nil, false
	}
	uid, _ := variables["workspaceUid"].(string)
	if uid == "" {
		uid = header
	}
	if uid == "" {
		uid = "ws-1"
	}
	ws := f.workspaces[uid]
	if ws == nil || ws.Deleted {
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}, true
	}
	g := gitOf(ws)
	switch op {
	case "adminGitDeployKey":
		// Reading the key creates the first one, for a key holding git:write.
		if g.Key == "" {
			g.Key = f.newDeployKey(uid)
		}
		return map[string]any{"workspace": map[string]any{"gitRepository": map[string]any{"deployKey": map[string]any{"publicKey": g.Key}}}}, nil, true
	case "adminGitRepository":
		return map[string]any{"workspace": map[string]any{"gitRepository": f.gitNode(ws, g)}}, nil, true
	default:
		return map[string]any{"workspace": map[string]any{"setupStatus": f.setupStatus(ws, g)}}, nil, true
	}
}

func (f *fakeAPI) newDeployKey(uid string) string {
	host := f.gitHost()
	host.nextKey++
	return fmt.Sprintf("ssh-rsa AAAAFAKE%d ssh@paradime.io-%s", host.nextKey, uid)
}

func (g *fakeGit) state() string {
	switch {
	case g.URI == nil && g.installRequest:
		return client.GitStatePendingUserAction
	case g.URI == nil:
		return client.GitStateNotConnected
	case g.State == client.GitStateDegraded || g.State == client.GitStateDisconnected:
		return g.State
	case g.Status == "PENDING":
		return client.GitStatePendingValidation
	}
	return client.GitStateConnected
}

func (f *fakeAPI) gitNode(ws *fakeWorkspace, g *fakeGit) map[string]any {
	var verified, githubApp, gitlabApp any
	if g.Status != "" {
		verified = g.Status == "VERIFIED"
	}
	switch g.Mode {
	case client.GitModeGitHubApp:
		githubApp = map[string]any{"installationId": g.InstallationID, "repositoryId": g.RepositoryID, "repositoryFullName": "acme/analytics"}
	case client.GitModeGitLabApp:
		gitlabApp = map[string]any{"projectId": g.ProjectID, "projectPath": "acme/analytics"}
	}
	return map[string]any{
		"mode": g.Mode, "state": g.state(), "provider": g.Provider, "uri": g.URI, "dbtProjectDir": g.DbtProjectDir,
		"isVerified": verified, "githubApp": githubApp, "gitlabApp": gitlabApp,
		"githubAppInstallUrl": "https://github.com/apps/paradime/installations/new?state=" + ws.UID,
	}
}

func (f *fakeAPI) handleGitMutations(ws *fakeWorkspace, op string, variables map[string]any) (any, *fakeError, bool) {
	g := gitOf(ws)
	input, _ := variables["input"].(map[string]any)
	switch op {
	case "adminConnectGitRepository":
		job, ferr := f.connectGit(ws, g, input)
		if ferr != nil {
			return nil, ferr, true
		}
		var jobNode any
		if job != nil {
			jobNode = job.node()
		}
		return map[string]any{"connectGitRepository": map[string]any{"gitRepository": f.gitNode(ws, g), "job": jobNode}}, nil, true
	case "adminRotateGitDeployKey":
		if force, _ := input["force"].(bool); !force && g.Mode == client.GitModeDeployKey && g.Status == "VERIFIED" {
			return nil, &fakeError{client.CodeConflict, fakeKeyInUse}, true
		}
		g.Key = f.newDeployKey(ws.UID)
		return map[string]any{"rotateGitDeployKey": map[string]any{"deployKey": map[string]any{"publicKey": g.Key}}}, nil, true
	case "adminJob":
		id, _ := variables["jobId"].(string)
		job := g.jobs[id]
		if job == nil {
			return nil, &fakeError{client.CodeNotFound, "No job with this id in the workspace."}, true
		}
		job.poll()
		return map[string]any{"adminJob": job.node()}, nil, true
	}
	return nil, nil, false
}

func (j *fakeJob) poll() {
	if j.status != client.JobRunning {
		return
	}
	if j.polls > 0 {
		j.polls--
		return
	}
	if j.failure = j.finish(); j.failure != nil {
		j.status = client.JobFailed
	} else {
		j.status = client.JobSucceeded
	}
}

func (j *fakeJob) node() map[string]any {
	var failure any
	if j.failure != nil {
		failure = map[string]any{"code": string(j.failure.code), "reason": j.failure.message}
	}
	return map[string]any{
		"id": j.ID, "kind": j.Kind, "status": j.status, "failure": failure,
		"createdAt": "2026-12-04T10:00:00Z", "updatedAt": "2026-12-04T10:00:01Z",
	}
}

func (f *fakeAPI) connectGit(ws *fakeWorkspace, g *fakeGit, input map[string]any) (*fakeJob, *fakeError) {
	connection, _ := input["connection"].(map[string]any)
	set := 0
	for _, v := range connection {
		if v != nil {
			set++
		}
	}
	if set != 1 {
		return nil, &fakeError{client.CodeValidationFailed, "Set exactly one of `deployKey`, `githubApp` and `gitlabApp`."}
	}
	if dk, ok := connection["deployKey"].(map[string]any); ok {
		return f.connectDeployKey(ws, g, dk)
	}
	if app, ok := connection["githubApp"].(map[string]any); ok {
		return nil, f.connectGitHubApp(g, app)
	}
	app, _ := connection["gitlabApp"].(map[string]any)
	return nil, f.connectGitLabApp(g, app)
}

func flag(input map[string]any, name string, def bool) bool {
	if v, ok := input[name].(bool); ok {
		return v
	}
	return def
}

func (f *fakeAPI) connectDeployKey(ws *fakeWorkspace, g *fakeGit, input map[string]any) (*fakeJob, *fakeError) {
	provider, _ := input["provider"].(string)
	rawURI, _ := input["uri"].(string)
	uri := legacyAzureSSH.ReplaceAllString(strings.TrimSpace(rawURI), "git@ssh.dev.azure.com:v3/")
	validate, force := flag(input, "validate", true), flag(input, "force", false)
	if !sshGitURI.MatchString(uri) {
		return nil, &fakeError{client.CodeValidationFailed, fakeSSHURI}
	}
	rawDir, _ := input["dbtProjectDir"].(string)
	tidied, err := tidyDbtProjectDir(rawDir)
	if err != nil {
		return nil, &fakeError{client.CodeValidationFailed, "The dbt project directory must be a folder inside the repository."}
	}
	dir := blankAsNull(tidied)
	if g.Mode != client.GitModeDeployKey {
		if g.URI == nil || *g.URI != uri || !equalPtr(dir, g.DbtProjectDir) {
			return nil, &fakeError{client.CodeConflict, "This workspace connects to its repository through an App. Switch it back to its deploy key with the same URI and dbt project directory first."}
		}
		g.Mode, g.State = client.GitModeDeployKey, "CONNECTED"
		return nil, nil
	}
	if g.Origin != "" && g.Origin != uri && !force {
		return nil, &fakeError{client.CodeConflict, fakeClonedElsewhere}
	}
	unchanged := g.URI != nil && *g.URI == uri && equalPtr(dir, g.DbtProjectDir) && g.Provider != nil && *g.Provider == provider
	if unchanged && ((g.Origin == uri && g.Status == "VERIFIED") || (g.Origin == "" && !validate && g.Status == "PENDING")) {
		return nil, nil
	}
	if g.Origin != "" && !validate {
		return nil, &fakeError{client.CodeValidationFailed, fakeChangeNeedsValid}
	}
	if !validate {
		g.Provider, g.URI, g.DbtProjectDir, g.Status = &provider, &uri, dir, "PENDING"
		return nil, nil
	}
	if g.Key == "" {
		return nil, &fakeError{client.CodeConflict, fakeNoDeployKey}
	}
	host := f.gitHost()
	host.nextJob++
	job := &fakeJob{ID: fmt.Sprintf("job-%d", host.nextJob), Kind: "CONNECT_GIT_REPOSITORY", status: client.JobRunning, polls: fakeJobPolls}
	job.finish = func() *fakeError {
		// The clone uses the key the workspace has when the job runs.
		remote := host.Remotes[uri]
		if !remote.hasKey(g.Key) {
			return &fakeError{client.CodeConnectionTestFailed, "\nCloning into '/workplace/repository-" + ws.UID + "'...\r\n" +
				"debug1: Connecting to github.com port 22.\r\ndebug1: Offering public key\r\n" +
				"git@github.com: Permission denied (publickey).\r\nfatal: Could not read from remote repository.\n\n" +
				"Please make sure you have the correct access rights\nand the repository exists.\n"}
		}
		if !remote.DbtDirs[tidied] {
			if tidied == "" {
				return &fakeError{client.CodeValidationFailed, fakeNoRootDbtProject}
			}
			return &fakeError{client.CodeValidationFailed, fakeNoDbtProjectDir}
		}
		g.Provider, g.URI, g.DbtProjectDir, g.Status, g.Origin = &provider, &uri, dir, "VERIFIED", uri
		return nil
	}
	g.jobs[job.ID] = job
	return job, nil
}

// hasKey reports whether the remote holds key; Paradime clones with read access.
func (r *fakeRemote) hasKey(key string) bool {
	if r == nil {
		return false
	}
	_, ok := r.Keys[key]
	return ok
}

func (f *fakeAPI) connectGitHubApp(g *fakeGit, input map[string]any) *fakeError {
	if g.githubDisabled {
		return &fakeError{client.CodePlanUpgradeRequired, "Connecting a repository through the GitHub App is not enabled for this company."}
	}
	installation, _ := input["installationId"].(string)
	repository, _ := input["repositoryId"].(string)
	for _, id := range []string{installation, repository} {
		if id != "" && !numericID.MatchString(id) {
			return &fakeError{client.CodeValidationFailed, "Use a numeric id."}
		}
	}
	if (installation == "") != (repository == "") {
		return &fakeError{client.CodeValidationFailed, "Send both `installationId` and `repositoryId`, or neither."}
	}
	if g.Mode == client.GitModeGitHubApp && g.State == "CONNECTED" && (installation == "" || (g.InstallationID == installation && g.RepositoryID == repository)) {
		return nil
	}
	host := f.gitHost()
	if installation == "" {
		if g.URI == nil {
			return &fakeError{client.CodeValidationFailed, "This workspace has no repository to switch."}
		}
		for inst, repos := range host.Installations {
			for id, uri := range repos {
				if uri == *g.URI {
					installation, repository = inst, id
				}
			}
		}
		if installation == "" {
			return &fakeError{client.CodeValidationFailed, "No GitHub App installation reaches the workspace's repository."}
		}
	}
	repos, ok := host.Installations[installation]
	if !ok {
		return &fakeError{client.CodeValidationFailed, fmt.Sprintf("GitHub installation %s is not linked to this company.", installation)}
	}
	uri, ok := repos[repository]
	if !ok {
		return &fakeError{client.CodeValidationFailed, fmt.Sprintf("GitHub installation %s can't reach repository %s.", installation, repository)}
	}
	provider := client.GitProviderGitHub
	g.Mode, g.State, g.InstallationID, g.RepositoryID = client.GitModeGitHubApp, "CONNECTED", installation, repository
	if g.URI == nil || *g.URI != uri {
		g.DbtProjectDir = nil
	}
	g.Provider, g.URI, g.Status, g.Origin = &provider, &uri, "VERIFIED", uri
	return nil
}

func (f *fakeAPI) connectGitLabApp(g *fakeGit, input map[string]any) *fakeError {
	baseURL, _ := input["baseUrl"].(string)
	project, _ := input["projectId"].(string)
	if project != "" && !numericID.MatchString(project) {
		return &fakeError{client.CodeValidationFailed, "Use a numeric id."}
	}
	if (baseURL == "") != (project == "") {
		return &fakeError{client.CodeValidationFailed, "Send both `baseUrl` and `projectId`, or neither."}
	}
	if g.Mode == client.GitModeGitLabApp && g.State == "CONNECTED" && (project == "" || (g.ProjectID == project && strings.TrimRight(baseURL, "/") == fakeGitLabBaseURL)) {
		return nil
	}
	host := f.gitHost()
	if project == "" {
		if g.URI == nil {
			return &fakeError{client.CodeValidationFailed, "This workspace has no repository to switch."}
		}
		for id, uri := range host.Projects {
			if uri == *g.URI {
				project = id
			}
		}
		if project == "" {
			return &fakeError{client.CodeValidationFailed, "The GitLab connection can't reach the workspace's repository."}
		}
	} else if strings.TrimRight(baseURL, "/") != fakeGitLabBaseURL {
		return &fakeError{client.CodeValidationFailed, fmt.Sprintf("There is no GitLab connection to %s.", baseURL)}
	}
	uri, ok := host.Projects[project]
	if !ok {
		return &fakeError{client.CodeValidationFailed, fmt.Sprintf("The GitLab connection can't reach project %s.", project)}
	}
	provider := client.GitProviderGitLab
	g.Mode, g.State, g.ProjectID = client.GitModeGitLabApp, "CONNECTED", project
	g.Provider, g.URI, g.Status, g.Origin = &provider, &uri, "VERIFIED", uri
	return nil
}

// setupStatus builds the checklist from what the fake holds.
func (f *fakeAPI) setupStatus(ws *fakeWorkspace, g *fakeGit) map[string]any {
	type step struct {
		name, status, env, detail, url string
		required                       bool
	}
	done := func(ok bool) string {
		if ok {
			return "DONE"
		}
		return "MISSING"
	}
	hasConnection := func(scope, env string) bool {
		for _, c := range ws.connections {
			if c.Scope == scope && c.EnvironmentSlug == env {
				return true
			}
		}
		return false
	}
	steps := []step{
		{name: "GIT_REPOSITORY", status: done(g.Status == "VERIFIED"), detail: "No git repository is connected.", required: true},
		{name: "GITHUB_APP", status: "DONE"},
		{name: "DEVELOPMENT_CONNECTION", status: done(hasConnection(client.ScopeDevelopmentShared, "")), detail: "The workspace has no development warehouse connection.", required: true},
	}
	var bolt []string
	for slug, env := range ws.environments {
		if env.Type == client.EnvironmentTypeScheduler {
			bolt = append(bolt, slug)
		}
	}
	sort.Strings(bolt)
	schedulerDone := true
	for _, slug := range bolt {
		ok := hasConnection(client.ScopeScheduler, slug)
		schedulerDone = schedulerDone && ok
		steps = append(steps, step{name: "SCHEDULER_CONNECTION", status: done(ok), env: slug, detail: "This Bolt environment has no warehouse connection.", required: true})
	}
	steps = append(steps,
		step{name: "SCHEDULES_DEPLOYED", status: "MISSING", detail: "No Bolt schedule is deployed.", required: true},
		step{name: "NOTIFICATIONS", status: "PENDING_USER_ACTION", detail: "Connect Slack, or add a Microsoft Teams webhook, in Paradime's integration settings.", url: "https://app.paradime.io/settings/integrations", required: true},
	)
	complete := true
	nodes := []any{}
	for _, s := range steps {
		complete = complete && (!s.required || s.status == "DONE")
		node := map[string]any{"step": s.name, "status": s.status, "isRequired": s.required, "environmentSlug": nil, "agentIntegration": nil, "installUrl": nil, "detail": nil}
		if s.env != "" {
			node["environmentSlug"] = s.env
		}
		if s.status != "DONE" {
			node["detail"] = s.detail
		}
		if s.url != "" {
			node["installUrl"] = s.url
		}
		nodes = append(nodes, node)
	}
	product := func(missing []string, suggested ...string) map[string]any {
		status := "DONE"
		if len(missing) > 0 {
			status = "MISSING"
		}
		if missing == nil {
			missing = []string{}
		}
		if suggested == nil {
			suggested = []string{}
		}
		return map[string]any{"status": status, "missing": missing, "missingSuggested": suggested}
	}
	unless := func(ok bool, name string) []string {
		if ok {
			return nil
		}
		return []string{name}
	}
	git := g.Status == "VERIFIED"
	return map[string]any{
		"isComplete": complete,
		"steps":      nodes,
		"products": map[string]any{
			"codeIde": product(append(unless(git, "GIT_REPOSITORY"), unless(hasConnection(client.ScopeDevelopmentShared, ""), "DEVELOPMENT_CONNECTION")...)),
			"bolt":    product(append(unless(git, "GIT_REPOSITORY"), unless(schedulerDone, "SCHEDULER_CONNECTION")...)),
			"agent":   product(append([]string{}, unless(git, "GIT_REPOSITORY")...), "NOTIFICATIONS"),
		},
	}
}
