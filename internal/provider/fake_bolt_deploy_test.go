package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's schedule deploys, after deploy_bolt_schedules in business_logic/external_api/
// admin/bolt.py and _get_full_schedule_config in core/schedule/deploy_schedules.py in the
// backend. A deploy reads the YAML schedules from the deployment branch, and deploys them
// with the schedules created in the UI or through the API. With no repository connected
// there is no YAML to read, and only those deploy.

type fakeDeploys struct {
	jobs map[string]*fakeDeployJob
	// yamlError fails a deploy with VALIDATION_FAILED; scheduleErrors leaves schedules out
	// of a deploy that succeeds, with why.
	yamlError      string
	scheduleErrors map[string]string
	// deployHangs keeps deploy jobs running.
	deployHangs bool
}

type fakeDeployJob struct {
	job    *fakeJob
	result map[string]any
}

func init() {
	// Before the other handlers: this one answers adminJob for deploy jobs.
	fakeWorkspaceHandlers = append([]func(*fakeAPI, *fakeWorkspace, string, map[string]any) (any, *fakeError, bool){(*fakeAPI).handleBoltDeploys}, fakeWorkspaceHandlers...)
}

func deploysOf(ws *fakeWorkspace) *fakeDeploys {
	return extState(ws, "bolt-deploys", func() *fakeDeploys {
		return &fakeDeploys{jobs: map[string]*fakeDeployJob{}, scheduleErrors: map[string]string{}}
	})
}

func (f *fakeAPI) handleBoltDeploys(ws *fakeWorkspace, op string, variables map[string]any) (any, *fakeError, bool) {
	r := deploysOf(ws)
	switch op {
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

func (f *fakeAPI) deploy(ws *fakeWorkspace, r *fakeDeploys, variables map[string]any) (*fakeDeployJob, *fakeError) {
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
		if r.yamlError != "" {
			return &fakeError{client.CodeValidationFailed, r.yamlError}
		}
		b := f.seededBolt(ws)
		var slugs []string
		source := map[string]string{}
		if gitOf(ws).Origin != "" {
			for slug := range b.yaml {
				slugs, source[slug] = append(slugs, slug), "YAML"
			}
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
