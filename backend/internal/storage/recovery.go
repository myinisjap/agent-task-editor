package storage

import (
	"context"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// RecoverInterruptedRuns is the boot-time sweep for runs the previous process
// never finished (crash, SIGKILL after the drain window, power loss). Every
// run left running or pending is marked interrupted, not failed: the process
// dying is not the task's fault, so it must not count as a genuine failure in
// metrics or bump the consecutive-failure / transient-retry counters (this
// function deliberately touches no task counters). It then clears every
// task's active_agent_run_id except one held by a waiting_human run: that run
// is parked for a human, not in flight, and keeps its lock across restarts
// (ADR 0002) so the question stays in Needs you and can be answered. Other
// locks are cleared because nothing is genuinely active in a fresh process,
// so the interrupted tasks become dispatchable again on the next sweep. It returns the number of runs marked interrupted.
func RecoverInterruptedRuns(ctx context.Context, db *DB) (int64, error) {
	// A run still being finalized (verify, label move) when the server died: the
	// flag is meaningless now; the lock-clear below releases the task.
	if _, err := db.SQL().ExecContext(ctx, `UPDATE agent_runs SET finalizing_since = NULL WHERE finalizing_since IS NOT NULL`); err != nil {
		return 0, err
	}
	res, err := db.SQL().ExecContext(ctx,
		`UPDATE agent_runs
		 SET status='interrupted', completed_at=CURRENT_TIMESTAMP,
		     notes=COALESCE(notes, 'Run interrupted by a server restart; it will be re-dispatched.')
		 WHERE status IN ('running','pending')`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := db.SQL().ExecContext(ctx,
		`UPDATE tasks SET active_agent_run_id = NULL
		 WHERE active_agent_run_id IS NOT NULL
		   AND NOT EXISTS (SELECT 1 FROM agent_runs r
		                   WHERE r.id = tasks.active_agent_run_id AND r.status = 'waiting_human')`); err != nil {
		return n, err
	}
	return n, nil
}

// RecoverInterruptedClones marks every repo still 'cloning' as failed: a clone
// runs inside the server process, so none can have survived a restart. The
// returned rows (id, path) let the caller remove each clone's scratch dir.
func RecoverInterruptedClones(ctx context.Context, db *DB) ([]gen.FailInterruptedClonesRow, error) {
	return gen.New(db.SQL()).FailInterruptedClones(ctx)
}
