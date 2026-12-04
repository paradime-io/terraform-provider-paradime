package client

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCleanJobReason(t *testing.T) {
	reason := "\nCloning into '/workplace/repository-ws'...\nOpenSSH_9.2p1 Debian\r\ndebug1: Reading configuration data /etc/ssh/ssh_config\r\n" +
		"debug2: resolving \"github.com\" port 22\r\ndebug3: send packet: type 50\r\n" +
		"git@github.com: Permission denied (publickey).\r\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.\n"
	want := "Cloning into '/workplace/repository-ws'...\nOpenSSH_9.2p1 Debian\ngit@github.com: Permission denied (publickey).\n" +
		"fatal: Could not read from remote repository.\nPlease make sure you have the correct access rights\nand the repository exists."
	if got := CleanJobReason(reason); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := CleanJobReason("debug1: only debug\n"); got != "debug1: only debug" {
		t.Errorf("a reason of debug lines alone is kept: got %q", got)
	}
}

func TestWaitForJob(t *testing.T) {
	srv, calls := serve(t,
		reply(200, `{"data":{"adminJob":{"id":"j1","kind":"CONNECT_GIT_REPOSITORY","status":"RUNNING","failure":null}}}`),
		reply(200, `{"data":{"adminJob":{"id":"j1","kind":"CONNECT_GIT_REPOSITORY","status":"FAILED","failure":{"code":"CONNECTION_TEST_FAILED","reason":"debug1: x\nPermission denied (publickey)."}}}}`),
	)
	c, slept := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-1"})
	job, err := c.WaitForJob(context.Background(), "ws-2", &Job{ID: "j1", Status: JobRunning}, 3*time.Second)
	if !HasCode(err, CodeConnectionTestFailed) || err.Error() != "CONNECTION_TEST_FAILED: Permission denied (publickey)." {
		t.Fatalf("err = %v", err)
	}
	if job.Status != JobFailed {
		t.Errorf("status = %s", job.Status)
	}
	if !reflect.DeepEqual(*slept, []time.Duration{3 * time.Second, 3 * time.Second}) {
		t.Errorf("slept %v", *slept)
	}
	for _, call := range *calls {
		if call.header.Get(WorkspaceHeader) != "ws-2" || call.variables["jobId"] != "j1" {
			t.Errorf("request: header %q, variables %v", call.header.Get(WorkspaceHeader), call.variables)
		}
	}
}

func TestWaitForFinishedJob(t *testing.T) {
	c, _ := newClient(t, Config{Endpoint: "http://unused", APISecret: "prdm_wsp_tok"})
	job, err := c.WaitForJob(context.Background(), "", &Job{ID: "j1", Status: JobSucceeded}, time.Second)
	if err != nil || job.ID != "j1" {
		t.Fatalf("job %v, err %v", job, err)
	}
	if err := (&Job{ID: "j2", Status: JobFailed}).Err(); !HasCode(err, CodeInternal) {
		t.Errorf("a failure with no reason: %v", err)
	}
}

func TestConnectGitRepositoryInput(t *testing.T) {
	dir := "dbt"
	for name, tc := range map[string]struct {
		connection GitConnection
		want       map[string]any
	}{
		"deploy key": {
			GitConnection{DeployKey: &DeployKeyConnection{Provider: GitProviderGitHub, URI: "git@github.com:acme/a.git", DbtProjectDir: &dir, Force: true}},
			map[string]any{"deployKey": map[string]any{"provider": "GITHUB", "uri": "git@github.com:acme/a.git", "dbtProjectDir": "dbt", "validate": true, "force": true}},
		},
		"github app": {
			GitConnection{GitHubApp: &GitHubAppConnection{InstallationID: "1", RepositoryID: "2"}},
			map[string]any{"githubApp": map[string]any{"installationId": "1", "repositoryId": "2"}},
		},
		"move to the gitlab app": {
			GitConnection{GitLabApp: &GitLabAppConnection{}},
			map[string]any{"gitlabApp": map[string]any{}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, calls := serve(t, reply(200, `{"data":{"connectGitRepository":{"gitRepository":{"mode":"SSH_DEPLOY_KEY","state":"CONNECTED","uri":"u"},"job":null}}}`))
			c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_wsp_tok"})
			repo, job, err := c.ConnectGitRepository(context.Background(), "", tc.connection)
			if err != nil || job != nil || !repo.IsConnected() {
				t.Fatalf("repo %v, job %v, err %v", repo, job, err)
			}
			input, _ := (*calls)[0].variables["input"].(map[string]any)
			if !reflect.DeepEqual(input["connection"], tc.want) {
				t.Errorf("connection = %v, want %v", input["connection"], tc.want)
			}
		})
	}
}

func TestGitReadsSendNoWorkspaceHeader(t *testing.T) {
	srv, calls := serve(t,
		reply(200, `{"data":{"workspace":{"gitRepository":{"deployKey":{"publicKey":"ssh-rsa AAA"}}}}}`),
		reply(200, `{"data":{"workspace":{"gitRepository":{"deployKey":null}}}}`),
		reply(200, `{"data":{"workspace":{"setupStatus":{"isComplete":true,"steps":[],"products":{"codeIde":{"status":"DONE","missing":[],"missingSuggested":[]}}}}}}`),
	)
	c, _ := newClient(t, Config{Endpoint: srv.URL, APISecret: "prdm_cmp_tok", WorkspaceUID: "ws-default"})
	ctx := context.Background()
	if key, err := c.GetGitDeployKey(ctx, "ws-2"); err != nil || key != "ssh-rsa AAA" {
		t.Fatalf("key %q, err %v", key, err)
	}
	if key, err := c.GetGitDeployKey(ctx, ""); err != nil || key != "" {
		t.Fatalf("no key: %q, err %v", key, err)
	}
	if status, err := c.GetSetupStatus(ctx, ""); err != nil || !status.IsComplete || status.Products.CodeIDE.Status != "DONE" {
		t.Fatalf("status %v, err %v", status, err)
	}
	for i, want := range []string{"ws-2", "ws-default", "ws-default"} {
		call := (*calls)[i]
		if call.header.Get(WorkspaceHeader) != "" || call.variables["workspaceUid"] != want {
			t.Errorf("request %d: header %q, workspaceUid %v", i, call.header.Get(WorkspaceHeader), call.variables["workspaceUid"])
		}
	}
	if !strings.Contains((*calls)[0].query, "deployKey") {
		t.Errorf("the deploy key query reads no deployKey")
	}
}
