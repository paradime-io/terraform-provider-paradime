package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's Bolt runs and schedule deploys. Their rules follow
// gql/mutations/external_api/bolt.py, core/schedule/k8.py (run_api_schedule),
// core/schedule/gql.py (get_schedule_run_status) and business_logic/external_api/admin/
// bolt.py and bolt_deploy.py in the backend: only deployed schedules run, a suspended
// schedule or one with a run in progress is refused, and a deploy needs the workspace's
// git repository.
//
// A schedule is deployed when it is defined in YAML, or created through the API in a
// workspace with a clone of its repository.

type fakeRuns struct {
	runs map[int64]*fakeRun
	next int64
	// scripts says how the runs of a schedule go, by slug; the default succeeds.
	scripts map[string]fakeRunScript
	jobs    map[string]*fakeDeployJob
	// yamlError fails a deploy with VALIDATION_FAILED; scheduleErrors leaves schedules out
	// of a deploy that succeeds, with why.
	yamlError      string
	scheduleErrors map[string]string
	// deployHangs keeps deploy jobs running.
	deployHangs bool
}

// fakeRunScript is how a run goes: each read of its status ends one more command.
type fakeRunScript struct {
	// With Fail, the command at index FailAt exits with code 1 and the run ends ERROR.
	Fail   bool
	FailAt int
	// Hang keeps the run going; Broken ends it FAILED with no command, as when its pod
	// could not start.
	Hang, Broken bool
}

type fakeRun struct {
	ID                       int64
	Schedule, Branch, Reason string
	Commands                 []string
	script                   fakeRunScript
	ended                    int
	state                    string
}

type fakeDeployJob struct {
	job    *fakeJob
	result map[string]any
}

func init() {
	// Before the other handlers: this one answers adminJob for deploy jobs.
	fakeWorkspaceHandlers = append([]func(*fakeAPI, *fakeWorkspace, string, map[string]any) (any, *fakeError, bool){(*fakeAPI).handleBoltRuns}, fakeWorkspaceHandlers...)
}

func runsOf(ws *fakeWorkspace) *fakeRuns {
	return extState(ws, "bolt-runs", func() *fakeRuns {
		return &fakeRuns{runs: map[int64]*fakeRun{}, next: 100, scripts: map[string]fakeRunScript{}, jobs: map[string]*fakeDeployJob{}, scheduleErrors: map[string]string{}}
	})
}

// fakeScheduleUUID stands for the uuid Paradime derives from a slug and the workspace.
func fakeScheduleUUID(ws *fakeWorkspace, slug string) string {
	return fmt.Sprintf("uuid-%s-%s", ws.UID, slug)
}

func (f *fakeAPI) handleBoltRuns(ws *fakeWorkspace, op string, variables map[string]any) (any, *fakeError, bool) {
	r := runsOf(ws)
	switch op {
	case "triggerBoltRun":
		run, ferr := f.triggerRun(ws, r, variables)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"triggerBoltRun": map[string]any{"ok": true, "runId": run.ID}}, nil, true
	case "boltRunStatus":
		run := r.runs[fakeInt(variables["runId"])]
		if run == nil {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No Bolt run %v in this workspace.", variables["runId"])}, true
		}
		run.advance()
		return map[string]any{"boltRunStatus": map[string]any{"ok": true, "state": run.state, "commands": run.commandNodes()}}, nil, true
	case "CancelBoltRun":
		run := r.runs[fakeInt(variables["runId"])]
		if run == nil {
			return nil, &fakeError{message: "Schedule run does not exist"}, true
		}
		if run.state == client.BoltRunRunning {
			run.state = client.BoltRunCanceled
		}
		return map[string]any{"cancelBoltRun": map[string]any{"ok": true}}, nil, true
	case "adminDeployBoltSchedules":
		job, ferr := f.deploy(ws, r, variables)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"deployBoltSchedules": map[string]any{"job": job.job.node()}}, nil, true
	case "adminJob", "adminDeployBoltSchedulesJob":
		id, _ := variables["jobId"].(string)
		d := r.jobs[id]
		if d == nil && op == "adminJob" {
			return nil, nil, false
		}
		if d == nil {
			return nil, &fakeError{client.CodeNotFound, "No job with this id in the workspace."}, true
		}
		d.job.poll()
		node := d.job.node()
		node["result"] = nil
		if d.job.status == client.JobSucceeded {
			node["result"] = d.result
		}
		return map[string]any{"adminJob": node}, nil, true
	}
	return nil, nil, false
}

// seededBolt is ws's Bolt state, with ws-1's YAML schedules, as handleBolt seeds them.
func (f *fakeAPI) seededBolt(ws *fakeWorkspace) *fakeBolt {
	b := boltOf(ws)
	if !b.seeded && ws == f.workspaces["ws-1"] {
		for slug := range f.schedules {
			b.yaml[slug] = true
		}
		b.seeded = true
	}
	return b
}

func fakeInt(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return -1
}

// resolveSchedule finds a schedule by slug, or by display name when only one has it, as
// resolve_schedule_slug does.
func (f *fakeAPI) resolveSchedule(ws *fakeWorkspace, given string) (string, *fakeError) {
	b := f.seededBolt(ws)
	if b.yaml[given] || b.schedules[given] != nil {
		return given, nil
	}
	var slugs []string
	for slug, s := range b.schedules {
		if s.Settings["name"] == given {
			slugs = append(slugs, slug)
		}
	}
	sort.Strings(slugs)
	switch len(slugs) {
	case 0:
		return given, nil
	case 1:
		return slugs[0], nil
	}
	return "", &fakeError{message: fmt.Sprintf("%d schedules are named '%s' in this workspace. Use the schedule slug instead: %s", len(slugs), given, strings.Join(slugs, ", "))}
}

func (f *fakeAPI) triggerRun(ws *fakeWorkspace, r *fakeRuns, variables map[string]any) (*fakeRun, *fakeError) {
	given, _ := variables["slug"].(string)
	slug, ferr := f.resolveSchedule(ws, given)
	if ferr != nil {
		return nil, ferr
	}
	var commands []string
	if list, ok := variables["commands"].([]any); ok {
		for _, c := range list {
			command := fmt.Sprint(c)
			fields := strings.Fields(command)
			if len(fields) == 0 || !map[string]bool{"dbt": true, "edr": true, "lightdash": true, "mf": true}[fields[0]] {
				return nil, &fakeError{message: fmt.Sprintf("Invalid command '%s'", command)}
			}
			commands = append(commands, command)
		}
	}
	b := boltOf(ws)
	s := b.schedules[slug]
	deployed := b.yaml[slug] || (s != nil && gitOf(ws).Origin != "")
	if !deployed {
		return nil, &fakeError{message: fmt.Sprintf("Schedule name ('%s') does not exist in database", fakeScheduleUUID(ws, slug))}
	}
	if s != nil && s.Suspended {
		return nil, &fakeError{message: fmt.Sprintf("Schedule '%s' is suspended and cannot be triggered", fakeScheduleUUID(ws, slug))}
	}
	if commands == nil {
		commands = []string{"dbt build"}
		if s != nil {
			commands = nil
			for _, c := range s.Settings["commands"].([]any) {
				commands = append(commands, fmt.Sprint(c))
			}
		}
	}
	r.next++
	run := &fakeRun{ID: r.next, Schedule: slug, Commands: commands, script: r.scripts[slug], state: client.BoltRunRunning}
	run.Branch, _ = variables["branch"].(string)
	run.Reason, _ = variables["reason"].(string)
	for _, other := range r.runs {
		if other.Schedule == slug && other.state == client.BoltRunRunning {
			run.state = client.BoltRunSkipped
			r.runs[run.ID] = run
			return nil, &fakeError{message: "This schedule already has a run in progress"}
		}
	}
	r.runs[run.ID] = run
	return run, nil
}

func (run *fakeRun) advance() {
	if run.state != client.BoltRunRunning || run.script.Hang {
		return
	}
	if run.script.Broken {
		run.state = client.BoltRunFailed
		return
	}
	run.ended++
	switch {
	case run.script.Fail && run.ended-1 == run.script.FailAt:
		run.state = client.BoltRunError
	case run.ended == len(run.Commands):
		run.state = client.BoltRunSuccess
	}
}

func (run *fakeRun) commandNodes() []any {
	nodes := []any{}
	if run.script.Broken {
		return nodes
	}
	for i, command := range run.Commands {
		node := map[string]any{"id": run.ID*100 + int64(i), "command": command, "returnCode": nil, "stdout": "", "stderr": ""}
		switch {
		case i < run.ended:
			node["returnCode"] = 0
			node["stdout"] = fmt.Sprintf("Running with dbt=1.10.0\n%s\nDone.", command)
			if run.script.Fail && i == run.script.FailAt {
				node["returnCode"] = 1
				var lines []string
				for n := 1; n <= 40; n++ {
					lines = append(lines, fmt.Sprintf("log line %d", n))
				}
				node["stdout"] = strings.Join(lines, "\n")
				node["stderr"] = "Database Error in model orders: relation \"raw.orders\" does not exist"
			}
		case i == run.ended && run.state == client.BoltRunRunning:
		default:
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func (f *fakeAPI) deploy(ws *fakeWorkspace, r *fakeRuns, variables map[string]any) (*fakeDeployJob, *fakeError) {
	input, _ := variables["input"].(map[string]any)
	branch := "main"
	if ws.ScheduleBranch != nil {
		branch = *ws.ScheduleBranch
	}
	if given, ok := input["branch"].(string); ok && strings.TrimPrefix(strings.TrimSpace(given), "origin/") != branch {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("Schedules deploy from '%s', not '%s'. Change it with `updateWorkspace(scheduleDeploymentBranch)`.", branch, given)}
	}
	host := f.gitHost()
	host.nextJob++
	d := &fakeDeployJob{job: &fakeJob{ID: fmt.Sprintf("job-%d", host.nextJob), Kind: "DEPLOY_BOLT_SCHEDULES", status: client.JobRunning, polls: fakeJobPolls}}
	if r.deployHangs {
		d.job.polls = 1 << 30
	}
	d.job.finish = func() *fakeError {
		if gitOf(ws).Origin == "" {
			return &fakeError{client.CodeInternal, "The schedules could not be deployed. Contact support if this persists."}
		}
		if r.yamlError != "" {
			return &fakeError{client.CodeValidationFailed, r.yamlError}
		}
		b := f.seededBolt(ws)
		var slugs []string
		source := map[string]string{}
		for slug := range b.yaml {
			slugs, source[slug] = append(slugs, slug), "YAML"
		}
		for slug := range b.schedules {
			slugs, source[slug] = append(slugs, slug), "UI"
		}
		sort.Strings(slugs)
		edges := []any{}
		for _, slug := range slugs {
			var reason any
			if why, ok := r.scheduleErrors[slug]; ok {
				reason = why
			}
			edges = append(edges, map[string]any{"node": map[string]any{"slug": slug, "source": source[slug], "failureReason": reason}})
		}
		d.result = map[string]any{"scheduleParseId": 7, "gitHash": "0a1b2c3", "schedules": fakeConnectionPage(edges)}
		return nil
	}
	r.jobs[d.job.ID] = d
	return d, nil
}
