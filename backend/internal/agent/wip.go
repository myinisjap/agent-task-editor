package agent

import (
	"context"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// wipOccupancy returns how much of a WIP-limited column is taken, split into
// tasks sitting in it (including ones waiting on a human) and in-flight tasks
// elsewhere whose pending/running run would land in it on success. The task
// being dispatched (taskID) is never counted as in-flight, so its own run
// can't block it. Shared by Dispatcher.checkWIPLimit and the block-reason
// resolver so they cannot drift.
//
// Within one sweep each dispatched task's run row is inserted synchronously
// (Dispatcher.startRun) before the next task is checked, so the DB already
// reflects earlier dispatches and no in-memory tally is needed.
func wipOccupancy(ctx context.Context, q *gen.Queries, transitions []gen.WorkflowTransition, workflowID, target, taskID string) (inColumn, inFlight int64, err error) {
	inColumn, err = q.CountTasksByLabel(ctx, gen.CountTasksByLabelParams{WorkflowID: workflowID, Label: target})
	if err != nil {
		return 0, 0, err
	}
	rows, err := q.CountInboundActiveRunsByLabel(ctx, gen.CountInboundActiveRunsByLabelParams{
		WorkflowID: workflowID, Label: target, ID: taskID,
	})
	if err != nil {
		return 0, 0, err
	}
	for _, r := range rows {
		if tgt, ok := workflow.SuccessTarget(transitions, r.Label); ok && tgt == target {
			inFlight += r.N
		}
	}
	return inColumn, inFlight, nil
}
