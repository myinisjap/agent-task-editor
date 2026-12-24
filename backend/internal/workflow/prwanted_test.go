package workflow_test

import (
	"context"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

func TestSuccessReachable_CycleAndPaths(t *testing.T) {
	tr := []gen.WorkflowTransition{
		{FromLabel: "a", ToLabel: "b", TriggerType: "human", Path: strp("success")},
		{FromLabel: "b", ToLabel: "a", TriggerType: "agent"},
		{FromLabel: "b", ToLabel: "c", TriggerType: "human", Path: strp("failure")},
		{FromLabel: "b", ToLabel: "d", TriggerType: "human"},
		{FromLabel: "b", ToLabel: "e", TriggerType: "both", Path: strp("either")},
		{FromLabel: "b", ToLabel: "f", TriggerType: "agent", Path: strp("failure")},
	}
	got := workflow.SuccessReachable(tr, "a")
	for _, want := range []string{"a", "b", "e"} {
		if !got[want] {
			t.Errorf("%s should be reachable", want)
		}
	}
	for _, no := range []string{"c", "d", "f"} {
		if got[no] {
			t.Errorf("%s should not be reachable", no)
		}
	}
}

func TestPRStillWanted_DefaultWorkflow(t *testing.T) {
	db := setupTestDB(t)
	wfID := defaultWorkflowID(t, db)
	markCreatePR(t, db, wfID, "review")
	q := gen.New(db.SQL())
	ctx := context.Background()
	labels, _ := q.ListWorkflowLabels(ctx, wfID)
	trans, _ := q.ListWorkflowTransitions(ctx, wfID)
	var terminal string
	for _, l := range labels {
		if l.IsTerminal != 0 {
			terminal = l.Name
		}
	}
	cases := []struct {
		name string
		task gen.Task
		want bool
	}{
		{"on create_pr label", gen.Task{Label: "review"}, true},
		{"approved to terminal", gen.Task{Label: terminal}, true},
		{"sent back to work", gen.Task{Label: "work"}, false},
		{"archived", gen.Task{Label: "review", Archived: 1}, false},
		{"merged", gen.Task{Label: "review", GitState: "pr_merged"}, false},
		{"closed", gen.Task{Label: terminal, GitState: "pr_closed"}, false},
		{"open pr still wanted", gen.Task{Label: "review", GitState: "pr_open"}, true},
	}
	for _, c := range cases {
		if got, _ := workflow.PRStillWanted(c.task, labels, trans); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	// No create_pr label in the workflow.
	if got, _ := workflow.PRStillWanted(gen.Task{Label: "review"}, nil, trans); got {
		t.Error("no create_pr label must mean not wanted")
	}
}
