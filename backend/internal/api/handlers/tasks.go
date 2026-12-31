package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/prflow"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy/escape"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/intakecheck"
	"github.com/myinisjap/agent-task-editor/backend/internal/reviewbrief"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/writeback"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

// Task priority levels. Stored as a plain INTEGER column (tasks.priority) so
// ListAgentPickupTasks can order by a simple numeric ORDER BY priority DESC.
// Higher values are dispatched first when there are more eligible tasks than
// free workers; priority never preempts an already-running task.
const (
	PriorityLow    = -1
	PriorityNormal = 0
	PriorityHigh   = 1
	PriorityUrgent = 2
)

// validPriority reports whether p is one of the known priority levels.
func validPriority(p int) bool {
	switch p {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
		return true
	default:
		return false
	}
}

// Pagination defaults and caps. List endpoints return at most a page at a time,
// cursored on (created_at|timestamp, id). Callers pass ?limit= (clamped to the
// max) and ?after=/?before= cursors; the response carries the next cursor in a
// header so the body shape stays a plain array.
const (
	defaultTaskPageLimit   = 200
	maxTaskPageLimit       = 500
	defaultLogPageLimit    = 200
	maxLogPageLimit        = 1000
	defaultRunPageLimit    = 100
	maxRunPageLimit        = 500
	defaultConfigPageLimit = 200
	maxConfigPageLimit     = 500
)

// maxBulkIDs caps how many task ids a single POST /tasks/bulk request may
// carry. Each id is processed as its own sequential BEGIN IMMEDIATE write
// transaction (engine.Transition, or a single-row UPDATE) against a
// single-writer SQLite file, so an unbounded batch starves every other
// writer and can blow past the server's WriteTimeout before the client ever
// sees a response. 200 comfortably covers realistic bulk-action usage
// (selecting a page of the board) while keeping worst-case request latency
// bounded.
const maxBulkIDs = 200

// parsePageLimit parses a ?limit= value, falling back to def when empty or
// invalid and clamping into [1, max].
func parsePageLimit(raw string, def, max int) int {
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

type TasksHandler struct {
	beforeRerunRelease func() // test seam: between the run read and CAS release in Rerun
	changeSets         ChangeSetChecker
	q                  *gen.Queries
	engine             *workflow.Engine
	uploadDir          string
	designRejectedDir  string
	canceller          RunCanceller
	dispatcher         ReplyDispatcher
	waker              DispatchWaker
	blockReasons       BlockReasonResolver
	wb                 *writeback.Writeback
	pr                 *prflow.Service // optional change-set-aware PR service
	pub                TaskEventPublisher
	// apub receives autonomy hold/undo events (main passes the fan-out so the
	// notifier sees task.autonomy_held). Falls back to pub.
	apub TaskEventPublisher

	// Autonomy escapes / should-have-asked (SetAutonomyDeps).
	db    *sql.DB
	rec   *escape.Recorder
	brief *reviewbrief.Cache

	// intake backs possible_duplicates and the intake verdict (SetIntake); nil
	// leaves both empty.
	intake *intakecheck.Service

	// logArchiveDir is LOG_ARCHIVE_DIR (SetLogArchiveDir); empty disables the
	// log archive download endpoint.
	logArchiveDir string

	// Design save-to-repo jobs (design_save.go). designSaveFn is a test seam.
	designSaving sync.Map // approval id -> struct{}
	designSaveWG sync.WaitGroup
	designSaveFn func(ctx context.Context, taskID, approvalID string) (prURL string, err error)
}

// DispatchWaker requests an immediate dispatcher sweep (the dispatcher).
type DispatchWaker interface{ Wake() }

// SetDispatchWaker wires the dispatcher wake used after create, rerun and
// unpause. Nil-safe: without it the 5s sweep tick picks tasks up.
func (h *TasksHandler) SetDispatchWaker(w DispatchWaker) { h.waker = w }

// SetLogArchiveDir sets the directory holding gzipped log archives.
func (h *TasksHandler) SetLogArchiveDir(dir string) { h.logArchiveDir = dir }

func (h *TasksHandler) wakeDispatcher() {
	if h.waker != nil {
		h.waker.Wake()
	}
}

// SetDesignRejectedDir enables cleanup of retained rejected design output.
func (h *TasksHandler) SetDesignRejectedDir(dir string) { h.designRejectedDir = dir }

func NewTasksHandler(q *gen.Queries, engine *workflow.Engine, uploadDir string, canceller RunCanceller, dispatcher ReplyDispatcher, blockReasons BlockReasonResolver) *TasksHandler {
	return &TasksHandler{q: q, engine: engine, uploadDir: uploadDir, canceller: canceller, dispatcher: dispatcher, blockReasons: blockReasons, wb: writeback.New(q)}
}

// SetAutonomyDeps wires what the escape-recording autonomy endpoints need: the
// raw DB (for transactions), the escape recorder and the diff cache.
func (h *TasksHandler) SetAutonomyDeps(db *sql.DB, rec *escape.Recorder, cache *reviewbrief.Cache) {
	h.db, h.rec, h.brief = db, rec, cache
}

// SetAutonomyPublisher sets the publisher for autonomy hold/undo events.
func (h *TasksHandler) SetAutonomyPublisher(pub TaskEventPublisher) { h.apub = pub }

// SetPublisher sets the WebSocket publisher used to emit task.updated events
// from handlers that change a task outside the workflow engine. Nil-safe.
func (h *TasksHandler) SetPublisher(pub TaskEventPublisher) {
	h.pub = pub
}

// SetPRService sets the change-set-aware PR service used by CreatePR and the
// compare-URL body (nil = plain prflow.New).
func (h *TasksHandler) SetPRService(s *prflow.Service) { h.pr = s }

// ChangeSetChecker re-evaluates whether a parent's change set is partially
// merged and announces it (needsme.ChangeSetAnnouncer).
type ChangeSetChecker interface {
	Check(ctx context.Context, parentID string)
}

// SetChangeSetAnnouncer wires the partial-change-set announcer (nil = off).
func (h *TasksHandler) SetChangeSetAnnouncer(c ChangeSetChecker) { h.changeSets = c }

// SetWriteback overrides the handler's writeback instance. Exported only for
// tests in other packages that need to fake out the underlying `gh` calls
// (e.g. to assert CreatePR/GitHubStatus/UpdateGitState fire the right
// write-back hooks without shelling out to a real gh binary).
func (h *TasksHandler) SetWriteback(wb *writeback.Writeback) {
	h.wb = wb
}

// List returns a page of tasks, optionally narrowed by query parameters:
//   - q: case-insensitive substring match against title and description
//   - label, repo_id, type, git_state: exact-match filters
//   - archived: "" (default) hides archived tasks, "only" returns just
//     archived tasks, "all" returns everything
//   - limit: page size (default 200, capped at 500)
//   - after: cursor (the id of the last task from the previous page)
//   - view: "summary" omits description and agent_notes from each task
//   - attention: "true" keeps only tasks with a failed side effect or an
//     undismissed held source edit (filtered in SQL, so paging stays correct)
//
// The body is a plain JSON array (newest first). When more tasks remain, the
// id to pass as the next ?after= cursor is returned in the X-Next-Cursor header.
func (h *TasksHandler) List(w http.ResponseWriter, r *http.Request) {
	qp := r.URL.Query()
	archived := qp.Get("archived")
	switch archived {
	case "", "all", "only":
	default:
		Err(w, http.StatusBadRequest, `archived must be "all" or "only"`)
		return
	}

	view := qp.Get("view")
	if view != "" && view != "summary" {
		Err(w, http.StatusBadRequest, `view must be "summary"`)
		return
	}
	attention := ""
	switch qp.Get("attention") {
	case "", "false":
	case "true":
		attention = "1"
	default:
		Err(w, http.StatusBadRequest, `attention must be "true" or "false"`)
		return
	}
	writeList := func(resp []taskResponse) {
		if view == "summary" {
			JSON(w, http.StatusOK, toTaskSummaries(resp))
			return
		}
		JSON(w, http.StatusOK, resp)
	}

	limit := parsePageLimit(qp.Get("limit"), defaultTaskPageLimit, maxTaskPageLimit)

	// parent_id short-circuits to the direct children of a parent (one family at
	// a time), bypassing the cursor pagination since a parent's child set is
	// naturally bounded by the subtask cap.
	if parentID := qp.Get("parent_id"); parentID != "" {
		children, cerr := h.q.ListSubtasks(r.Context(), &parentID)
		if cerr != nil {
			Err(w, http.StatusInternalServerError, cerr.Error())
			return
		}
		ids := taskIDs(children)
		counts := h.dependencyCountMap(r.Context(), ids)
		rollups := h.subtaskRollupMap(r.Context(), ids)
		positions := h.queuePositionMap(r.Context())
		blockReasons := h.blockReasonMap(r.Context(), children)
		runStatuses := h.activeRunStatusMap(r.Context(), ids)
		effects := h.sideEffectMap(r.Context(), ids)
		autoMerges := h.autoMergeMap(r.Context(), ids)
		foreigns := h.foreignChildMap(r.Context(), ids)
		mergeOrders := h.mergeOrderMap(r.Context(), children)
		pendings := h.sourcePendingMap(r.Context(), ids)
		verdicts := h.intakeVerdicts(r.Context(), ids)
		prSources := h.prReviewMap(r.Context(), ids)
		fanouts := h.fanoutMap(r.Context(), ids)
		designRevs := h.designRevisionMap(r.Context())
		resp := toTaskResponses(children)
		designTitles := h.designTitleMap(r.Context(), resp)
		for i := range resp {
			resp[i] = applyDesignRevision(resp[i], designRevs)
			resp[i] = applyDesignTitle(resp[i], designTitles)
			resp[i] = h.withVerdict(resp[i], verdicts)
			resp[i] = applySideEffects(resp[i], effects)
			resp[i] = applyAutoMerge(resp[i], autoMerges)
			resp[i] = applyForeignChild(resp[i], foreigns)
			resp[i] = applyMergeOrder(resp[i], mergeOrders)
			resp[i] = applySourcePending(resp[i], pendings)
			resp[i] = applyPRReview(resp[i], prSources)
			resp[i] = applyFanout(resp[i], fanouts)
			resp[i] = applyActiveRunStatus(applyBlockReason(applyQueuePosition(applyRollup(applyDepCounts(resp[i], counts), rollups), positions), blockReasons), runStatuses)
		}
		writeList(resp)
		return
	}

	// Fetch one extra row so we can tell whether another page exists without a
	// separate COUNT.
	tasks, err := h.q.SearchTasksPage(r.Context(), gen.SearchTasksPageParams{
		Column1: qp.Get("q"),
		Column2: qp.Get("label"),
		Column3: qp.Get("repo_id"),
		Column4: qp.Get("type"),
		Column5: qp.Get("git_state"),
		Column6: archived,
		Column7: qp.Get("after"),
		Limit:   int64(limit) + 1,
		Column9: attention,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(tasks) > limit {
		tasks = tasks[:limit]
		w.Header().Set("X-Next-Cursor", tasks[len(tasks)-1].ID)
	}
	ids := taskIDs(tasks)
	counts := h.dependencyCountMap(r.Context(), ids)
	rollups := h.subtaskRollupMap(r.Context(), ids)
	positions := h.queuePositionMap(r.Context())
	blockReasons := h.blockReasonMap(r.Context(), tasks)
	runStatuses := h.activeRunStatusMap(r.Context(), ids)
	effects := h.sideEffectMap(r.Context(), ids)
	foreigns := h.foreignChildMap(r.Context(), ids)
	autoMerges := h.autoMergeMap(r.Context(), ids)
	mergeOrders := h.mergeOrderMap(r.Context(), tasks)
	fanouts := h.fanoutMap(r.Context(), ids)
	pendings := h.sourcePendingMap(r.Context(), ids)
	verdicts := h.intakeVerdicts(r.Context(), ids)
	prSources := h.prReviewMap(r.Context(), ids)
	designRevs := h.designRevisionMap(r.Context())
	resp := toTaskResponses(tasks)
	designTitles := h.designTitleMap(r.Context(), resp)
	for i := range resp {
		resp[i] = applyDesignRevision(resp[i], designRevs)
		resp[i] = applyDesignTitle(resp[i], designTitles)
		resp[i] = h.withVerdict(resp[i], verdicts)
		resp[i] = applySideEffects(resp[i], effects)
		resp[i] = applyForeignChild(resp[i], foreigns)
		resp[i] = applyAutoMerge(resp[i], autoMerges)
		resp[i] = applyMergeOrder(resp[i], mergeOrders)
		resp[i] = applySourcePending(resp[i], pendings)
		resp[i] = applyPRReview(resp[i], prSources)
		resp[i] = applyFanout(resp[i], fanouts)
		resp[i] = applyActiveRunStatus(applyBlockReason(applyQueuePosition(applyRollup(applyDepCounts(resp[i], counts), rollups), positions), blockReasons), runStatuses)
	}
	writeList(resp)
}

// taskIDs extracts the ids from a slice of tasks, for scoping the derived
// dependency-count / subtask-rollup queries to exactly the tasks being
// returned instead of the whole table.
func taskIDs(tasks []gen.Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}

// resolveDefaultWorkflowID picks the workflow a task lands on when the
// caller doesn't supply one. See storage.PickDefaultWorkflow: the workflow
// named "Default", else the alphabetically-first one that isn't the seeded
// "PR review" workflow.
func (h *TasksHandler) resolveDefaultWorkflowID(ctx context.Context) (string, error) {
	return storage.DefaultWorkflowID(ctx, h.q)
}

// resolveInitialLabel picks the label a freshly created task starts on.
// An empty request lands the task on the workflow's human-gate label (the
// lowest-sort_order agent_ignore label, falling back to the first label if the
// workflow has none) so a human promotes it before an agent picks it up — for
// the default workflow that is "not_ready", but any workflow works. A non-empty
// label must name a real label in the task's workflow — this is initial
// placement, not a state-machine transition, so it does not go through the
// engine's transition-edge validation (there is no "from" state yet). Callers
// such as the board MCP server use this to drop tickets straight onto an
// agent-triggerable column (e.g. "work").
func (h *TasksHandler) resolveInitialLabel(ctx context.Context, workflowID, requested string) (string, error) {
	labels, err := h.q.ListWorkflowLabels(ctx, workflowID)
	if err != nil {
		return "", fmt.Errorf("failed to load workflow labels")
	}
	if requested == "" {
		gate, first := gateLabel(labels)
		if gate != "" {
			return gate, nil
		}
		if first != "" {
			return first, nil
		}
		return "", fmt.Errorf("workflow has no labels")
	}
	for _, l := range labels {
		if l.Name == requested {
			return requested, nil
		}
	}
	return "", fmt.Errorf("label %q is not defined in this workflow", requested)
}

func (h *TasksHandler) Get(w http.ResponseWriter, r *http.Request) {
	task, err := h.q.GetTask(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	ids := []string{task.ID}
	resp := applyDepCounts(toTaskResponse(task), h.dependencyCountMap(r.Context(), ids))
	resp = applyRollup(resp, h.subtaskRollupMap(r.Context(), ids))
	resp = applyFanout(resp, h.fanoutMap(r.Context(), ids))
	resp = applyDesignRevision(resp, h.designRevisionMap(r.Context()))
	resp = applyDesignTitle(resp, h.designTitleMap(r.Context(), []taskResponse{resp}))
	resp = applyQueuePosition(resp, h.queuePositionMap(r.Context()))
	resp = applyBlockReason(resp, h.blockReasonMap(r.Context(), []gen.Task{task}))
	resp = applyActiveRunStatus(resp, h.activeRunStatusMap(r.Context(), ids))
	resp = applySideEffects(resp, h.sideEffectMap(r.Context(), ids))
	resp = h.withIntake(r.Context(), resp, task)
	resp = applyAutoMerge(resp, h.autoMergeMap(r.Context(), ids))
	resp = applyForeignChild(resp, h.foreignChildMap(r.Context(), ids))
	resp = applyMergeOrder(resp, h.mergeOrderMap(r.Context(), []gen.Task{task}))
	resp = applySourcePending(resp, h.sourcePendingMap(r.Context(), ids))
	resp = applyPRReview(resp, h.prReviewMap(r.Context(), ids))
	if cost, cerr := h.q.SumTaskCost(r.Context(), task.ID); cerr == nil {
		resp.CumulativeCostUsd = cost
		if resp.SubtaskTotal > 0 {
			if kids, kerr := h.q.SumChildrenTaskCost(r.Context(), &task.ID); kerr == nil {
				total := cost + kids
				resp.RolledUpCostUsd = &total
			}
		}
	}
	if task.MatchedRuleID != nil {
		if rule, rerr := h.q.GetIntakeRule(r.Context(), *task.MatchedRuleID); rerr == nil {
			name := rule.Name
			resp.MatchedRuleName = &name
		}
	}
	JSON(w, http.StatusOK, resp)
}

func (h *TasksHandler) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title       *string  `json:"title"`
		Description *string  `json:"description"`
		Type        *string  `json:"type"`
		RepoID      string   `json:"repo_id"`
		MaxCostUsd  *float64 `json:"max_cost_usd"`
		Priority    *int     `json:"priority"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Title != nil && *body.Title == "" {
		Err(w, http.StatusBadRequest, "title cannot be empty")
		return
	}
	if body.MaxCostUsd != nil && *body.MaxCostUsd < 0 {
		Err(w, http.StatusBadRequest, "max_cost_usd must be >= 0")
		return
	}
	if body.Priority != nil && !validPriority(*body.Priority) {
		Err(w, http.StatusBadRequest, "priority must be one of -1 (low), 0 (normal), 1 (high), 2 (urgent)")
		return
	}

	taskID := chi.URLParam(r, "id")

	// Fetch the existing task so we can preserve the repo_id/max_cost_usd/priority if
	// the caller didn't supply new values.
	existing, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}

	repoID := existing.RepoID
	if body.RepoID != "" {
		// Validate the supplied repo actually exists.
		if _, rerr := h.q.GetRepo(r.Context(), body.RepoID); rerr != nil {
			Err(w, http.StatusBadRequest, "repo not found")
			return
		}
		repoID = body.RepoID
	}

	maxCostUsd := existing.MaxCostUsd
	if body.MaxCostUsd != nil {
		maxCostUsd = *body.MaxCostUsd
	}

	priority := existing.Priority
	if body.Priority != nil {
		priority = int64(*body.Priority)
	}

	title := existing.Title
	if body.Title != nil {
		title = *body.Title
	}

	description := existing.Description
	if body.Description != nil {
		description = *body.Description
	}

	taskType := existing.Type
	if body.Type != nil && *body.Type != "" {
		taskType = *body.Type
	}

	task, err := h.q.UpdateTask(r.Context(), gen.UpdateTaskParams{
		Title:       title,
		Description: description,
		Type:        taskType,
		RepoID:      repoID,
		MaxCostUsd:  maxCostUsd,
		Priority:    priority,
		ID:          taskID,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.publishTaskUpdated(taskID)
	JSON(w, http.StatusOK, toTaskResponse(task))
}

func (h *TasksHandler) Delete(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if !isSafePathComponent(taskID) {
		Err(w, http.StatusBadRequest, "invalid task id")
		return
	}
	logger := middleware.LoggerFromContext(r.Context()).With("task_id", taskID)
	// Best-effort: tear down the task's worktree before deleting the row. The
	// branch is kept for review. Look up the repo path for the worktree-remove.
	existed := false
	if task, err := h.q.GetTask(r.Context(), taskID); err == nil {
		existed = true
		// Refuse while a run is live: removing the worktree out from under it
		// would break the agent, and deleting the row cascades to its runs and
		// logs, making the run's later writes fail on foreign keys.
		if h.taskRunIsLive(r.Context(), task) {
			Err(w, http.StatusConflict, errRunLiveDelete.Error())
			return
		}
		if task.WorktreePath != "" {
			if repo, rerr := h.q.GetRepo(r.Context(), task.RepoID); rerr == nil {
				// Serialize with other git operations on the same clone
				// (worktree setup, push); RemoveWorktree doesn't lock itself.
				lock := agent.RepoGitLock(repo.Path)
				lock.Lock()
				gerr := agent.RemoveWorktree(r.Context(), repo.Path, task.WorktreePath)
				lock.Unlock()
				if gerr != nil {
					logger.Warn("delete task: remove worktree", "err", gerr)
				}
			}
		}
		if err := design.RemoveRejected(h.designRejectedDir, taskID); err != nil {
			logger.Warn("delete task: remove retained design output", "err", err)
		}
		// Best-effort: remove uploaded attachments for this task.
		if h.uploadDir != "" {
			base := filepath.Clean(h.uploadDir)
			taskUploadDir := filepath.Join(base, taskID)
			if !strings.HasPrefix(taskUploadDir, base+string(os.PathSeparator)) {
				logger.Warn("delete task: refusing uploads path outside upload dir")
			} else if err := os.RemoveAll(taskUploadDir); err != nil {
				logger.Warn("delete task: remove uploads", "err", err)
			}
		}
	}
	if err := h.q.DeleteTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existed {
		h.publishTaskDeleted(taskID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *TasksHandler) MoveLabel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ToLabel string `json:"to_label"`
		Note    string `json:"note"`
		Force   bool   `json:"force"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.ToLabel == "" {
		Err(w, http.StatusBadRequest, "to_label is required")
		return
	}

	taskID := chi.URLParam(r, "id")
	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	actor := middleware.ActorFromContext(r.Context())
	// A design stranded on its terminal label with no approval (moved there by
	// a plain label move) may be returned to its gate so it can be approved.
	if gate, stranded := h.strandedDesign(r.Context(), task); stranded && body.ToLabel == gate {
		if h.rejectTransitionWhileRunLive(r.Context(), w, task) {
			return
		}
		note := "Returned stranded design to the design gate"
		if body.Note != "" {
			note += ": " + body.Note
		}
		if err := h.engine.MoveBack(r.Context(), taskID, gate, actor, note, task.Label); err != nil {
			handleTransitionError(w, err)
			return
		}
		updated, err := h.q.GetTask(r.Context(), taskID)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to fetch updated task")
			return
		}
		JSON(w, http.StatusOK, toTaskResponse(updated))
		return
	}
	if h.rejectIfDesignLocked(r.Context(), w, task) {
		return
	}
	if h.rejectTransitionWhileRunLive(r.Context(), w, task) {
		return
	}
	if body.Force {
		// Every authenticated API caller is a human token holder today (there
		// are no agent-scoped tokens; agents move labels in-process, not via
		// this endpoint), so no extra actor check is possible or needed.
		err = h.engine.ForceTransition(r.Context(), taskID, body.ToLabel, actor, body.Note)
	} else {
		err = h.engine.Transition(r.Context(), taskID, body.ToLabel, workflow.TriggerHuman, actor, body.Note)
	}
	if err != nil {
		handleTransitionError(w, err)
		return
	}
	updated, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to fetch updated task")
		return
	}
	JSON(w, http.StatusOK, toTaskResponse(updated))
}

// errRunLive is the error a human-triggered transition (MoveLabel, Approve,
// Reject, and the bulk "move" action) fails with when the task's active
// agent run is still live (see workflow.RunLiveStatuses). The single-task endpoints
// render this as a 409 with the same text; the bulk endpoint records it as a
// per-task failure in bulkResult.
var errRunLive = workflow.ErrRunLive

// errRunLiveDelete is the 409 Delete returns while the task's active run is
// still live (same definition of "live" as errRunLive).
var errRunLiveDelete = errors.New("a run is currently active on this task; cancel the run before deleting it")

// taskRunIsLive reports whether task's active agent run (if any) is in a
// status (see workflow.RunLiveStatuses) during which clearing active_agent_run_id
// would race a live run. A missing active run, or one that can't be read,
// counts as not live — the caller should fall through and let the
// transition proceed, matching prior behaviour.
//
// Without this guard, a human transition clears active_agent_run_id as part
// of the transition's CAS (see engine.go) while the run is still live. The
// next dispatcher sweep then sees the task eligible again and starts a
// second run, and when the original run eventually executes/finishes it
// either gets rejected (stale label) or, worse, clears the *new* run's lock
// — two agents end up sharing one worktree (see issue #244).
func (h *TasksHandler) taskRunIsLive(ctx context.Context, task gen.Task) bool {
	return workflow.TaskRunIsLive(ctx, h.q, task)
}

// errRunLiveArchive is the 409 SetArchived returns while the task's active run
// is still live: archiving reclaims the worktree, which would delete it under
// the running agent.
var errRunLiveArchive = errors.New("a run is currently active on this task; cancel the run before archiving it")

// rejectTransitionWhileRunLive guards a human-triggered label transition
// (MoveLabel, Approve, Reject) against racing a live agent run. It writes a
// 409 response and returns true if the caller must stop processing the
// request; otherwise it returns false and the caller should proceed.
func (h *TasksHandler) rejectTransitionWhileRunLive(ctx context.Context, w http.ResponseWriter, task gen.Task) bool {
	if !h.taskRunIsLive(ctx, task) {
		return false
	}
	Err(w, http.StatusConflict, errRunLive.Error())
	return true
}

func (h *TasksHandler) Approve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note          string `json:"note"`
		ExpectedLabel string `json:"expected_label"`
		ExpectedHead  string `json:"expected_head"`
	}
	_ = decode(r, &body) // optional body

	taskID := chi.URLParam(r, "id")
	if h.onDesignGate(r.Context(), taskID) {
		Err(w, http.StatusBadRequest, "design gates are approved with POST /api/v1/tasks/{id}/design/approve")
		return
	}
	if t, gerr := h.q.GetTask(r.Context(), taskID); gerr == nil && h.rejectIfDesignLocked(r.Context(), w, t) {
		return
	}
	// Approve follows the "success" human transition defined for the current
	// label. The shared path lives in the engine so the autonomy policy
	// approves identically.
	_, err := h.engine.Approve(r.Context(), taskID, workflow.ApproveOptions{
		Actor: middleware.ActorFromContext(r.Context()),
		Note:  body.Note,
		// Optional: refuse (409) when the task already moved off the gate the caller saw.
		ExpectedFrom: body.ExpectedLabel,
		CheckHead:    h.headChecker(body.ExpectedHead),
	})
	var he *headError
	switch {
	case err == nil:
	case errors.As(err, &he):
		JSON(w, http.StatusConflict, he.body())
		return
	case errors.Is(err, workflow.ErrStale) && body.ExpectedLabel != "":
		h.staleLabelErr(r.Context(), w, taskID, body.ExpectedLabel, "approved")
		return
	case errors.Is(err, workflow.ErrTaskNotFound):
		Err(w, http.StatusNotFound, "task not found")
		return
	case errors.Is(err, workflow.ErrNoHumanPath):
		Err(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, workflow.ErrRunLive):
		Err(w, http.StatusConflict, errRunLive.Error())
		return
	default:
		handleTransitionError(w, err)
		return
	}
	updated, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to fetch updated task")
		return
	}
	JSON(w, http.StatusOK, toTaskResponse(updated))
}

// headError is returned by the approve head check when the branch is not at
// the commit the caller reviewed.
type headError struct {
	code     string // head_moved | branch_gone
	expected string
	current  string
}

func (e *headError) Error() string { return e.code }

func short(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func (e *headError) body() map[string]any {
	if e.code == "branch_gone" {
		return map[string]any{
			"error":         "The branch was removed since you looked (the task was probably merged). Reload before approving.",
			"code":          e.code,
			"expected_head": e.expected,
		}
	}
	return map[string]any{
		"error":         "The branch has new commits since you looked (" + short(e.expected) + " → " + short(e.current) + "). Reload the changes before approving.",
		"code":          e.code,
		"expected_head": e.expected,
		"current_head":  e.current,
	}
}

// headChecker builds the engine's CheckHead hook for an approve carrying
// expected_head. It uses only a read-only rev-parse, so no git locks are taken.
func (h *TasksHandler) headChecker(expected string) func(context.Context, gen.Task) error {
	if expected == "" {
		return nil
	}
	return func(ctx context.Context, task gen.Task) error {
		if task.Branch == "" || !gitcmd.IsValidRef(task.Branch) {
			return nil
		}
		gitDir, err := reviewbrief.GitDir(ctx, h.q, task)
		if err != nil {
			return fmt.Errorf("failed to locate repo")
		}
		hctx, cancel := context.WithTimeout(ctx, headTimeout)
		defer cancel()
		sha, gone, err := reviewbrief.BranchHead(hctx, gitDir, task.Branch)
		if err != nil {
			return fmt.Errorf("failed to resolve branch")
		}
		if gone {
			return &headError{code: "branch_gone", expected: expected}
		}
		if sha != expected && (len(expected) < 7 || !strings.HasPrefix(sha, expected)) {
			return &headError{code: "head_moved", expected: expected, current: sha}
		}
		return nil
	}
}

// humanPathTarget returns the destination label of the human transition with the
// given path (e.g. "success" or "failure") defined for the task's current label.
func (h *TasksHandler) humanPathTarget(ctx context.Context, task gen.Task, path string) (string, error) {
	transitions, err := h.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return "", fmt.Errorf("failed to load workflow transitions")
	}
	return workflow.HumanPathTarget(transitions, task.Label, path)
}

func (h *TasksHandler) Reject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note          string `json:"note"`
		ToLabel       string `json:"to_label"`
		ExpectedLabel string `json:"expected_label"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	taskID := chi.URLParam(r, "id")

	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}

	// Stale check first: never resolve the target or save feedback against a
	// label the caller did not see.
	if body.ExpectedLabel != "" && task.Label != body.ExpectedLabel {
		staleLabelMsg(w, body.ExpectedLabel, task.Label, "sent back")
		return
	}

	// Reject follows the "failure" human transition defined for the current label,
	// unless the caller supplies an explicit target.
	toLabel := body.ToLabel
	if toLabel == "" {
		toLabel, err = h.humanPathTarget(r.Context(), task, "failure")
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if h.rejectIfDesignLocked(r.Context(), w, task) {
		return
	}
	if h.rejectTransitionWhileRunLive(r.Context(), w, task) {
		return
	}

	// Persist the rejection note as feedback on the prior run so the next dispatch
	// injects it at the top of the agent's prompt.
	if body.Note != "" && task.CurrentAgentRunID != nil {
		if err := h.q.SetAgentRunFeedback(r.Context(), gen.SetAgentRunFeedbackParams{
			Feedback: &body.Note,
			ID:       *task.CurrentAgentRunID,
		}); err != nil {
			Err(w, http.StatusInternalServerError, "failed to save feedback")
			return
		}
	}

	// The CAS makes the expected-label check atomic. A narrow window remains where
	// feedback was saved and the CAS then fails; that feedback is harmless.
	if err := h.engine.TransitionExpecting(r.Context(), taskID, toLabel, workflow.TriggerHuman, middleware.ActorFromContext(r.Context()), body.Note, body.ExpectedLabel); err != nil {
		if errors.Is(err, workflow.ErrStale) && body.ExpectedLabel != "" {
			h.staleLabelErr(r.Context(), w, taskID, body.ExpectedLabel, "sent back")
			return
		}
		handleTransitionError(w, err)
		return
	}
	updated, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to fetch updated task")
		return
	}
	JSON(w, http.StatusOK, toTaskResponse(updated))
}

func staleLabelMsg(w http.ResponseWriter, expected, current, did string) {
	if current == "" {
		Err(w, http.StatusConflict, fmt.Sprintf("task is no longer on %q; nothing was %s. Refresh and review it again.", expected, did))
		return
	}
	Err(w, http.StatusConflict, fmt.Sprintf("task is no longer on %q (now on %q); nothing was %s. Refresh and review it again.", expected, current, did))
}

func (h *TasksHandler) staleLabelErr(ctx context.Context, w http.ResponseWriter, taskID, expected, did string) {
	current := ""
	if t, err := h.q.GetTask(ctx, taskID); err == nil {
		current = t.Label
	}
	staleLabelMsg(w, expected, current, did)
}

func (h *TasksHandler) UpdateNotes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Notes  string `json:"notes"`
		Append bool   `json:"append"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	taskID := chi.URLParam(r, "id")
	if body.Append {
		existing, err := h.q.GetTask(r.Context(), taskID)
		if err != nil {
			Err(w, http.StatusNotFound, "task not found")
			return
		}
		if existing.AgentNotes != "" {
			body.Notes = existing.AgentNotes + "\n\n" + body.Notes
		}
	}

	task, err := h.q.UpdateTaskNotes(r.Context(), gen.UpdateTaskNotesParams{
		AgentNotes: body.Notes,
		ID:         taskID,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.publishTaskUpdated(taskID)
	JSON(w, http.StatusOK, toTaskResponse(task))
}

// RetrySideEffects makes the task's failed side effects (push, PR creation,
// write-back) pending again with a fresh attempt budget; the background worker
// picks them up immediately. 404 for an unknown task; 409 when nothing is in
// the failed state.
func (h *TasksHandler) RetrySideEffects(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	n, err := h.engine.RetrySideEffects(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n == 0 {
		Err(w, http.StatusConflict, "task has no failed side effects")
		return
	}
	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to fetch task")
		return
	}
	resp := applySideEffects(toTaskResponse(task), h.sideEffectMap(r.Context(), []string{taskID}))
	JSON(w, http.StatusOK, resp)
}

// DismissSideEffects deletes the task's failed side effects without retrying
// them (for ones that no longer apply). 404 for an unknown task; 409 when
// nothing is in the failed state; 204 on success.
func (h *TasksHandler) DismissSideEffects(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	n, err := h.engine.DismissSideEffects(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n == 0 {
		Err(w, http.StatusConflict, "task has no failed side effects")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// errRerunInProgress is the 409 message when Rerun finds a live run.
const errRerunInProgress = "task has a run in progress; cancel it first"

// Rerun releases the dispatch lock so the task is re-dispatched with a fresh
// failure budget. It refuses (409) while the active run is pending/running, and
// releases the lock owner-scoped (compare-and-swap on the run id it read) so a
// run claimed in between is never dropped (ADR 0003).
func (h *TasksHandler) Rerun(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	rerunTask, gerr := h.q.GetTask(r.Context(), taskID)
	if gerr != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	if h.rejectIfDesignLocked(r.Context(), w, rerunTask) {
		return
	}
	if rerunTask.ActiveAgentRunID != nil {
		activeID := *rerunTask.ActiveAgentRunID
		run, err := h.q.GetAgentRun(r.Context(), activeID)
		switch {
		case err == nil && workflow.RunRowIsLive(run):
			Err(w, http.StatusConflict, errRerunInProgress)
			return
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		if h.beforeRerunRelease != nil {
			h.beforeRerunRelease()
		}
		n, err := h.q.ClearActiveAgentRunIfOwner(r.Context(), gen.ClearActiveAgentRunIfOwnerParams{ID: taskID, ActiveAgentRunID: &activeID})
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n == 0 {
			// The lock moved (a new run was claimed) since we read it.
			Err(w, http.StatusConflict, errRerunInProgress)
			return
		}
	}
	// An explicit human re-run starts with a fresh consecutive-failure budget.
	if err := h.q.ResetTaskFailureCount(r.Context(), taskID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.publishTaskUpdated(taskID)
	h.wakeDispatcher()
	w.WriteHeader(http.StatusNoContent)
}

// ApplySourceUpdate applies the issue edit held by the importer after the task
// was approved (see tasksource), overwriting the task's title, description and
// type with the held text and clearing it. 404 for an unknown task; 409 when
// no edit is pending. Responds with the updated task.
func (h *TasksHandler) ApplySourceUpdate(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	pending, err := h.q.GetTaskSourcePending(r.Context(), taskID)
	if err != nil || pending.Dismissed != 0 {
		Err(w, http.StatusConflict, "task has no pending source update")
		return
	}
	if err := h.setSourceBaseline(r.Context(), taskID, pending); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := h.q.UpdateTaskFromSource(r.Context(), gen.UpdateTaskFromSourceParams{
		Title: pending.Title, Description: pending.Description, Type: pending.Type, ID: taskID,
	}); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := h.q.DeleteTaskSourcePending(r.Context(), taskID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	slog.Info("source update applied", "task_id", taskID, "actor", middleware.ActorFromContext(r.Context()))
	h.publishTaskUpdated(taskID)
	h.respondTask(w, r, taskID)
}

// DiscardSourceUpdate dismisses the held issue edit without applying it. The
// same upstream text is not held again; a further edit is. 404 for an unknown
// task; 409 when no edit is pending. Responds with the task.
func (h *TasksHandler) DiscardSourceUpdate(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	n, err := h.q.DismissTaskSourcePending(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n == 0 {
		Err(w, http.StatusConflict, "task has no pending source update")
		return
	}
	if p, err := h.q.GetTaskSourcePending(r.Context(), taskID); err == nil {
		if err := h.setSourceBaseline(r.Context(), taskID, p); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	slog.Info("source update discarded", "task_id", taskID, "actor", middleware.ActorFromContext(r.Context()))
	h.publishTaskUpdated(taskID)
	h.respondTask(w, r, taskID)
}

// publishTaskCreated announces a task created through the REST API.
func (h *TasksHandler) publishTaskCreated(t gen.Task) {
	if h.pub != nil {
		h.pub.Publish(wsevent.TypeTaskCreated, wsevent.TaskCreated{ID: t.ID, Title: t.Title, Label: t.Label, RepoID: t.RepoID})
	}
}

// publishTaskDeleted announces that a task row was removed.
func (h *TasksHandler) publishTaskDeleted(taskID string) {
	if h.pub != nil {
		h.pub.Publish(wsevent.TypeTaskDeleted, wsevent.TaskDeleted{ID: taskID})
	}
}

func (h *TasksHandler) publishTaskUpdated(taskID string) {
	if h.pub != nil {
		h.pub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: taskID})
	}
}

func (h *TasksHandler) respondTask(w http.ResponseWriter, r *http.Request, taskID string) {
	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to fetch task")
		return
	}
	ids := []string{taskID}
	resp := applySideEffects(toTaskResponse(task), h.sideEffectMap(r.Context(), ids))
	resp = applySourcePending(resp, h.sourcePendingMap(r.Context(), ids))
	resp = applyPRReview(resp, h.prReviewMap(r.Context(), ids))
	JSON(w, http.StatusOK, resp)
}

// ListLabelHistory returns the task's label-transition audit trail, oldest
// first. actor_id is the resolved named-token actor for human-triggered
// transitions (see middleware.ActorFromContext), or the agent run ID for
// agent-triggered transitions; it may be null/empty for anonymous/legacy
// single-token auth or system-triggered transitions.
func (h *TasksHandler) ListLabelHistory(w http.ResponseWriter, r *http.Request) {
	history, err := h.q.ListTaskLabelHistory(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, history)
}

// ListSourceComments returns the comment thread ingested from the task's
// source item (e.g. its GitHub issue), oldest first. Ingestion is opt-in per
// repo (issue_comment_sync_enabled), limited to write-access authors, and
// gated by the same issue_sync_update_policy as field updates — see
// tasksource.Importer. Empty (not an error) when the task has no source, the
// repo hasn't opted in, or no sweep has ingested anything yet.
// Route: GET /tasks/{id}/source-comments
func (h *TasksHandler) ListSourceComments(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	comments, err := h.q.ListTaskSourceComments(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if comments == nil {
		comments = []gen.TaskSourceComment{}
	}
	JSON(w, http.StatusOK, comments)
}

// ListHumanDecisions returns the human replies to the task's waiting_human
// runs (oldest first); question-only rows are excluded.
// Route: GET /tasks/{id}/human-decisions
func (h *TasksHandler) ListHumanDecisions(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if _, err := h.q.GetTask(r.Context(), taskID); err != nil {
		Err(w, http.StatusNotFound, "task not found")
		return
	}
	rows, err := h.q.ListTaskHumanDecisions(r.Context(), taskID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []gen.ListTaskHumanDecisionsRow{}
	}
	JSON(w, http.StatusOK, rows)
}

func handleTransitionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, workflow.ErrDesignApproveRequired):
		Err(w, http.StatusConflict, err.Error())
	case errors.Is(err, workflow.ErrNoTransition):
		Err(w, http.StatusBadRequest, "no transition defined between these labels")
	case errors.Is(err, workflow.ErrUnknownLabel):
		Err(w, http.StatusBadRequest, "label does not exist in the task's workflow")
	case errors.Is(err, workflow.ErrGateRequired):
		Err(w, http.StatusForbidden, "transition requires human approval")
	case errors.Is(err, workflow.ErrAgentIgnored):
		Err(w, http.StatusForbidden, "destination label is ignored by agents")
	case errors.Is(err, workflow.ErrStale):
		Err(w, http.StatusConflict, "task label changed concurrently; refresh and retry")
	case errors.Is(err, workflow.ErrTaskNotFound):
		Err(w, http.StatusNotFound, "task not found")
	default:
		Err(w, http.StatusInternalServerError, err.Error())
	}
}

// setSourceBaseline records the shaped issue text a held edit came from as the
// task's sync baseline, so the same issue text is not offered again after the
// edit is applied or discarded. Falls back to the proposed text for rows
// without source text.
func (h *TasksHandler) setSourceBaseline(ctx context.Context, taskID string, p gen.GetTaskSourcePendingRow) error {
	t, d, ty := p.SourceTitle, p.SourceDescription, p.SourceType
	if t == "" && d == "" && ty == "" {
		t, d, ty = p.Title, p.Description, p.Type
	}
	return h.q.UpsertTaskSourceBaseline(ctx, gen.UpsertTaskSourceBaselineParams{
		TaskID: taskID, Title: t, Description: d, Type: ty,
	})
}
