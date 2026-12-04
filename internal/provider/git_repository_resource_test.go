package provider

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// fastGitJobs polls connect jobs every few milliseconds for the test.
func fastGitJobs(t *testing.T) {
	interval, timeout := gitJobPollInterval, gitJobTimeout
	gitJobPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { gitJobPollInterval, gitJobTimeout = interval, timeout })
}

// git returns ws's repository, for checks; the caller holds the fake's lock.
func (f *fakeAPI) git(uid string) *fakeGit { return gitOf(f.workspaces[uid]) }

// requiredProviders matches an example's terraform block: the test framework serves the
// providers under hashicorp/, so the GitHub stand-in can't answer to integrations/github.
var requiredProviders = regexp.MustCompile(`(?s)^terraform \{.*?\n\}\n`)

func readExample(t *testing.T, file string) string {
	t.Helper()
	example, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return requiredProviders.ReplaceAllString(string(example), "")
}

// TestGitExamples applies the git examples, which chain the deploy key into the GitHub
// provider, with a stand-in for the GitHub provider. TestExamples can't: it serves only
// this provider.
func TestGitExamples(t *testing.T) {
	fastGitJobs(t)
	t.Run("paradime_git_repository", func(t *testing.T) {
		api := newFakeAPI(t)
		example := readExample(t, "../../examples/resources/paradime_git_repository/resource.tf")
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: gitHubFactories(api),
			CheckDestroy: func(*terraform.State) error {
				api.do(func() {
					if g := api.git("ws-1"); g.Status != "VERIFIED" || len(api.gitHost().Remotes["git@github.com:acme/analytics.git"].Keys) != 0 {
						t.Errorf("after destroy: repository %v, GitHub keys %v", g.Status, api.gitHost().Remotes["git@github.com:acme/analytics.git"].Keys)
					}
				})
				return nil
			},
			Steps: []resource.TestStep{{
				Config: api.providerConfig() + example,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_git_repository.this", "state", "CONNECTED"),
					resource.TestCheckResourceAttr("paradime_git_repository.this", "is_verified", "true"),
					resource.TestCheckOutput("repository_state", "CONNECTED"),
				),
			}},
		})
	})
	t.Run("paradime_git_deploy_key", func(t *testing.T) {
		api := newFakeAPI(t)
		example := readExample(t, "../../examples/resources/paradime_git_deploy_key/resource.tf")
		var first string
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: gitHubFactories(api),
			Steps: []resource.TestStep{
				{
					Config: api.providerConfig() + example,
					Check: func(s *terraform.State) error {
						first = s.RootModule().Resources["paradime_git_deploy_key.this"].Primary.Attributes["public_key"]
						return resource.TestCheckResourceAttr("github_repository_deploy_key.paradime", "key", first)(s)
					},
				},
				{
					// A new trigger rotates the key, and GitHub's key follows.
					Config: api.providerConfig() + strings.Replace(example, `"2026-12"`, `"2027-06"`, 1),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("paradime_git_deploy_key.this", plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue("paradime_git_deploy_key.this", tfjsonpath.New("public_key")),
						plancheck.ExpectResourceAction("github_repository_deploy_key.paradime", plancheck.ResourceActionReplace),
					}},
					Check: func(s *terraform.State) error {
						key := s.RootModule().Resources["paradime_git_deploy_key.this"].Primary.Attributes["public_key"]
						var keys map[string]bool
						api.do(func() { keys = api.gitHost().Remotes["git@github.com:acme/analytics.git"].Keys })
						if key == first || len(keys) != 1 || !keys[key] {
							return fmt.Errorf("key %q (was %q); GitHub holds %v", key, first, keys)
						}
						return nil
					},
				},
			},
		})
	})
}

const gitHubKeys = `
provider "github" {
  owner = "acme"
}

resource "paradime_git_deploy_key" "this" {}

resource "github_repository_deploy_key" "analytics" {
  title      = "Paradime"
  repository = "analytics"
  key        = paradime_git_deploy_key.this.public_key
  read_only  = false
}

resource "github_repository_deploy_key" "monorepo" {
  title      = "Paradime"
  repository = "monorepo"
  key        = paradime_git_deploy_key.this.public_key
  read_only  = false
}
`

func deployKeyRepository(uri, extra string) string {
	return gitHubKeys + fmt.Sprintf(`
resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "GITHUB"
    uri      = %q
    %s
  }
  depends_on = [github_repository_deploy_key.analytics, github_repository_deploy_key.monorepo]
}
`, uri, extra)
}

func TestGitRepositoryLifecycle(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	const name = "paradime_git_repository.this"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: gitHubFactories(api),
		CheckDestroy: func(*terraform.State) error {
			// Paradime can't disconnect a repository: it stays.
			api.do(func() {
				if g := api.git("ws-1"); g.URI == nil || *g.URI != "git@github.com:acme/monorepo.git" {
					t.Errorf("repository after destroy: %v", g.URI)
				}
			})
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: api.providerConfig() + deployKeyRepository("git@github.com:acme/analytics.git", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "ws-1"),
					resource.TestCheckNoResourceAttr(name, "workspace_uid"),
					resource.TestCheckResourceAttr(name, "mode", "SSH_DEPLOY_KEY"),
					resource.TestCheckResourceAttr(name, "state", "CONNECTED"),
					resource.TestCheckResourceAttr(name, "git_provider", "GITHUB"),
					resource.TestCheckResourceAttr(name, "uri", "git@github.com:acme/analytics.git"),
					resource.TestCheckNoResourceAttr(name, "dbt_project_dir"),
					resource.TestCheckResourceAttr(name, "is_verified", "true"),
					resource.TestCheckResourceAttr(name, "github_app_install_url", "https://github.com/apps/paradime/installations/new?state=ws-1"),
					resource.TestCheckNoResourceAttr(name, "github_app"),
					func(*terraform.State) error {
						api.do(func() {
							if api.requests["adminJob"] < 2 {
								t.Errorf("polled the job %d times", api.requests["adminJob"])
							}
						})
						return nil
					},
				),
			},
			{
				// Another repository, with the dbt project in a folder, written untidily:
				// connected in place, and the clone replaced.
				Config: api.providerConfig() + deployKeyRepository("git@github.com:acme/monorepo.git", `dbt_project_dir = "./dbt/"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "uri", "git@github.com:acme/monorepo.git"),
					resource.TestCheckResourceAttr(name, "deploy_key.dbt_project_dir", "./dbt/"),
					resource.TestCheckResourceAttr(name, "dbt_project_dir", "dbt"),
					func(*terraform.State) error {
						api.do(func() {
							if g := api.git("ws-1"); g.Origin != "git@github.com:acme/monorepo.git" {
								t.Errorf("clone of %s", g.Origin)
							}
						})
						return nil
					},
				),
			},
			{
				ResourceName:            name,
				ImportState:             true,
				ImportStateId:           "ws-1",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deploy_key.dbt_project_dir"},
			},
			{
				// Saved but not cloned, out of band: the plan connects it again.
				PreConfig: func() { api.do(func() { api.git("ws-1").Status = "PENDING" }) },
				Config:    api.providerConfig() + deployKeyRepository("git@github.com:acme/monorepo.git", `dbt_project_dir = "./dbt/"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "state", "CONNECTED"),
					resource.TestCheckResourceAttr(name, "is_verified", "true"),
				),
			},
			{
				// The GitHub App lost access: a warning, and no change.
				PreConfig: func() { api.do(func() { api.git("ws-1").State = client.GitStateDegraded }) },
				Config:    api.providerConfig() + deployKeyRepository("git@github.com:acme/monorepo.git", `dbt_project_dir = "./dbt/"`),
				Check:     resource.TestCheckResourceAttr(name, "state", "DEGRADED"),
			},
		},
	})
}

func TestGitRepositoryCloneFails(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	config := func(uri, extra string) string {
		return api.providerConfig() + fmt.Sprintf(`
resource "paradime_git_deploy_key" "this" {}

resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "GITHUB"
    uri      = %q
    %s
  }
  depends_on = [paradime_git_deploy_key.this]
}
`, uri, extra)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// The deploy key is not on the repository: the job's reason, without the
				// SSH client's debug lines.
				Config:      config("git@github.com:acme/analytics.git", ""),
				ExpectError: regexp.MustCompile(`(?s)Paradime could not connect the git repository.*CONNECTION_TEST_FAILED:\s+Cloning\s+into.*Permission\s+denied\s+\(publickey\)\.\s+fatal:\s+Could\s+not\s+read`),
			},
			{
				Config:      config("git@github.com:acme/no-such-repository.git", ""),
				ExpectError: regexp.MustCompile(`CONNECTION_TEST_FAILED`),
			},
			{
				// The key is on it, but dbt_project.yml is not where the configuration says.
				PreConfig: func() {
					var key string
					api.do(func() { key = api.git("ws-1").Key })
					api.authorize("git@github.com:acme/monorepo.git", key)
					api.authorize("git@github.com:acme/notes.git", key)
				},
				Config:      config("git@github.com:acme/monorepo.git", ""),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED:\s+The\s+repository\s+has\s+no\s+dbt_project.yml\s+at\s+its\s+root`),
			},
			{
				Config:      config("git@github.com:acme/notes.git", `dbt_project_dir = "dbt"`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED:\s+We\s+could\s+not\s+find\s+'dbt_project.yml'`),
			},
			{
				// Nothing was connected, and nothing is in the state.
				Config: config("git@github.com:acme/monorepo.git", `dbt_project_dir = "dbt"`),
				Check: func(s *terraform.State) error {
					if g := s.RootModule().Resources["paradime_git_repository.this"]; g == nil || g.Primary.Attributes["uri"] != "git@github.com:acme/monorepo.git" {
						return fmt.Errorf("repository %v", g)
					}
					return nil
				},
			},
		},
	})
}

func TestGitRepositoryNoDeployKey(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }
}
`,
			ExpectError: regexp.MustCompile(`CONFLICT:\s+This\s+workspace\s+has\s+no\s+deploy\s+key\s+yet`),
		}},
	})
}

func TestGitRepositoryJobTimeout(t *testing.T) {
	fastGitJobs(t)
	gitJobTimeout = 50 * time.Millisecond
	api := newFakeAPI(t)
	api.do(func() { api.git("ws-1").Key = "ssh-rsa KEY" })
	api.authorize("git@github.com:acme/analytics.git", "ssh-rsa KEY")
	var connected bool
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			PreConfig: func() {
				// The job never finishes.
				fakeJobPolls = 1 << 30
				t.Cleanup(func() { fakeJobPolls = 1 })
			},
			Config: api.providerConfig() + `
resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }
}
`,
			ExpectError: regexp.MustCompile(`job\s+job-1\s+did\s+not\s+finish:\s+context\s+deadline\s+exceeded`),
		}},
	})
	api.do(func() { connected = api.git("ws-1").URI != nil })
	if connected {
		t.Errorf("connected before the job finished")
	}
}

// TestGitRepositoryTakeover checks a workspace that has a repository: another one is
// refused, the same one is taken.
func TestGitRepositoryTakeover(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	const stored = "git@ssh.dev.azure.com:v3/acme/data/analytics"
	api.do(func() {
		g := api.git("ws-1")
		g.Key, g.URI, g.Provider, g.Status, g.Origin = "ssh-rsa KEY", ptr(stored), ptr("AZURE_DEVOPS"), "VERIFIED", stored
	})
	config := func(uri string) string {
		return api.providerConfig() + fmt.Sprintf(`
resource "paradime_git_repository" "this" {
  deploy_key = {
    provider = "AZURE_DEVOPS"
    uri      = %q
  }
}
`, uri)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("git@ssh.dev.azure.com:v3/acme/data/other"),
				ExpectError: regexp.MustCompile(`(?s)Workspace ws-1 is connected to\s+git@ssh.dev.azure.com:v3/acme/data/analytics\s+\(SSH_DEPLOY_KEY\).*terraform import <address> ws-1`),
			},
			{
				// The same repository at Azure DevOps' legacy host, which Paradime stores at
				// the current one: taken, with no clone.
				Config: config("acme@vs-ssh.visualstudio.com:v3/acme/data/analytics"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_git_repository.this", "deploy_key.uri", "acme@vs-ssh.visualstudio.com:v3/acme/data/analytics"),
					resource.TestCheckResourceAttr("paradime_git_repository.this", "uri", stored),
					func(*terraform.State) error {
						api.do(func() {
							if api.requests["adminJob"] != 0 {
								t.Errorf("a job ran")
							}
						})
						return nil
					},
				),
			},
		},
	})
}

func TestGitRepositoryApps(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	const name = "paradime_git_repository.this"
	config := func(connection string) string {
		return api.providerConfig() + `
resource "paradime_git_repository" "this" {
  ` + connection + `
}
`
	}
	githubApp := `github_app = {
    installation_id = "1001"
    repository_id   = "2002"
  }`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config(`github_app = {}`),
				ExpectError: regexp.MustCompile(`VALIDATION_FAILED:\s+This\s+workspace\s+has\s+no\s+repository\s+to\s+switch`),
			},
			{
				Config:      config(`github_app = { installation_id = "9", repository_id = "2002" }`),
				ExpectError: regexp.MustCompile(`GitHub\s+installation\s+9\s+is\s+not\s+linked`),
			},
			{
				Config: config(githubApp),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "mode", "GITHUB_APP"),
					resource.TestCheckResourceAttr(name, "github_repository_full_name", "acme/analytics"),
					resource.TestCheckResourceAttr(name, "uri", "git@github.com:acme/analytics.git"),
					resource.TestCheckNoResourceAttr(name, "deploy_key"),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateId:     "ws-1",
				ImportStateVerify: true,
			},
			{
				// Back to the deploy key, with the same repository: no clone.
				Config: config(`deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }`),
				Check: resource.TestCheckResourceAttr(name, "mode", "SSH_DEPLOY_KEY"),
			},
			{
				// Move the current repository to the App: the ids stay unset.
				Config: config(`github_app = {}`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "mode", "GITHUB_APP"),
					resource.TestCheckNoResourceAttr(name, "github_app.installation_id"),
				),
			},
			{
				// Moved back to the deploy key in Paradime: the plan moves it to the App again.
				PreConfig: func() { api.do(func() { api.git("ws-1").Mode = client.GitModeDeployKey }) },
				Config:    config(`github_app = {}`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr(name, "mode", "GITHUB_APP"),
			},
			{
				// The GitLab connection's project.
				Config: config(`gitlab_app = {
    base_url   = "https://gitlab.com"
    project_id = "3003"
  }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "mode", "GITLAB_APP"),
					resource.TestCheckResourceAttr(name, "git_provider", "GITLAB"),
					resource.TestCheckResourceAttr(name, "gitlab_project_path", "acme/analytics"),
					resource.TestCheckResourceAttr(name, "gitlab_app.base_url", "https://gitlab.com"),
				),
			},
			{
				// Paradime doesn't return the base URL.
				ResourceName:            name,
				ImportState:             true,
				ImportStateId:           "ws-1",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"gitlab_app.base_url"},
			},
		},
	})
}

func TestGitRepositoryValidation(t *testing.T) {
	api := newFakeAPI(t)
	for name, tc := range map[string]struct{ body, want string }{
		"https": {`deploy_key = {
    provider = "GITHUB"
    uri      = "https://github.com/acme/analytics.git"
  }`, `must be an SSH git URI`},
		"provider": {`deploy_key = {
    provider = "github"
    uri      = "git@github.com:acme/analytics.git"
  }`, `value must be one of`},
		"outside the repository": {`deploy_key = {
    provider        = "GITHUB"
    uri             = "git@github.com:acme/analytics.git"
    dbt_project_dir = "dbt/../../x"
  }`, `not a folder inside the repository`},
		"none":         {``, `Set one of .deploy_key., .github_app. and .gitlab_app.`},
		"two":          {"deploy_key = {\n provider = \"GITHUB\"\n uri = \"git@github.com:a/b.git\"\n }\n github_app = {}", `Invalid Attribute Combination`},
		"one id":       {`github_app = { installation_id = "1001" }`, `Set both .installation_id. and .repository_id.`},
		"not numeric":  {`github_app = { installation_id = "x", repository_id = "1" }`, `must be a numeric id`},
		"gitlab blank": {`gitlab_app = { project_id = "3003" }`, `Set both .base_url. and .project_id.`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactories,
				Steps: []resource.TestStep{{
					Config:      api.providerConfig() + "resource \"paradime_git_repository\" \"this\" {\n" + tc.body + "\n}\n",
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
	if api.requests["adminConnectGitRepository"] != 0 {
		t.Errorf("connectGitRepository was called")
	}
}

func TestGitInNewWorkspace(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	api.authorize("git@github.com:acme/analytics.git", "ssh-rsa AAAAFAKE1 ssh@paradime.io-ws-new-1")
	config := api.providerConfig() + `
resource "paradime_workspace" "new" {
  name = "Analytics EU"
}

resource "paradime_git_deploy_key" "this" {
  workspace_uid = paradime_workspace.new.id
}

resource "paradime_git_repository" "this" {
  workspace_uid = paradime_workspace.new.id
  deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }
  depends_on = [paradime_git_deploy_key.this]
}

data "paradime_setup_status" "new" {
  workspace_uid = paradime_git_repository.this.id
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("paradime_git_deploy_key.this", "id", "ws-new-1"),
					resource.TestCheckResourceAttr("paradime_git_deploy_key.this", "public_key", "ssh-rsa AAAAFAKE1 ssh@paradime.io-ws-new-1"),
					resource.TestCheckResourceAttr("paradime_git_repository.this", "id", "ws-new-1"),
					resource.TestCheckResourceAttr("paradime_git_repository.this", "state", "CONNECTED"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.new", "steps.0.step", "GIT_REPOSITORY"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.new", "steps.0.status", "DONE"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.new", "products.bolt.missing.#", "1"),
					resource.TestCheckResourceAttr("data.paradime_setup_status.new", "products.bolt.missing.0", "SCHEDULER_CONNECTION"),
					func(*terraform.State) error {
						api.do(func() {
							if api.git("ws-1").URI != nil || api.git("ws-new-1").URI == nil {
								t.Errorf("connected in the wrong workspace")
							}
						})
						return nil
					},
				),
			},
			{
				ResourceName:      "paradime_git_repository.this",
				ImportState:       true,
				ImportStateId:     "ws-new-1",
				ImportStateVerify: true,
			},
			{
				ResourceName:      "paradime_git_deploy_key.this",
				ImportState:       true,
				ImportStateId:     "ws-new-1",
				ImportStateVerify: true,
			},
			{
				// The workspace was deleted out of band: everything in it is gone, and is
				// created again.
				PreConfig: func() {
					api.do(func() { api.workspaces["ws-new-1"].Deleted = true })
					api.authorize("git@github.com:acme/analytics.git", "ssh-rsa AAAAFAKE2 ssh@paradime.io-ws-new-2")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("paradime_git_deploy_key.this", plancheck.ResourceActionCreate),
					plancheck.ExpectResourceAction("paradime_git_repository.this", plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr("paradime_git_repository.this", "id", "ws-new-2"),
			},
		},
	})
}

func TestGitImportBlocks(t *testing.T) {
	fastGitJobs(t)
	api := newFakeAPI(t)
	api.do(func() {
		g := api.git("ws-1")
		g.Key, g.URI, g.Provider, g.Status, g.Origin = "ssh-rsa KEY", ptr("git@github.com:acme/analytics.git"), ptr("GITHUB"), "VERIFIED", "git@github.com:acme/analytics.git"
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Import blocks came in Terraform 1.5; plan-time import checks in the test framework need 1.5 too.
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_5_0)},
		Steps: []resource.TestStep{{
			// Imported by the provider's workspace with workspace_uid set to it: no replace.
			Config: api.providerConfig() + `
import {
  to = paradime_git_repository.this
  id = "ws-1"
}

import {
  to = paradime_git_deploy_key.this
  id = "ws-1"
}

resource "paradime_git_deploy_key" "this" {
  workspace_uid = "ws-1"
}

resource "paradime_git_repository" "this" {
  workspace_uid = "ws-1"
  deploy_key = {
    provider = "GITHUB"
    uri      = "git@github.com:acme/analytics.git"
  }
}
`,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("paradime_git_repository.this", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("paradime_git_deploy_key.this", plancheck.ResourceActionUpdate),
			}},
			Check: resource.TestCheckResourceAttr("paradime_git_deploy_key.this", "public_key", "ssh-rsa KEY"),
		}},
	})
}
