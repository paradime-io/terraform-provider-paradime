package provider

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                   = (*gitRepositoryResource)(nil)
	_ resource.ResourceWithConfigure      = (*gitRepositoryResource)(nil)
	_ resource.ResourceWithImportState    = (*gitRepositoryResource)(nil)
	_ resource.ResourceWithValidateConfig = (*gitRepositoryResource)(nil)
)

// gitJobPollInterval is how often the provider reads a connect job; gitJobTimeout is how
// long it waits for one. Paradime fails a connect job after 5 minutes.
var (
	gitJobPollInterval = 3 * time.Second
	gitJobTimeout      = 10 * time.Minute
)

// NewGitRepositoryResource builds the paradime_git_repository resource.
func NewGitRepositoryResource() resource.Resource {
	return &gitRepositoryResource{}
}

type gitRepositoryResource struct {
	client *client.Client
}

type gitRepositoryModel struct {
	ID                       types.String `tfsdk:"id"`
	WorkspaceUID             types.String `tfsdk:"workspace_uid"`
	DeployKey                types.Object `tfsdk:"deploy_key"`
	GitHubApp                types.Object `tfsdk:"github_app"`
	GitLabApp                types.Object `tfsdk:"gitlab_app"`
	Mode                     types.String `tfsdk:"mode"`
	State                    types.String `tfsdk:"state"`
	GitProvider              types.String `tfsdk:"git_provider"`
	URI                      types.String `tfsdk:"uri"`
	DbtProjectDir            types.String `tfsdk:"dbt_project_dir"`
	IsVerified               types.Bool   `tfsdk:"is_verified"`
	GitHubRepositoryFullName types.String `tfsdk:"github_repository_full_name"`
	GitLabProjectPath        types.String `tfsdk:"gitlab_project_path"`
	GitHubAppInstallURL      types.String `tfsdk:"github_app_install_url"`
}

type deployKeyConnectionModel struct {
	Provider      types.String `tfsdk:"provider"`
	URI           types.String `tfsdk:"uri"`
	DbtProjectDir types.String `tfsdk:"dbt_project_dir"`
}

type githubAppConnectionModel struct {
	InstallationID types.String `tfsdk:"installation_id"`
	RepositoryID   types.String `tfsdk:"repository_id"`
}

type gitlabAppConnectionModel struct {
	BaseURL   types.String `tfsdk:"base_url"`
	ProjectID types.String `tfsdk:"project_id"`
}

var (
	deployKeyAttrTypes = map[string]attr.Type{"provider": types.StringType, "uri": types.StringType, "dbt_project_dir": types.StringType}
	githubAppAttrTypes = map[string]attr.Type{"installation_id": types.StringType, "repository_id": types.StringType}
	gitlabAppAttrTypes = map[string]attr.Type{"base_url": types.StringType, "project_id": types.StringType}
)

// sshGitURI follows the backend's strict SSH URI rule (core/git/git.py): `user@host:path`
// or `ssh://user@host[:port]/path`, with no shell characters in the path.
var sshGitURI = func() *regexp.Regexp {
	userHost := `(?:[A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9.-]*`
	pathChar := "[^\\s'\"\\\\`$;|&<>]"
	firstChar := "(?:[^\\s'\"\\\\`$;|&<>:/]|/[^\\s'\"\\\\`$;|&<>/])"
	return regexp.MustCompile(`^(?:` + userHost + `:` + firstChar + pathChar + `*|ssh://` + userHost + `(?::[0-9]+)?/` + pathChar + `+)$`)
}()

var numericID = regexp.MustCompile(`^[0-9]+$`)

func (r *gitRepositoryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_git_repository"
}

func (r *gitRepositoryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace's git repository: the dbt project Paradime's Code IDE, Bolt and DinoAI work on. " +
			"Each workspace has one. Needs the `git:write` capability. Set exactly one of `deploy_key`, `github_app` and `gitlab_app`.\n\n" +
			"With `deploy_key`, add the workspace's deploy key (`paradime_git_deploy_key`) to the repository with write access first, " +
			"and make this resource depend on it. Paradime then clones the repository, checks `dbt_project.yml`, syncs production " +
			"and restarts the editors, in a job the apply waits for: a repository Paradime can't clone, or one without " +
			"`dbt_project.yml`, fails the apply with the job's reason, and nothing changes. Paradime clones with read access, " +
			"but the Code IDE pushes with the same key.\n\n" +
			"Changing the repository, provider or dbt project directory connects the new one in place of the old: Paradime " +
			"replaces the workspace's clone. A repository Paradime reports as saved but not cloned (`PENDING_VALIDATION`) shows " +
			"as a change, which connects it again.\n\n" +
			"Paradime can't disconnect a repository: destroying the resource only removes it from the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The workspace's uid.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the resource.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{singletonWorkspaceUID()},
			},
			"deploy_key": schema.SingleNestedAttribute{
				MarkdownDescription: "Connect the repository with the workspace's deploy key, over SSH.",
				Optional:            true,
				Validators:          []validator.Object{objectvalidator.ConflictsWith(tfpath.MatchRoot("github_app"), tfpath.MatchRoot("gitlab_app"))},
				Attributes: map[string]schema.Attribute{
					"provider": schema.StringAttribute{
						MarkdownDescription: "The service hosting the repository: `GITHUB`, `GITLAB`, `BITBUCKET` or `AZURE_DEVOPS`.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.OneOf(client.GitProviders...)},
					},
					"uri": schema.StringAttribute{
						MarkdownDescription: "The repository's SSH URI, such as `git@github.com:acme/analytics.git`. Paradime refuses HTTPS URLs.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.RegexMatches(sshGitURI, "must be an SSH git URI, `user@host:path` or `ssh://user@host/path`, such as git@github.com:acme/analytics.git")},
					},
					"dbt_project_dir": schema.StringAttribute{
						MarkdownDescription: "The folder inside the repository that holds `dbt_project.yml`. Leave it out when the file is at the repository's root.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
				},
			},
			"github_app": schema.SingleNestedAttribute{
				MarkdownDescription: "Connect the repository through the Paradime GitHub App. A person installs the App for the workspace in a " +
					"browser, at `github_app_install_url`. Set both ids, or neither to move the workspace's current repository to the App.",
				Optional:   true,
				Validators: []validator.Object{objectvalidator.ConflictsWith(tfpath.MatchRoot("deploy_key"), tfpath.MatchRoot("gitlab_app"))},
				Attributes: map[string]schema.Attribute{
					"installation_id": schema.StringAttribute{
						MarkdownDescription: "The id of a GitHub App installation the company holds.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.RegexMatches(numericID, "must be a numeric id")},
					},
					"repository_id": schema.StringAttribute{
						MarkdownDescription: "The repository's numeric GitHub id.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.RegexMatches(numericID, "must be a numeric id")},
					},
				},
			},
			"gitlab_app": schema.SingleNestedAttribute{
				MarkdownDescription: "Connect the project through the company's GitLab connection, set up in Paradime. Set both attributes, " +
					"or neither to move the workspace's current repository to the connection.",
				Optional:   true,
				Validators: []validator.Object{objectvalidator.ConflictsWith(tfpath.MatchRoot("deploy_key"), tfpath.MatchRoot("github_app"))},
				Attributes: map[string]schema.Attribute{
					"base_url": schema.StringAttribute{
						MarkdownDescription: "The GitLab connection's base URL, such as `https://gitlab.com`. Paradime doesn't return it: an import leaves it unset.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"project_id": schema.StringAttribute{
						MarkdownDescription: "The project's numeric GitLab id.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.RegexMatches(numericID, "must be a numeric id")},
					},
				},
			},
			"mode":            computed("How Paradime reaches the repository: `SSH_DEPLOY_KEY`, `GITHUB_APP` or `GITLAB_APP`."),
			"state":           computed("Where the repository is: `CONNECTED`; `PENDING_VALIDATION`, saved but not cloned; `DEGRADED`, the GitHub App lost access or its installation is suspended; or `DISCONNECTED`, the App was removed and there is no deploy key to fall back to."),
			"git_provider":    computed("The service hosting the repository."),
			"uri":             computed("The repository's SSH URI, as Paradime stores it."),
			"dbt_project_dir": computed("The folder that holds `dbt_project.yml`, as Paradime stores it; null for the repository's root."),
			"is_verified": schema.BoolAttribute{
				MarkdownDescription: "Whether a clone of the repository succeeded.",
				Computed:            true,
			},
			"github_repository_full_name": computed("The repository's `owner/name`, with `github_app`."),
			"gitlab_project_path":         computed("The project's path, `group/name`, with `gitlab_app`."),
			"github_app_install_url":      computed("The page where a workspace member installs the Paradime GitHub App for the workspace; null when the company can't connect through the App."),
		},
	}
}

func (r *gitRepositoryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *gitRepositoryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config gitRepositoryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	set, unknown := 0, false
	for _, obj := range []types.Object{config.DeployKey, config.GitHubApp, config.GitLabApp} {
		switch {
		case obj.IsUnknown():
			unknown = true
		case !obj.IsNull():
			set++
		}
	}
	if set == 0 && !unknown {
		resp.Diagnostics.AddError("Missing connection", "Set one of `deploy_key`, `github_app` and `gitlab_app`.")
	}
	if dk, ok := objectAs[deployKeyConnectionModel](ctx, config.DeployKey, &resp.Diagnostics); ok && isSet(dk.DbtProjectDir) {
		if _, err := tidyDbtProjectDir(dk.DbtProjectDir.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(tfpath.Root("deploy_key").AtName("dbt_project_dir"), "Invalid dbt project directory", err.Error())
		}
	}
	if app, ok := objectAs[githubAppConnectionModel](ctx, config.GitHubApp, &resp.Diagnostics); ok {
		bothOrNeither(&resp.Diagnostics, "github_app", "installation_id", app.InstallationID, "repository_id", app.RepositoryID)
	}
	if app, ok := objectAs[gitlabAppConnectionModel](ctx, config.GitLabApp, &resp.Diagnostics); ok {
		bothOrNeither(&resp.Diagnostics, "gitlab_app", "base_url", app.BaseURL, "project_id", app.ProjectID)
	}
}

func bothOrNeither(diags *diag.Diagnostics, block, aName string, a types.String, bName string, b types.String) {
	if a.IsUnknown() || b.IsUnknown() || a.IsNull() == b.IsNull() {
		return
	}
	diags.AddAttributeError(tfpath.Root(block), "Incomplete "+block,
		fmt.Sprintf("Set both `%s` and `%s`, or neither to move the workspace's current repository.", aName, bName))
}

// objectAs reads a known, non-null object into T.
func objectAs[T any](ctx context.Context, obj types.Object, diags *diag.Diagnostics) (T, bool) {
	var v T
	if obj.IsNull() || obj.IsUnknown() {
		return v, false
	}
	diags.Append(obj.As(ctx, &v, basetypes.ObjectAsOptions{})...)
	return v, !diags.HasError()
}

// connection is what the plan connects.
func (m *gitRepositoryModel) connection(ctx context.Context, force bool) (client.GitConnection, diag.Diagnostics) {
	var diags diag.Diagnostics
	var c client.GitConnection
	if dk, ok := objectAs[deployKeyConnectionModel](ctx, m.DeployKey, &diags); ok {
		c.DeployKey = &client.DeployKeyConnection{
			Provider: dk.Provider.ValueString(), URI: dk.URI.ValueString(), DbtProjectDir: optionalString(dk.DbtProjectDir), Force: force,
		}
	}
	if app, ok := objectAs[githubAppConnectionModel](ctx, m.GitHubApp, &diags); ok {
		c.GitHubApp = &client.GitHubAppConnection{InstallationID: app.InstallationID.ValueString(), RepositoryID: app.RepositoryID.ValueString()}
	}
	if app, ok := objectAs[gitlabAppConnectionModel](ctx, m.GitLabApp, &diags); ok {
		c.GitLabApp = &client.GitLabAppConnection{BaseURL: app.BaseURL.ValueString(), ProjectID: app.ProjectID.ValueString()}
	}
	return c, diags
}

// otherRepository describes the repository the workspace has when it isn't the one the
// connection names; empty when it is, or the connection names none (it moves the current
// one to an App).
func otherRepository(repo *client.GitRepository, c client.GitConnection) string {
	if !repo.IsConnected() {
		return ""
	}
	current := fmt.Sprintf("%s (%s)", *repo.URI, repo.Mode)
	switch {
	case c.DeployKey != nil:
		if !sameGitURI(c.DeployKey.URI, *repo.URI) {
			return current
		}
	case c.GitHubApp != nil && c.GitHubApp.RepositoryID != "":
		if repo.Mode != client.GitModeGitHubApp || repo.GitHubApp == nil ||
			derefString(repo.GitHubApp.InstallationID) != c.GitHubApp.InstallationID || derefString(repo.GitHubApp.RepositoryID) != c.GitHubApp.RepositoryID {
			return current
		}
	case c.GitLabApp != nil && c.GitLabApp.ProjectID != "":
		if repo.Mode != client.GitModeGitLabApp || repo.GitLabApp == nil || derefString(repo.GitLabApp.ProjectID) != c.GitLabApp.ProjectID {
			return current
		}
	}
	return ""
}

func (r *gitRepositoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan gitRepositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	uid, err := resolveWorkspace(ctx, r.client, plan.WorkspaceUID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace", err)
		return
	}
	connection, diags := plan.connection(ctx, false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// A workspace has one repository, and connecting another replaces it: refuse to replace
	// one this resource didn't connect.
	current, err := r.client.GetGitRepository(ctx, uid)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the workspace's git repository", err)
		return
	}
	if other := otherRepository(current, connection); other != "" {
		resp.Diagnostics.AddError("Workspace already has a repository",
			fmt.Sprintf("Workspace %s is connected to %s. Import it to manage it: `terraform import <address> %s`, or an `import` block; then change it.", uid, other, uid))
		return
	}
	plan.ID = types.StringValue(uid)
	if !r.connect(ctx, &plan, connection, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// connect connects the repository, waits for the clone, and reads the result into m.
func (r *gitRepositoryResource) connect(ctx context.Context, m *gitRepositoryModel, connection client.GitConnection, diags *diag.Diagnostics) bool {
	uid := m.ID.ValueString()
	_, job, err := r.client.ConnectGitRepository(ctx, uid, connection)
	if err != nil {
		apiError(diags, "Could not connect the git repository", err)
		return false
	}
	if job != nil {
		// The clone runs in a job: wait for it, since the apply should fail when Paradime
		// can't clone the repository, and what follows needs the clone.
		tflog.Info(ctx, "Waiting for Paradime to clone the repository", map[string]any{"job": job.ID})
		waitCtx, cancel := context.WithTimeout(ctx, gitJobTimeout)
		defer cancel()
		if _, err := r.client.WaitForJob(waitCtx, uid, job, gitJobPollInterval); err != nil {
			apiError(diags, "Paradime could not connect the git repository", err)
			return false
		}
	}
	repo, err := r.client.GetGitRepository(ctx, uid)
	if err == nil && !repo.IsConnected() {
		err = fmt.Errorf("the workspace %s has no repository after connecting it", uid)
	}
	if err != nil {
		apiError(diags, "Could not read the git repository", err)
		return false
	}
	prior := *m
	diags.Append(m.fromAPI(ctx, repo, &prior)...)
	return !diags.HasError()
}

func (r *gitRepositoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state gitRepositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo, err := r.client.GetGitRepository(ctx, state.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && !repo.IsConnected()) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the git repository", err)
		return
	}
	switch repo.State {
	case client.GitStateDegraded, client.GitStateDisconnected:
		resp.Diagnostics.AddWarning("The git repository is "+repo.State,
			fmt.Sprintf("Paradime reports workspace %s's repository as %s: the GitHub App lost access to it, its installation is suspended or removed. Fix it in GitHub, or connect it with `deploy_key`.", state.ID.ValueString(), repo.State))
	}
	prior := state
	resp.Diagnostics.Append(state.fromAPI(ctx, repo, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *gitRepositoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state gitRepositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	// The configuration names the workspace's repository: replace a clone of another one.
	connection, diags := plan.connection(ctx, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.connect(ctx, &plan, connection, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *gitRepositoryResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("The git repository was not disconnected",
		"Paradime can't disconnect a workspace's repository. It was removed from the Terraform state and stays connected; it goes when its workspace is deleted.")
}

// ImportState takes the workspace's uid.
func (r *gitRepositoryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleton(ctx, r.client, req, resp)
}

// fromAPI copies the repository into m. prior is what Terraform holds: values Paradime
// stores in another form (a URI or folder it tidied, ids left out to move the current
// repository to an App, a GitLab base URL it doesn't return) keep prior's.
func (m *gitRepositoryModel) fromAPI(ctx context.Context, repo *client.GitRepository, prior *gitRepositoryModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.Mode = types.StringValue(repo.Mode)
	m.State = types.StringValue(repo.State)
	m.GitProvider = stringPtrValue(repo.Provider)
	m.URI = stringPtrValue(repo.URI)
	m.DbtProjectDir = stringPtrValue(repo.DbtProjectDir)
	m.IsVerified = boolPtrValue(repo.IsVerified)
	m.GitHubAppInstallURL = stringPtrValue(repo.GitHubAppInstallURL)
	m.GitHubRepositoryFullName, m.GitLabProjectPath = types.StringNull(), types.StringNull()
	if repo.GitHubApp != nil {
		m.GitHubRepositoryFullName = stringPtrValue(repo.GitHubApp.RepositoryFullName)
	}
	if repo.GitLabApp != nil {
		m.GitLabProjectPath = stringPtrValue(repo.GitLabApp.ProjectPath)
	}

	m.DeployKey = types.ObjectNull(deployKeyAttrTypes)
	m.GitHubApp = types.ObjectNull(githubAppAttrTypes)
	m.GitLabApp = types.ObjectNull(gitlabAppAttrTypes)
	var d diag.Diagnostics
	switch repo.Mode {
	case client.GitModeDeployKey:
		// A repository saved but not cloned reads as no deploy key connection, so the plan
		// connects it again.
		if repo.State == client.GitStatePendingValidation {
			break
		}
		priorDK, _ := objectAs[deployKeyConnectionModel](ctx, prior.DeployKey, &diags)
		dk := deployKeyConnectionModel{Provider: m.GitProvider, URI: m.URI, DbtProjectDir: m.DbtProjectDir}
		if isSet(priorDK.URI) && sameGitURI(priorDK.URI.ValueString(), derefString(repo.URI)) {
			dk.URI = priorDK.URI
		}
		if isSet(priorDK.DbtProjectDir) {
			if tidied, err := tidyDbtProjectDir(priorDK.DbtProjectDir.ValueString()); err == nil && tidied == derefString(repo.DbtProjectDir) {
				dk.DbtProjectDir = priorDK.DbtProjectDir
			}
		}
		m.DeployKey, d = types.ObjectValueFrom(ctx, deployKeyAttrTypes, dk)
	case client.GitModeGitHubApp:
		app := githubAppConnectionModel{InstallationID: types.StringNull(), RepositoryID: types.StringNull()}
		priorApp, had := objectAs[githubAppConnectionModel](ctx, prior.GitHubApp, &diags)
		if repo.GitHubApp != nil && (!had || isSet(priorApp.RepositoryID)) {
			app.InstallationID, app.RepositoryID = stringPtrValue(repo.GitHubApp.InstallationID), stringPtrValue(repo.GitHubApp.RepositoryID)
		}
		m.GitHubApp, d = types.ObjectValueFrom(ctx, githubAppAttrTypes, app)
	case client.GitModeGitLabApp:
		app := gitlabAppConnectionModel{BaseURL: types.StringNull(), ProjectID: types.StringNull()}
		priorApp, had := objectAs[gitlabAppConnectionModel](ctx, prior.GitLabApp, &diags)
		if repo.GitLabApp != nil && (!had || isSet(priorApp.ProjectID)) {
			app.ProjectID = stringPtrValue(repo.GitLabApp.ProjectID)
			if had && priorApp.ProjectID.Equal(app.ProjectID) {
				app.BaseURL = priorApp.BaseURL
			}
		}
		m.GitLabApp, d = types.ObjectValueFrom(ctx, gitlabAppAttrTypes, app)
	}
	diags.Append(d...)
	return diags
}

var legacyAzureSSH = regexp.MustCompile(`^[^@\s]+@vs-ssh\.visualstudio\.com:v3/`)

// sameGitURI reports whether Paradime stores uri as stored: it trims it, and moves legacy
// Azure DevOps URIs to the current host.
func sameGitURI(uri, stored string) bool {
	return legacyAzureSSH.ReplaceAllString(strings.TrimSpace(uri), "git@ssh.dev.azure.com:v3/") == stored
}

// tidyDbtProjectDir is the folder Paradime stores for dir, as
// tidy_user_input_dbt_project_dir in the backend; empty for the repository's root.
func tidyDbtProjectDir(dir string) (string, error) {
	dir = strings.TrimSuffix(strings.TrimSpace(dir), "dbt_project.yml")
	var parts []string
	for _, part := range strings.Split(strings.Trim(dir, "/"), "/") {
		switch part {
		case "", ".":
		case "..":
			return "", fmt.Errorf("%q is not a folder inside the repository: give the path of the folder holding dbt_project.yml, relative to the repository root", dir)
		default:
			parts = append(parts, part)
		}
	}
	return path.Join(parts...), nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
