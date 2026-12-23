package policy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

func (e *env) assertCancelled(t *testing.T, task gen.Task, id, want string, pub *recPub) {
	t.Helper()
	if e.label(t, task.ID) != "review" {
		t.Fatal("task moved")
	}
	if got := outcome(t, e, id); got != autonomy.OutcomeSkipped {
		t.Fatalf("outcome = %s", got)
	}
	d, _ := e.q.GetAutonomyDecision(context.Background(), id)
	if d.Note == nil || !strings.Contains(*d.Note, want) {
		t.Fatalf("note = %v, want %q", d.Note, want)
	}
	if !pub.has(wsevent.TypeTaskAutonomyAsked) {
		t.Fatal("no asked event")
	}
}

func TestRecheckGateSetToAsk(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	task, d := pendingTask(t, e)
	e.setMode(t, "review", "ask")
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	e.assertCancelled(t, task, d.ID, "Always ask", pub)
}

func TestRecheckTaskAlwaysAsk(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	task, d := pendingTask(t, e)
	if _, err := e.q.SetTaskAlwaysAsk(context.Background(), gen.SetTaskAlwaysAskParams{AlwaysAsk: 1, ID: task.ID}); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	e.assertCancelled(t, task, d.ID, "Always ask", pub)
}

func TestRecheckNewAskRule(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	task, d := pendingTask(t, e)
	tt := "bug"
	if _, err := e.db.Exec("UPDATE tasks SET type = ? WHERE id = ?", tt, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.CreateAskRule(context.Background(), gen.CreateAskRuleParams{
		ID: uuid.NewString(), WorkflowID: e.wfID, PathGlobs: `[]`, TaskType: &tt, CreatedBy: "me", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	e.assertCancelled(t, task, d.ID, "ask rule matched", pub)
}

func (e *env) comment(t *testing.T, taskID string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := e.q.CreateTaskReviewComment(context.Background(), gen.CreateTaskReviewCommentParams{
		ID: id, TaskID: taskID, FilePath: "a.go", Side: "new", StartLine: 1, EndLine: 1, Body: "hm",
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRecheckNewReviewComment(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	task, d := pendingTask(t, e)
	e.comment(t, task.ID)
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	e.assertCancelled(t, task, d.ID, "review comment", pub)
}

func TestRecheckOldOrResolvedCommentDoesNotBlock(t *testing.T) {
	e := setup(t)
	e.wire(t)
	e.setHold(t, "review", 600)
	task := e.task(t, "review")
	old := e.comment(t, task.ID)
	if _, err := e.db.Exec("UPDATE task_review_comments SET created_at = datetime('now','-1 hour') WHERE id = ?", old); err != nil {
		t.Fatal(err)
	}
	e.rec.Handle(context.Background(), task.ID, "review")
	d, _ := e.decision(t, task, "review")
	res := e.comment(t, task.ID)
	if _, err := e.db.Exec("UPDATE task_review_comments SET status = 'resolved' WHERE id = ?", res); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	if outcome(t, e, d.ID) != autonomy.OutcomeApproved {
		t.Fatal("not approved")
	}
}

func TestRecheckEvaluationErrorFailsSafe(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	task, d := pendingTask(t, e)
	if _, err := e.db.Exec("UPDATE workflow_labels SET autonomy_ask_on = 'not json' WHERE id = ?", e.labels["review"].ID); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	e.assertCancelled(t, task, d.ID, "could not re-check", pub)
}

func TestRecheckUnchangedStillApproves(t *testing.T) {
	e := setup(t)
	e.wire(t)
	task, d := pendingTask(t, e)
	e.makeDue(t, d.ID)
	e.rec.Sweep(context.Background())
	if e.label(t, task.ID) == "review" || outcome(t, e, d.ID) != autonomy.OutcomeApproved {
		t.Fatal("not approved")
	}
}

func TestRecheckHoldWins(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	ctx := context.Background()
	task, d := pendingTask(t, e)
	actor := "me"
	now := time.Now().UTC()
	if n, err := e.q.HoldPendingAutonomy(ctx, gen.HoldPendingAutonomyParams{OutcomeAt: &now, OutcomeActor: &actor, TaskID: task.ID, Label: "review"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e.rec.cancelPending(ctx, d, task, "x", nil, false)
	if outcome(t, e, d.ID) != autonomy.OutcomeHeld || pub.has(wsevent.TypeTaskAutonomyAsked) {
		t.Fatal("cancel overwrote a hold")
	}
}

func TestRecheckPendingCancelsBeforeDue(t *testing.T) {
	e := setup(t)
	_, pub := e.wire(t)
	ctx := context.Background()
	task, d := pendingTask(t, e)
	other, od := func() (gen.Task, gen.AutonomyDecision) {
		tk := e.task(t, "review")
		e.rec.Handle(ctx, tk.ID, "review")
		dd, _ := e.decision(t, tk, "review")
		return tk, dd
	}()
	if _, err := e.q.SetTaskAlwaysAsk(ctx, gen.SetTaskAlwaysAskParams{AlwaysAsk: 1, ID: task.ID}); err != nil {
		t.Fatal(err)
	}
	e.rec.recheckPending(ctx, "")
	e.assertCancelled(t, task, d.ID, "Always ask", pub)
	if outcome(t, e, od.ID) != autonomy.OutcomePending || e.label(t, other.ID) != "review" {
		t.Fatal("unaffected task changed")
	}
	if !pub.has(wsevent.TypeTaskUpdated) {
		t.Fatal("no task.updated")
	}
}
