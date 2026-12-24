package workflow

import (
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// SuccessReachable returns the labels reachable from `from` (excluding `from`
// unless a cycle leads back) following only success routes: human transitions
// with path "success"/"either", and non-human transitions with path
// nil/"success"/"either". Human transitions with a nil or "failure" path are
// not forward. It is cycle-safe.
func SuccessReachable(transitions []gen.WorkflowTransition, from string) map[string]bool {
	seen := map[string]bool{}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, t := range transitions {
			if t.FromLabel != cur || seen[t.ToLabel] {
				continue
			}
			var path string
			if t.Path != nil {
				path = *t.Path
			}
			ok := false
			if t.TriggerType == "human" {
				ok = path == "success" || path == "either"
			} else {
				ok = t.Path == nil || path == "success" || path == "either"
			}
			if ok {
				seen[t.ToLabel] = true
				queue = append(queue, t.ToLabel)
			}
		}
	}
	return seen
}

// PRStillWanted reports whether a create_pr effect for task should still run,
// and a reason for logging when it should not.
//
// "Forward" is decided from the workflow, not column order: the task is wanted
// if it is on the create_pr label or on a label reachable from it along
// success/approve routes (approve to a terminal label, auto-approve, agent
// success chains). Sent back to work, moved along a failure route, archived,
// merged/closed PR, review-only source, or an edited workflow with no create_pr
// label all mean "not wanted". There is no cancel concept on tasks: a deleted
// task is dropped by the caller (sql.ErrNoRows) and a cancel-like label is
// simply not on a success route.
//
// It deliberately does not short-circuit on git_state "pr_open": the effect
// also pushes rework commits onto an existing PR, and CreatePR is idempotent
// (it reuses the branch's PR), so retries never make a second PR.
func PRStillWanted(task gen.Task, labels []gen.WorkflowLabel, transitions []gen.WorkflowTransition) (bool, string) {
	if task.Archived != 0 {
		return false, "archived"
	}
	if forge.IsReviewSource(task.Source) {
		return false, "review-only source"
	}
	if task.GitState == "pr_merged" || task.GitState == "pr_closed" {
		return false, "pr merged or closed"
	}
	prLabel := ""
	for _, l := range labels {
		if l.CreatePr != 0 {
			prLabel = l.Name
			break
		}
	}
	if prLabel == "" {
		return false, "workflow has no create_pr label"
	}
	if task.Label == prLabel || SuccessReachable(transitions, prLabel)[task.Label] {
		return true, ""
	}
	return false, "task moved off the success route"
}
