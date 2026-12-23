package automerge_test

import (
	"context"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/automerge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// moveToReview puts the setup task on the review gate.
func moveToReview(t *testing.T, db *storage.DB, q *gen.Queries, task gen.Task) gen.Task {
	t.Helper()
	if _, err := db.SQL().Exec(`UPDATE tasks SET label = 'review' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	task, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func reject(t *testing.T, db *storage.DB, q *gen.Queries, taskID string) {
	t.Helper()
	engine := workflow.New(db.SQL(), nil)
	if err := engine.Transition(context.Background(), taskID, "work", workflow.TriggerHuman, "alice", "changes please"); err != nil {
		t.Fatal(err)
	}
}

func TestStage_GateWaitsThenApprovalMerges(t *testing.T) {
	db, q, task, repo := setup(t)
	ctx := context.Background()
	task = moveToReview(t, db, q, task)
	engine := workflow.New(db.SQL(), nil)
	ff := &fakeForge{head: openHead(), checks: green()}
	src := automerge.ForgeSource{Forge: ff, RepoName: "o/r"}

	d, err := automerge.Reconcile(ctx, q, engine, nil, src, nil, task, repo, openHead())
	if err != nil || d.Eligible || d.Reason != automerge.ReasonAwaitingApproval {
		t.Fatalf("d=%+v err=%v", d, err)
	}
	row, _ := q.GetTaskAutoMerge(ctx, task.ID)
	if row.State != automerge.StateWaiting || row.Reason != automerge.ReasonAwaitingApproval {
		t.Fatalf("row=%+v", row)
	}
	if n, _, _ := outbox(t, db, task.ID); n != 0 {
		t.Fatal("must not enqueue at a gate")
	}
	if err := automerge.Merge(ctx, q, nil, ff, "o/r", task, repo); err != nil || len(ff.merges) != 0 {
		t.Fatalf("err=%v merges=%v", err, ff.merges)
	}

	if _, err := engine.Approve(ctx, task.ID, workflow.ApproveOptions{Actor: "alice", ExpectedFrom: "review"}); err != nil {
		t.Fatal(err)
	}
	task, _ = q.GetTask(ctx, task.ID)
	d, err = automerge.Reconcile(ctx, q, engine, nil, src, nil, task, repo, openHead())
	if err != nil || !d.Eligible {
		t.Fatalf("after approve d=%+v err=%v", d, err)
	}
	if n, _, _ := outbox(t, db, task.ID); n != 1 {
		t.Fatal("approved task should enqueue")
	}
	if err := automerge.Merge(ctx, q, nil, ff, "o/r", task, repo); err != nil || len(ff.merges) != 1 {
		t.Fatalf("err=%v merges=%v", err, ff.merges)
	}
}

func TestStage_RejectedDoesNotMerge(t *testing.T) {
	db, q, task, repo := setup(t)
	ctx := context.Background()
	task = moveToReview(t, db, q, task)
	reject(t, db, q, task.ID)
	task, _ = q.GetTask(ctx, task.ID)
	engine := workflow.New(db.SQL(), nil)
	ff := &fakeForge{head: openHead(), checks: green()}
	d, err := automerge.Reconcile(ctx, q, engine, nil, automerge.ForgeSource{Forge: ff, RepoName: "o/r"}, nil, task, repo, openHead())
	if err != nil || d.Eligible || d.Reason != automerge.ReasonRejected {
		t.Fatalf("d=%+v err=%v", d, err)
	}
	if err := automerge.Merge(ctx, q, nil, ff, "o/r", task, repo); err != nil || len(ff.merges) != 0 {
		t.Fatalf("err=%v merges=%v", err, ff.merges)
	}
}

func TestStage_RejectBetweenEnqueueAndMerge(t *testing.T) {
	db, q, task, repo := setup(t)
	ctx := context.Background()
	task = moveToReview(t, db, q, task)
	engine := workflow.New(db.SQL(), nil)
	if _, err := engine.Approve(ctx, task.ID, workflow.ApproveOptions{Actor: "alice"}); err != nil {
		t.Fatal(err)
	}
	task, _ = q.GetTask(ctx, task.ID)
	ff := &fakeForge{head: openHead(), checks: green()}
	d, err := automerge.Reconcile(ctx, q, engine, nil, automerge.ForgeSource{Forge: ff, RepoName: "o/r"}, nil, task, repo, openHead())
	if err != nil || !d.Eligible {
		t.Fatalf("d=%+v err=%v", d, err)
	}
	// Someone sends it back to a gate, then rejects: the queued merge must not go through.
	if _, err := db.SQL().Exec(`UPDATE tasks SET label = 'review' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	reject(t, db, q, task.ID)
	if err := automerge.Merge(ctx, q, nil, ff, "o/r", task, repo); err != nil || len(ff.merges) != 0 {
		t.Fatalf("err=%v merges=%v", err, ff.merges)
	}

	// Window inside Merge: the reject lands while reviews are being fetched.
	db2, q2, task2, repo2 := setup(t)
	task2 = moveToReview(t, db2, q2, task2)
	e2 := workflow.New(db2.SQL(), nil)
	if _, err := e2.Approve(ctx, task2.ID, workflow.ApproveOptions{Actor: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.SQL().Exec(`UPDATE tasks SET label = 'review' WHERE id = ?`, task2.ID); err != nil {
		t.Fatal(err)
	}
	ff2 := &fakeForge{head: openHead(), checks: green()}
	repo2.AutoMergeWithoutApproval = 1
	if _, err := db2.SQL().Exec(`UPDATE repos SET auto_merge_without_approval = 1 WHERE id = ?`, repo2.ID); err != nil {
		t.Fatal(err)
	}
	ff2.onReviews = func() { reject(t, db2, q2, task2.ID) }
	stale, _ := q2.GetTask(ctx, task2.ID)
	if err := automerge.Merge(ctx, q2, nil, ff2, "o/r", stale, repo2); err != nil || len(ff2.merges) != 0 {
		t.Fatalf("err=%v merges=%v", err, ff2.merges)
	}
	row, _ := q2.GetTaskAutoMerge(ctx, task2.ID)
	if row.Reason != automerge.ReasonRejected {
		t.Fatalf("row=%+v", row)
	}
}

func TestStage_OptInMergesAtGateButNotAfterRejection(t *testing.T) {
	db, q, task, repo := setup(t)
	ctx := context.Background()
	if _, err := db.SQL().Exec(`UPDATE repos SET auto_merge_without_approval = 1 WHERE id = ?`, repo.ID); err != nil {
		t.Fatal(err)
	}
	repo, _ = q.GetRepo(ctx, repo.ID)
	task = moveToReview(t, db, q, task)
	engine := workflow.New(db.SQL(), nil)
	ff := &fakeForge{head: openHead(), checks: green()}
	src := automerge.ForgeSource{Forge: ff, RepoName: "o/r"}
	if d, err := automerge.Reconcile(ctx, q, engine, nil, src, nil, task, repo, openHead()); err != nil || !d.Eligible {
		t.Fatalf("opt-in at gate d=%+v err=%v", d, err)
	}
	reject(t, db, q, task.ID)
	task, _ = q.GetTask(ctx, task.ID)
	if d, err := automerge.Reconcile(ctx, q, engine, nil, src, nil, task, repo, openHead()); err != nil || d.Eligible || d.Reason != automerge.ReasonRejected {
		t.Fatalf("after reject d=%+v err=%v", d, err)
	}
}

func TestClassifyStage(t *testing.T) {
	lbl := func(n string, terminal int64) gen.WorkflowLabel {
		return gen.WorkflowLabel{Name: n, IsTerminal: terminal}
	}
	pth := func(s string) *string { return &s }
	labels := []gen.WorkflowLabel{lbl("work", 0), lbl("testing", 0), lbl("review", 0), lbl("done", 1)}
	trans := []gen.WorkflowTransition{
		{FromLabel: "work", ToLabel: "testing", TriggerType: "agent"},
		{FromLabel: "testing", ToLabel: "review", TriggerType: "agent"},
		{FromLabel: "review", ToLabel: "done", TriggerType: "human", Path: pth("success")},
		{FromLabel: "review", ToLabel: "work", TriggerType: "human", Path: pth("failure")},
	}
	row := func(from *string, to, trig, actor string) gen.TaskLabelHistory {
		return gen.TaskLabelHistory{FromLabel: from, ToLabel: to, Trigger: trig, ActorID: &actor}
	}
	rev, work, test := "review", "work", "testing"
	cases := []struct {
		name    string
		current string
		hist    []gen.TaskLabelHistory
		kind    automerge.StageKind
		open    bool
	}{
		{"gate", "review", nil, automerge.StageGate, false},
		{"terminal", "done", nil, automerge.StageReady, false},
		{"working", "work", nil, automerge.StageWorking, false},
		{"unknown label", "nope", nil, automerge.StageUnknown, false},
		{"rejected", "testing", []gen.TaskLabelHistory{row(&rev, "work", "human", "alice"), row(&work, "testing", "agent", "a")}, automerge.StageWorking, true},
		{"rejected then back at review", "review", []gen.TaskLabelHistory{row(&rev, "work", "human", "alice"), row(&work, "testing", "agent", "a"), row(&test, "review", "agent", "a")}, automerge.StageGate, false},
		{"approved", "done", []gen.TaskLabelHistory{row(&rev, "done", "human", "alice")}, automerge.StageReady, false},
		{"auto-merge row ignored", "review", []gen.TaskLabelHistory{row(&rev, "review", "human", workflow.ActorAutoMerge)}, automerge.StageGate, false},
		{"feedback sync is not a decision", "work", []gen.TaskLabelHistory{row(&rev, "work", "human", workflow.ActorPRFeedbackSync)}, automerge.StageWorking, false},
		{"rejected then approved", "done", []gen.TaskLabelHistory{row(&rev, "work", "human", "alice"), row(&test, "review", "agent", "a"), row(&rev, "done", "human", "alice")}, automerge.StageReady, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := automerge.ClassifyStage(labels, trans, tc.hist, tc.current)
			if got.Kind != tc.kind || got.OpenRejection != tc.open {
				t.Fatalf("got %+v want kind=%q open=%v", got, tc.kind, tc.open)
			}
		})
	}

	// A workflow with no human gates: terminal is ready, an agent label is working.
	agentOnly := []gen.WorkflowTransition{{FromLabel: "work", ToLabel: "done", TriggerType: "agent"}}
	if k := automerge.ClassifyStage(labels, agentOnly, nil, "done").Kind; k != automerge.StageReady {
		t.Fatalf("no-gate terminal = %q", k)
	}
	if k := automerge.ClassifyStage(labels, agentOnly, nil, "work").Kind; k != automerge.StageWorking {
		t.Fatalf("no-gate work = %q", k)
	}
}

func TestPrecheck_StageBlocks(t *testing.T) {
	cases := []struct {
		name   string
		mut    func(*automerge.Input)
		reason string
	}{
		{"gate", func(in *automerge.Input) { in.Stage.Kind = automerge.StageGate }, automerge.ReasonAwaitingApproval},
		{"gate opt-in", func(in *automerge.Input) { in.Stage.Kind = automerge.StageGate; in.Repo.AutoMergeWithoutApproval = 1 }, ""},
		{"working", func(in *automerge.Input) { in.Stage.Kind = automerge.StageWorking }, automerge.ReasonInProgress},
		{"unknown", func(in *automerge.Input) { in.Stage = automerge.StageFacts{} }, automerge.ReasonInProgress},
		{"rejected ignores opt-in", func(in *automerge.Input) {
			in.Stage = automerge.StageFacts{Kind: automerge.StageGate, OpenRejection: true}
			in.Repo.AutoMergeWithoutApproval = 1
		}, automerge.ReasonRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput()
			tc.mut(&in)
			if d := automerge.Precheck(in); d.Reason != tc.reason {
				t.Fatalf("d=%+v want %q", d, tc.reason)
			}
		})
	}
}
