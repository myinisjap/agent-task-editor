package agent

import (
	"context"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func (f *queueFixture) hardLimitNext(t *testing.T, limit int64) {
	t.Helper()
	if _, err := f.db.SQL().Exec(`UPDATE workflow_labels SET wip_limit = ?, wip_limit_hard = 1 WHERE workflow_id = ? AND name = 'next'`, limit, f.wfID); err != nil {
		t.Fatal(err)
	}
}

// A hard limit of 1 with four tasks sent together admits exactly one run.
func TestWIP_HardLimitCountsInFlightRuns(t *testing.T) {
	f := newQueueFixture(t, 8) // pool not started: runs stay pending
	f.hardLimitNext(t, 1)
	var tasks []gen.Task
	for i := 0; i < 4; i++ {
		tasks = append(tasks, f.task(t, 0))
	}
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		f.disp.sweep(ctx)
		if n := f.runs(t, "pending"); n != 1 {
			t.Fatalf("sweep %d: pending runs = %d, want exactly 1", i, n)
		}
	}
	// The dispatched task must not be blocked by its own run, while the others are.
	for _, tk := range tasks {
		cur, _ := f.q.GetTask(ctx, tk.ID)
		blocked, err := f.disp.checkWIPLimit(ctx, cur)
		if err != nil {
			t.Fatal(err)
		}
		if own := cur.ActiveAgentRunID != nil; blocked == own {
			t.Errorf("task locked=%v but blocked=%v: own run must not block it, others must be blocked", own, blocked)
		}
	}
}

// A task waiting on a human inside the target column still counts.
func TestWIP_HardLimitCountsTasksInColumn(t *testing.T) {
	f := newQueueFixture(t, 4)
	f.hardLimitNext(t, 1)
	occupant := f.task(t, 0)
	if _, err := f.db.SQL().Exec(`UPDATE tasks SET label = 'next' WHERE id = ?`, occupant.ID); err != nil {
		t.Fatal(err)
	}
	f.task(t, 0)
	f.disp.sweep(context.Background())
	if n := f.runs(t, "pending"); n != 0 {
		t.Fatalf("pending = %d, want 0 while the column is full", n)
	}
}

// The block-reason resolver agrees: in-flight runs count, the task's own run does not.
func TestWIP_BlockReasonCountsInFlight(t *testing.T) {
	f := newQueueFixture(t, 4)
	f.hardLimitNext(t, 1)
	a, b := f.task(t, 0), f.task(t, 0)
	run := f.startManual(t, a)
	_ = run
	ctx := context.Background()
	trans, _ := f.q.ListWorkflowTransitions(ctx, f.wfID)
	in, inFlight, err := wipOccupancy(ctx, f.q, trans, f.wfID, "next", b.ID)
	if err != nil || in != 0 || inFlight != 1 {
		t.Fatalf("occupancy for other task = %d/%d err=%v, want 0/1", in, inFlight, err)
	}
	_, inFlight, _ = wipOccupancy(ctx, f.q, trans, f.wfID, "next", a.ID)
	if inFlight != 0 {
		t.Fatalf("own run counted against itself: %d", inFlight)
	}
}
