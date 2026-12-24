package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// SetPaused toggles whether a task is paused. A paused task is never picked
// up by the dispatcher (enforced at the SQL level in ListAgentPickupTasks),
// regardless of its current label. Pausing does not change the task's label
// and does not interrupt an agent already executing; it blocks future
// dispatch and cancels a run that is still pending (queued) or has not yet
// reached its provider.
func (h *TasksHandler) SetPaused(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Paused bool `json:"paused"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	pausedVal := int64(0)
	if body.Paused {
		pausedVal = 1
	}
	task, err := h.q.SetTaskPaused(r.Context(), gen.SetTaskPausedParams{
		Paused: pausedVal,
		ID:     chi.URLParam(r, "id"),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "task not found")
			return
		}
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if body.Paused {
		if h.cancelUnstartedRun(task) {
			if fresh, ferr := h.q.GetTask(r.Context(), task.ID); ferr == nil {
				task = fresh
			}
		}
	}
	h.publishTaskUpdated(task.ID)
	if !body.Paused {
		h.wakeDispatcher()
	}
	JSON(w, http.StatusOK, toTaskResponse(task))
}

// SetArchived toggles whether a task is archived. Archived tasks are hidden
// from the default board view (GET /tasks excludes them unless
// archived=all|only is passed), skipped by the ghsync PR-status sweep, and
// never dispatched to agents. Archiving does not change the task's label.
//
// Archiving is refused with 409 while the task's run is pending/running (a
// waiting_human run is allowed, as with Delete).
//
// Archiving also reclaims the task's worktree (best-effort): a task is
// typically archived while sitting on a non-terminal label, so none of the
// other teardown paths (engine.OnTerminal, task delete, ghsync's post-merge
// cleanup) would ever fire for it, and excluding archived tasks from the
// ghsync sweep means nothing else would revisit it either. See
// internal/worktreesweep for the periodic sweep that catches anything missed
// here (e.g. a crash mid-request). The branch itself is kept for review, same
// as every other teardown path.
func (h *TasksHandler) SetArchived(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Archived bool `json:"archived"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	task, err := h.archiveTask(r.Context(), chi.URLParam(r, "id"), body.Archived)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			Err(w, http.StatusNotFound, "task not found")
		case errors.Is(err, errRunLiveArchive):
			Err(w, http.StatusConflict, errRunLiveArchive.Error())
		default:
			Err(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.publishTaskUpdated(task.ID)
	JSON(w, http.StatusOK, toTaskResponse(task))
}

// archiveTask archives or unarchives one task. Archiving is refused with
// errRunLiveArchive while the task's run is pending/running (the worktree
// reclaim would delete it under the agent). A waiting_human run is NOT live
// (see workflow.RunLiveStatuses) so archive is allowed and the worktree is
// reclaimed, consistent with Delete; Dispatcher.ensureWorktree reprovisions
// one if a reply later resumes the run. Unarchive is never refused.
func (h *TasksHandler) archiveTask(ctx context.Context, id string, archive bool) (gen.Task, error) {
	archivedVal := int64(0)
	if archive {
		archivedVal = 1
		cur, err := h.q.GetTask(ctx, id)
		if err != nil {
			return gen.Task{}, err
		}
		if h.taskRunIsLive(ctx, cur) {
			return gen.Task{}, errRunLiveArchive
		}
	}
	task, err := h.q.SetTaskArchived(ctx, gen.SetTaskArchivedParams{Archived: archivedVal, ID: id})
	if err != nil {
		return task, err
	}
	if archive {
		h.reclaimWorktreeOnArchive(ctx, &task)
	}
	return task, nil
}

// reclaimWorktreeOnArchive removes an archived task's worktree directory,
// keeping its branch, and clears the task's worktree_path (both in the DB
// and on the caller's copy of task, so a response built from it right after
// doesn't show a path that's already gone) so a later unarchive +
// re-dispatch reprovisions a fresh worktree instead of reusing a directory
// that no longer exists. Dispatcher.ensureWorktree also verifies the
// directory still exists as defense in depth — e.g. against the periodic
// sweeper's reclaim, which never touches this DB row at all — but clearing
// it here keeps the task's own record accurate immediately. Best-effort
// throughout: logged, never surfaced as a request error, since the archive
// itself already succeeded.
func (h *TasksHandler) reclaimWorktreeOnArchive(ctx context.Context, task *gen.Task) {
	if task.WorktreePath == "" {
		return
	}
	// Re-check on a fresh read: a run may have started between the archive
	// check and the archived=1 write.
	if fresh, err := h.q.GetTask(ctx, task.ID); err == nil && h.taskRunIsLive(ctx, fresh) {
		slog.Warn("archive: run became live, leaving worktree", "task_id", task.ID)
		return
	}
	repo, err := h.q.GetRepo(ctx, task.RepoID)
	if err != nil {
		slog.Warn("archive: get repo for worktree removal", "task_id", task.ID, "err", err)
		return
	}
	// Serialize on the per-repo git lock (same key as dispatcher/pool: repo.Path)
	// so `git worktree remove` can't race a concurrent worktree add/commit/merge.
	lock := agent.RepoGitLock(repo.Path)
	lock.Lock()
	err = agent.RemoveWorktree(ctx, repo.Path, task.WorktreePath)
	lock.Unlock()
	if err != nil {
		slog.Warn("archive: remove worktree", "task_id", task.ID, "err", err)
	}
	if err := h.q.ClearTaskWorktreePath(ctx, task.ID); err != nil {
		slog.Warn("archive: clear worktree_path", "task_id", task.ID, "err", err)
		return
	}
	task.WorktreePath = ""
}

// bulkResult reports the outcome of a bulk action for one task.
type bulkResult struct {
	ID    string `json:"id"`
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Bulk applies one action to a set of tasks. Actions: "move" (requires
// to_label; validated per-task through the workflow engine), "pause",
// "resume", "archive", "unarchive". Each task is processed independently —
// one failure doesn't abort the rest — and the response reports per-task
// results plus 200 if everything succeeded, 207 otherwise.
//
// "move" and "archive" are refused per-task (recorded as a failed bulkResult,
// not a request error) when the task has a live agent run (status "pending" or "running"),
// mirroring the 409 that PATCH /tasks/{id}/label returns for the same case —
// see taskRunIsLive.
func (h *TasksHandler) Bulk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs     []string `json:"ids"`
		Action  string   `json:"action"`
		ToLabel string   `json:"to_label"`
		Note    string   `json:"note"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(body.IDs) == 0 {
		Err(w, http.StatusBadRequest, "ids is required")
		return
	}
	if len(body.IDs) > maxBulkIDs {
		Err(w, http.StatusBadRequest, fmt.Sprintf("ids must not exceed %d", maxBulkIDs))
		return
	}
	switch body.Action {
	case "move":
		if body.ToLabel == "" {
			Err(w, http.StatusBadRequest, "to_label is required for the move action")
			return
		}
	case "pause", "resume", "archive", "unarchive":
	default:
		Err(w, http.StatusBadRequest, "action must be one of: move, pause, resume, archive, unarchive")
		return
	}

	ctx := r.Context()
	actor := middleware.ActorFromContext(ctx)
	results := make([]bulkResult, 0, len(body.IDs))
	allOk := true
	anyOk := false
	var changed []string
	for _, id := range body.IDs {
		var err error
		switch body.Action {
		case "move":
			var task gen.Task
			task, err = h.q.GetTask(ctx, id)
			if err != nil {
				break
			}
			if h.isLockedDesign(ctx, task) {
				err = errors.New(errApprovedDesignLocked)
				break
			}
			if h.taskRunIsLive(ctx, task) {
				err = errRunLive
				break
			}
			err = h.engine.Transition(ctx, id, body.ToLabel, workflow.TriggerHuman, actor, body.Note)
		case "pause", "resume":
			paused := int64(0)
			if body.Action == "pause" {
				paused = 1
			}
			var cur gen.Task
			cur, err = h.q.GetTask(ctx, id)
			if err != nil {
				break
			}
			if cur.Paused == paused {
				break // already in the requested state: nothing changed, no event
			}
			if _, err = h.q.SetTaskPaused(ctx, gen.SetTaskPausedParams{Paused: paused, ID: id}); err == nil {
				if paused == 1 {
					h.cancelUnstartedRun(cur)
				}
				changed = append(changed, id)
			}
		case "archive", "unarchive":
			archive := body.Action == "archive"
			var cur gen.Task
			cur, err = h.q.GetTask(ctx, id)
			if err != nil {
				break
			}
			if (cur.Archived != 0) == archive {
				break // already in the requested state: nothing changed, no event
			}
			if _, err = h.archiveTask(ctx, id, archive); err == nil {
				changed = append(changed, id)
			}
		}
		res := bulkResult{ID: id, Ok: err == nil}
		if err == nil {
			anyOk = true
		}
		if err != nil {
			allOk = false
			res.Error = bulkErrorMessage(err)
		}
		results = append(results, res)
	}
	for _, id := range changed {
		h.publishTaskUpdated(id)
	}
	if anyOk && body.Action != "pause" {
		// move is covered by the engine hook; resume/unarchive make tasks dispatchable.
		h.wakeDispatcher()
	}

	status := http.StatusOK
	if !allOk {
		status = http.StatusMultiStatus
	}
	JSON(w, status, map[string]any{"results": results})
}

// bulkErrorMessage maps per-task bulk action errors to the same messages the
// single-task endpoints use.
func bulkErrorMessage(err error) string {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, workflow.ErrTaskNotFound):
		return "task not found"
	case errors.Is(err, workflow.ErrDesignApproveRequired):
		return err.Error()
	case errors.Is(err, workflow.ErrNoTransition):
		return "no transition defined between these labels"
	case errors.Is(err, workflow.ErrGateRequired):
		return "transition requires human approval"
	case errors.Is(err, workflow.ErrAgentIgnored):
		return "destination label is ignored by agents"
	case errors.Is(err, workflow.ErrStale):
		return "task label changed concurrently; refresh and retry"
	case errors.Is(err, errRunLive):
		return errRunLive.Error()
	case errors.Is(err, errRunLiveArchive):
		return errRunLiveArchive.Error()
	default:
		return err.Error()
	}
}

// cancelUnstartedRun stops the task's active run if it is still queued in the
// pool or has not reached its provider yet. Called after a task is paused: a
// run already executing is left to finish, but one that has not started must
// not start on a paused task. Reports whether a run was cancelled.
func (h *TasksHandler) cancelUnstartedRun(task gen.Task) bool {
	if h.canceller == nil || task.ActiveAgentRunID == nil {
		return false
	}
	return h.canceller.CancelIfNotStarted(*task.ActiveAgentRunID)
}
