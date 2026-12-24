package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// RunCanceller signals an in-flight agent run to stop and reports whether the
// worker pool is currently saturated (no free slot). It is implemented by the
// agent pool; it may be nil in contexts (e.g. some tests) where no pool is
// wired, in which case CancelRun reports the run as no longer active and
// queuePositionMap treats the pool as never saturated (queue_position stays
// nil for every task, since there's no pool to actually queue against).
type RunCanceller interface {
	Cancel(runID string) bool
	// CancelIfNotStarted cancels a run only if it is still queued or has not
	// yet reached its provider (used by pause).
	CancelIfNotStarted(runID string) bool
	// QueuedRunIDs lists runs waiting for a worker, in start order.
	QueuedRunIDs() []string
	// Saturated reports whether every worker slot is currently busy, i.e.
	// an eligible task would have to wait for one to free up.
	Saturated() bool
}

// ReplyDispatcher starts a new agent run carrying a human's answer to a
// waiting_human run's request_human question. Implemented by the agent
// dispatcher; may be nil in contexts (e.g. some tests) where no dispatcher is
// wired, in which case ReplyRun reports the feature unavailable.
type ReplyDispatcher interface {
	DispatchReply(ctx context.Context, taskID, message string) (string, error)
}

// BlockReasonResolver computes, at read time, the first reason each of a set
// of tasks is not currently dispatch-eligible (see agent.BlockReasonResolver,
// which implements this). May be nil in contexts (e.g. some tests) where no
// resolver is wired, in which case blockReasonMap returns nil and no task
// response carries a block_reason.
type BlockReasonResolver interface {
	ResolveMany(ctx context.Context, tasks []gen.Task) (map[string]*agent.BlockReason, error)
}

// ListRuns returns a page of a task's agent runs, newest first. Query
// parameters:
//   - limit: page size (default 100, capped at 500)
//   - after: cursor (the id of the last run from the previous page)
//
// The body is a plain JSON array. When more runs remain, the id to pass as
// the next ?after= cursor is returned in the X-Next-Cursor header. The
// task's lifetime cumulative cost is NOT derivable from a single page and is
// exposed separately on the task response (cumulative_cost_usd), computed
// from SumTaskCost across every run regardless of status.
func (h *TasksHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	limit := parsePageLimit(r.URL.Query().Get("limit"), defaultRunPageLimit, maxRunPageLimit)

	runs, err := h.q.ListAgentRunsPage(r.Context(), gen.ListAgentRunsPageParams{
		TaskID:  taskID,
		Column2: r.URL.Query().Get("after"),
		Limit:   int64(limit) + 1,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(runs) > limit {
		runs = runs[:limit]
		w.Header().Set("X-Next-Cursor", runs[len(runs)-1].ID)
	}
	out, err := h.runsWithOpenQuestion(r.Context(), taskID, runs)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, out)
}

// runVerificationJSON is the wire shape of a run_verifications row
// (RunVerification in openapi.yaml): truncated is a real boolean there.
type runVerificationJSON struct {
	RunID      string    `json:"run_id"`
	TaskID     string    `json:"task_id"`
	Command    string    `json:"command"`
	Status     string    `json:"status"`
	ExitCode   *int64    `json:"exit_code"`
	Output     string    `json:"output"`
	Truncated  bool      `json:"truncated"`
	DurationMs int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`

	HeadSha         string  `json:"head_sha"`
	ReusedFromRunID *string `json:"reused_from_run_id"`
}

const maxTaskVerifications = 20

// ListVerifications returns the task's verify-command results, newest first.
func (h *TasksHandler) ListVerifications(w http.ResponseWriter, r *http.Request) {
	rows, err := h.q.ListTaskVerifications(r.Context(), gen.ListTaskVerificationsParams{
		TaskID: chi.URLParam(r, "id"),
		Limit:  maxTaskVerifications,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]runVerificationJSON, 0, len(rows))
	for _, v := range rows {
		out = append(out, runVerificationJSON{
			RunID: v.RunID, TaskID: v.TaskID, Command: v.Command, Status: v.Status,
			ExitCode: v.ExitCode, Output: v.Output, Truncated: v.Truncated != 0,
			DurationMs: v.DurationMs, CreatedAt: v.CreatedAt,
			HeadSha: v.HeadSha, ReusedFromRunID: v.ReusedFromRunID,
		})
	}
	JSON(w, http.StatusOK, out)
}

func (h *TasksHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	run, err := h.q.GetAgentRun(r.Context(), chi.URLParam(r, "run_id"))
	if err != nil || run.TaskID != chi.URLParam(r, "id") {
		Err(w, http.StatusNotFound, "run not found")
		return
	}
	out, err := h.runsWithOpenQuestion(r.Context(), run.TaskID, []gen.AgentRun{run})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, out[0])
}

// CancelRun requests cancellation of a pending or running agent run. A pending
// run still waiting in the pool queue is cancelled synchronously: it never
// starts, the row is "cancelled", the task is paused and its lock released
// before the response (202 with status "cancelled"). A running run is signalled
// through the pool's cancel registry (which cancels the run's context,
// propagating to CLI subprocesses and aborting HTTP providers); the pool marks
// it "cancelled" and pauses the task asynchronously once the provider returns,
// then broadcasts task.agent_done (202 with status "cancelling"). Returns 404
// if the run doesn't belong to the task, 409 if the run isn't pending or
// running.
func (h *TasksHandler) CancelRun(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	runID := chi.URLParam(r, "run_id")

	run, err := h.q.GetAgentRun(r.Context(), runID)
	if err != nil || run.TaskID != taskID {
		Err(w, http.StatusNotFound, "run not found")
		return
	}
	if run.Status != "pending" && run.Status != "running" && run.FinalizingSince == nil {
		Err(w, http.StatusConflict, "run is not pending or running")
		return
	}
	if h.canceller == nil || !h.canceller.Cancel(runID) {
		// Not in the registry — it finished between the status read and here, or
		// is running on a different server instance.
		Err(w, http.StatusConflict, "run is no longer active")
		return
	}
	status := "cancelling"
	if after, aerr := h.q.GetAgentRun(r.Context(), runID); aerr == nil && after.Status == "cancelled" {
		status = "cancelled"
	}
	JSON(w, http.StatusAccepted, map[string]string{"status": status, "run_id": runID})
}

// ReplyRun answers a waiting_human run's request_human question with text and
// continues the work: it starts a new run that resumes the prior provider
// session where supported (claude), or starts cold with the reply injected
// into the prompt. The task stays on its current label; the replied-to run
// keeps its waiting_human status (matching the approve/reject flows). Returns
// 404 if the run doesn't belong to the task, 409 if it isn't the task's active
// waiting_human run, and 202 with the new run's id once dispatched.
func (h *TasksHandler) ReplyRun(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	runID := chi.URLParam(r, "run_id")

	var body struct {
		Message string `json:"message"`
	}
	if err := decode(r, &body); err != nil || strings.TrimSpace(body.Message) == "" {
		Err(w, http.StatusBadRequest, "message is required")
		return
	}

	run, err := h.q.GetAgentRun(r.Context(), runID)
	if err != nil || run.TaskID != taskID {
		Err(w, http.StatusNotFound, "run not found")
		return
	}
	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	if task.ActiveAgentRunID == nil || *task.ActiveAgentRunID != runID {
		Err(w, http.StatusConflict, "run is not the task's active run")
		return
	}
	if h.dispatcher == nil {
		Err(w, http.StatusServiceUnavailable, "reply dispatch is not available on this server")
		return
	}

	newRunID, err := h.dispatcher.DispatchReply(r.Context(), taskID, strings.TrimSpace(body.Message))
	switch {
	case err == nil:
		JSON(w, http.StatusAccepted, map[string]string{"run_id": newRunID})
	case errors.Is(err, agent.ErrRunNotWaiting), errors.Is(err, agent.ErrNoMatchingConfig), errors.Is(err, agent.ErrDispatchConflict):
		Err(w, http.StatusConflict, err.Error())
	case errors.Is(err, agent.ErrPoolSaturated):
		Err(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, agent.ErrProviderUnavailable), errors.Is(err, agent.ErrAgentConfigInvalid):
		Err(w, http.StatusConflict, err.Error())
	case errors.Is(err, sql.ErrNoRows):
		Err(w, http.StatusNotFound, "task not found")
	default:
		Err(w, http.StatusInternalServerError, err.Error())
	}
}

// GetRunLogs returns a page of a run's log entries in chronological order
// (oldest first), newest page first. Query parameters:
//   - limit: page size (default 200, capped at 1000)
//   - before: cursor (the id of the oldest entry the caller already has) —
//     returns entries older than it. Omit to get the most recent page (tail).
//
// The body is a plain JSON array. When older entries remain, X-Has-More is
// "true" and X-Prev-Cursor carries the id to pass as the next ?before= to load
// earlier.
func (h *TasksHandler) GetRunLogs(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "run_id")
	limit := parsePageLimit(r.URL.Query().Get("limit"), defaultLogPageLimit, maxLogPageLimit)

	run, err := h.q.GetAgentRun(r.Context(), runID)
	if err != nil || run.TaskID != chi.URLParam(r, "id") {
		Err(w, http.StatusNotFound, "run not found")
		return
	}

	// Fetch one extra row (newest first) to detect whether older entries exist.
	logs, err := h.q.ListAgentLogsPage(r.Context(), gen.ListAgentLogsPageParams{
		AgentRunID: runID,
		Column2:    r.URL.Query().Get("before"),
		Limit:      int64(limit) + 1,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(logs) > limit {
		logs = logs[:limit]
		// logs are newest-first; the oldest in this page is the last element.
		w.Header().Set("X-Has-More", "true")
		w.Header().Set("X-Prev-Cursor", logs[len(logs)-1].ID)
	}
	// Reverse to chronological (oldest-first) order for display.
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	JSON(w, http.StatusOK, logs)
}

// RunSteerer interrupts a live run so a follow-up run can carry a human note.
// Implemented by the agent pool; the handler reaches it through the canceller.
type RunSteerer interface {
	Steer(runID string, req agent.SteerRequest) bool
}

// SteerRun sends a human note to a running run. The run is interrupted
// gracefully (status "interrupted", not a failure: no retry budget, escalation
// or pause) and the pool hands the task's dispatch lock to a follow-up run that
// resumes the session with the note. Returns 400 without a message, 404 if the
// run isn't the task's, 409 if the run isn't running (waiting_human runs use
// the reply path) or is no longer active, and 202 once the interrupt is signalled.
func (h *TasksHandler) SteerRun(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	runID := chi.URLParam(r, "run_id")

	var body struct {
		Message string `json:"message"`
	}
	if err := decode(r, &body); err != nil || strings.TrimSpace(body.Message) == "" {
		Err(w, http.StatusBadRequest, "message is required")
		return
	}
	run, err := h.q.GetAgentRun(r.Context(), runID)
	if err != nil || run.TaskID != taskID {
		Err(w, http.StatusNotFound, "run not found")
		return
	}
	if run.FinalizingSince != nil {
		Err(w, http.StatusConflict, "the agent has finished and its result is being verified; steering is not available. Stop the run instead.")
		return
	}
	if run.Status != "running" {
		Err(w, http.StatusConflict, "run is not running")
		return
	}
	steerer, ok := h.canceller.(RunSteerer)
	if !ok || steerer == nil {
		Err(w, http.StatusServiceUnavailable, "steering is not available on this server")
		return
	}
	actor := middleware.ActorFromContext(r.Context())
	if !steerer.Steer(runID, agent.SteerRequest{Message: strings.TrimSpace(body.Message), Actor: actor}) {
		Err(w, http.StatusConflict, "run is no longer active")
		return
	}
	slog.Info("run steered", "task_id", taskID, "run_id", runID, "actor", actor)
	JSON(w, http.StatusAccepted, map[string]string{"status": "steering", "run_id": runID})
}

// runJSON is the wire shape of an agent run: the stored row plus open_question.
type runJSON struct {
	gen.AgentRun
	// OpenQuestion is non-nil only while the run is the task's active
	// waiting_human run with no reply yet. "" means no text was given.
	OpenQuestion *string `json:"open_question"`
}

// runsWithOpenQuestion decorates runs of one task with open_question, using a
// single query for the task's open human questions.
func (h *TasksHandler) runsWithOpenQuestion(ctx context.Context, taskID string, runs []gen.AgentRun) ([]runJSON, error) {
	open, err := h.q.ListOpenHumanQuestionsForTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	byRun := map[string]string{}
	for _, o := range open {
		byRun[o.RunID] = o.Question
	}
	var activeID string
	needActive := false
	for _, r := range runs {
		if r.Status == "waiting_human" {
			needActive = true
			break
		}
	}
	if needActive {
		t, err := h.q.GetTask(ctx, taskID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && t.ActiveAgentRunID != nil {
			activeID = *t.ActiveAgentRunID
		}
	}
	answered := map[string]bool{}
	if needActive {
		decs, err := h.q.ListTaskHumanDecisions(ctx, taskID)
		if err != nil {
			return nil, err
		}
		for _, d := range decs {
			answered[d.RunID] = true
		}
	}
	out := make([]runJSON, len(runs))
	for i, r := range runs {
		out[i] = runJSON{AgentRun: r}
		if r.Status != "waiting_human" || r.ID != activeID {
			continue
		}
		q, hasRow := byRun[r.ID]
		if !hasRow {
			if answered[r.ID] {
				continue
			}
		}
		if q == "" {
			q = firstNonEmptyPtr(r.Feedback, r.Notes)
		}
		out[i].OpenQuestion = &q
	}
	return out, nil
}

func firstNonEmptyPtr(ps ...*string) string {
	for _, p := range ps {
		if p != nil && *p != "" {
			return *p
		}
	}
	return ""
}
