package handlers

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/automerge"
	"github.com/myinisjap/agent-task-editor/backend/internal/intakecheck"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// taskResponse is a JSON-serialization wrapper for gen.Task that ensures the
// Attachments field is emitted as a JSON array ([]string) rather than a raw
// JSON string.  gen.Task stores Attachments as a string column containing a
// JSON-encoded array; embedding the struct and shadowing the field with
// json.RawMessage lets us pass the stored JSON bytes through as-is.
type taskResponse struct {
	// DesignTitle is derived: title of the design this task was created from.
	DesignTitle string `json:"design_title"`
	gen.Task
	Attachments json.RawMessage `json:"attachments"`
	Paused      bool            `json:"paused"`
	Archived    bool            `json:"archived"`
	AlwaysAsk   bool            `json:"always_ask"`
	// Derived dependency counts (Mechanism 1). BlockedByCount is the number of
	// this task's blockers whose edges are still unsatisfied; BlockingCount is
	// the number of tasks that depend on it. Both are computed at read time.
	BlockedByCount int64 `json:"blocked_by_count"`
	BlockingCount  int64 `json:"blocking_count"`
	// Derived subtask rollup (Mechanism 2), non-zero only for parent tasks.
	// SubtaskTotal is the number of children; SubtaskDone is how many sit on a
	// terminal label; SubtaskConflicts is how many are in merge_conflict.
	SubtaskTotal     int64 `json:"subtask_total"`
	SubtaskDone      int64 `json:"subtask_done"`
	SubtaskConflicts int64 `json:"subtask_conflicts"`
	// ChangeSetRepoCount is the number of distinct repos across a multi-repo
	// parent and its non-archived children (>= 2), or 0 for every other task
	// (ADR 0041). Derived on read.
	ChangeSetRepoCount int64 `json:"change_set_repo_count"`
	// DesignRevisionNumber is the latest design revision number, or 0 when the
	// task has none. Derived on read.
	DesignRevisionNumber int64 `json:"design_revision_number"`
	// ForeignChild is true when this task is a child whose repo differs from
	// its parent's (a change-set member, ADR 0041). Derived on read.
	ForeignChild bool `json:"foreign_child"`
	// RolledUpCostUsd is the parent's own cost plus the cost of all its
	// children's runs (archived children included). Set only by GET
	// /tasks/{id}, and only for a task with children. No cap is enforced.
	RolledUpCostUsd *float64 `json:"rolled_up_cost_usd,omitempty"`
	// QueuePosition is a derived, read-time 0-based rank in the current
	// agent-pickup queue (priority DESC, created_at ASC), among tasks
	// currently eligible for dispatch. Nil when the task is not currently
	// pickup-eligible (e.g. blocked, paused, archived, already running, or on
	// a non-agent-triggerable label).
	QueuePosition *int `json:"queue_position"`
	// CumulativeCostUsd is the task's lifetime recorded cost across every run
	// regardless of status (SumTaskCost), matching how the dispatcher's
	// cost-budget guard counts spend. Only populated on the single-task GET
	// (Get), since GET /tasks/{id}/runs is now paginated and a client-side sum
	// over one page of runs would silently undercount once a task has more
	// runs than fit on a page (see TaskHeader's cost badge). Omitted (zero
	// value) on list responses to avoid an extra query per row.
	CumulativeCostUsd float64 `json:"cumulative_cost_usd"`
	// BlockReason is a derived, read-time explanation of why this task isn't
	// currently being dispatched (e.g. paused, rate-limited, cost budget
	// exhausted — see agent.BlockReason). Nil when the task isn't currently a
	// dispatch candidate, or is a candidate with no active block (i.e. it's
	// simply next in line — see QueuePosition, a separate concern). Only the
	// first reason the dispatcher would hit is reported, not the full set.
	BlockReason *agent.BlockReason `json:"block_reason,omitempty"`
	// ActiveRunStatus is the derived, read-time status of the run holding the
	// task's re-dispatch lock (active_agent_run_id): pending, running or
	// waiting_human. active_agent_run_id stays set for waiting_human runs by
	// design, so clients use this to tell "agent working" from "needs a
	// human". Omitted when the task has no active run.
	ActiveRunStatus string `json:"active_run_status,omitempty"`
	// MatchedRuleName is the display name of the intake rule referenced by
	// MatchedRuleID (embedded via gen.Task), resolved at read time so the UI
	// can show "Created by rule <name>" without a second round trip. Nil
	// when MatchedRuleID is nil, or if the rule was since deleted (the
	// column's ON DELETE SET NULL means that combination shouldn't persist,
	// but a lookup miss degrades gracefully to omitting the name rather than
	// erroring the whole task response). Only populated on the single-task
	// GET, mirroring CumulativeCostUsd.
	MatchedRuleName *string `json:"matched_rule_name,omitempty"`
	// SideEffects lists the task's outstanding post-transition side effects
	// (push, PR creation, issue write-back) from the durable outbox: waiting,
	// retrying after a failure, or failed for good. Always an array; empty
	// when nothing is outstanding. Populated on the list and single-task GET.
	SideEffects []sideEffectResponse `json:"side_effects"`
	// AutoMerge is the latest auto-merge evaluation of the task's open PR
	// ("Auto-merge when green" state and, when blocked, why). Nil when the
	// repo's auto-merge policy does not apply to the task.
	AutoMerge *autoMergeResponse `json:"auto_merge"`
	// MergeOrderPending lists change-set predecessors whose PR has not merged
	// yet, for a foreign child whose own PR is open (ADR 0041 stage 6). Advisory
	// only: manual merges are never blocked. Always an array.
	MergeOrderPending []mergeOrderPred `json:"merge_order_pending"`
	// SourcePendingUpdate is an upstream issue edit the importer held back
	// because a human had already approved the task. Nil when none is pending.
	// Applied or discarded via /tasks/{id}/source-update.
	SourcePendingUpdate *sourcePendingResponse `json:"source_pending_update"`
	// PossibleDuplicates are open, non-archived tasks in the same repo with a
	// similar title/description (deterministic, computed on read, never stored).
	// Populated on the single-task GET and create; an empty array elsewhere.
	PossibleDuplicates []intakecheck.Match `json:"possible_duplicates"`
	// IntakeVerdict is the latest finished assistant verdict (ready |
	// needs_detail), "" when there is none. Advisory; not part of needs-you.
	IntakeVerdict string `json:"intake_verdict"`
	// FileScope is the subtask's declared file globs (always an array).
	FileScope []string `json:"file_scope"`
	// IntegrationStatus is a parent's integration state: "", "pending" or "done".
	IntegrationStatus string `json:"integration_status"`
	// PRReview is the source PR state of a review-only PR task (source
	// github_pr/gitea_pr); nil for every other task.
	PRReview *prReviewResponse `json:"pr_review"`
}

// sourcePendingResponse is the wire form of one task_source_pending row.
type sourcePendingResponse struct {
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Type        string    `json:"type"`
	CreatedAt   time.Time `json:"created_at"`
}

// sourcePendingMap fetches the undismissed held source edits for the given
// task ids in one query, keyed by task id.
func (h *TasksHandler) sourcePendingMap(ctx context.Context, ids []string) map[string]sourcePendingResponse {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskSourcePendingForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]sourcePendingResponse, len(rows))
	for _, r := range rows {
		m[r.TaskID] = sourcePendingResponse{Title: r.Title, Description: r.Description, Type: r.Type, CreatedAt: r.CreatedAt}
	}
	return m
}

// applySourcePending sets the held source edit on a response.
func applySourcePending(resp taskResponse, m map[string]sourcePendingResponse) taskResponse {
	if p, ok := m[resp.ID]; ok {
		resp.SourcePendingUpdate = &p
	}
	return resp
}

// sideEffectResponse is the wire form of one outstanding task_side_effects row.
type sideEffectResponse struct {
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	Attempts  int64     `json:"attempts"`
	NextAt    time.Time `json:"next_at"`
	LastError *string   `json:"last_error"`
}

// sideEffectMap fetches the outstanding side effects for the given task ids in
// one query, keyed by task id.
func (h *TasksHandler) sideEffectMap(ctx context.Context, ids []string) map[string][]sideEffectResponse {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskSideEffectsForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string][]sideEffectResponse)
	for _, r := range rows {
		m[r.TaskID] = append(m[r.TaskID], sideEffectResponse{Kind: r.Kind, Status: r.Status, Attempts: r.Attempts, NextAt: r.NextAt, LastError: r.LastError})
	}
	return m
}

// applySideEffects sets the outstanding side effects on a response.
func applySideEffects(resp taskResponse, m map[string][]sideEffectResponse) taskResponse {
	if effects, ok := m[resp.ID]; ok {
		resp.SideEffects = effects
	}
	return resp
}

// autoMergeResponse is the wire form of a task_auto_merge row.
type autoMergeResponse struct {
	// State is "waiting" (blocked, see Reason/Message) or "merging" (queued).
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// autoMergeMap fetches the auto-merge verdicts for the given task ids.
func (h *TasksHandler) autoMergeMap(ctx context.Context, ids []string) map[string]*autoMergeResponse {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskAutoMergeForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]*autoMergeResponse, len(rows))
	for _, r := range rows {
		m[r.TaskID] = &autoMergeResponse{State: r.State, Reason: r.Reason, Message: r.Message}
	}
	return m
}

// applyAutoMerge sets the auto-merge verdict on a response.
func applyAutoMerge(resp taskResponse, m map[string]*autoMergeResponse) taskResponse {
	if v, ok := m[resp.ID]; ok {
		resp.AutoMerge = v
	}
	return resp
}

// toTaskResponse converts a gen.Task to its wire representation.  If the
// stored attachments string is not valid JSON it falls back to an empty array
// so the frontend always receives a proper array. Paused is stored as a
// SQLite INTEGER (0/1) but shadowed here as a real JSON boolean since it is a
// primary, user-facing flag.
func toTaskResponse(t gen.Task) taskResponse {
	raw := json.RawMessage(t.Attachments)
	// Validate that the stored value is actually parseable JSON; fall back to
	// an empty array if it is not (e.g. the column was never set).
	var probe []string
	if err := json.Unmarshal(raw, &probe); err != nil {
		raw = json.RawMessage("[]")
	}
	return taskResponse{Task: t, Attachments: raw, Paused: t.Paused != 0, Archived: t.Archived != 0, AlwaysAsk: t.AlwaysAsk != 0, SideEffects: []sideEffectResponse{}, MergeOrderPending: []mergeOrderPred{}, FileScope: []string{}, PossibleDuplicates: []intakecheck.Match{}}
}

// toTaskResponses converts a slice of gen.Task values.
func toTaskResponses(tasks []gen.Task) []taskResponse {
	out := make([]taskResponse, len(tasks))
	for i, t := range tasks {
		out[i] = toTaskResponse(t)
	}
	return out
}

// depCounts pairs a task's derived dependency counts.
type depCounts struct {
	blockedBy int64
	blocking  int64
}

// dependencyCountMap fetches derived dependency counts for the given task
// ids, keyed by task id. Tasks absent from the map have zero of both. One
// query serves the whole set of ids (a page, or a single task) so the board
// avoids N+1 without scanning tasks outside the current response.
func (h *TasksHandler) dependencyCountMap(ctx context.Context, ids []string) map[string]depCounts {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskDependencyCountsForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]depCounts, len(rows))
	for _, row := range rows {
		m[row.TaskID] = depCounts{blockedBy: row.BlockedByCount, blocking: row.BlockingCount}
	}
	return m
}

// applyDepCounts sets the derived counts on a response from the map.
func applyDepCounts(resp taskResponse, counts map[string]depCounts) taskResponse {
	if c, ok := counts[resp.ID]; ok {
		resp.BlockedByCount = c.blockedBy
		resp.BlockingCount = c.blocking
	}
	return resp
}

// subtaskRollup pairs a parent's derived child counts.
type subtaskRollup struct {
	total        int64
	done         int64
	conflicts    int64
	foreignRepos int64
}

// subtaskRollupMap fetches per-parent child rollups keyed by parent id, for
// the given set of (potential parent) task ids. Parents absent from the map
// have no children. One query serves the whole set of ids (a page, or a
// single task) instead of self-joining the entire tasks table.
func (h *TasksHandler) subtaskRollupMap(ctx context.Context, ids []string) map[string]subtaskRollup {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListSubtaskRollupsForParents(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]subtaskRollup, len(rows))
	for _, row := range rows {
		m[row.ParentID] = subtaskRollup{
			total:        row.Total,
			done:         floatPtrToInt(row.Done),
			conflicts:    floatPtrToInt(row.Conflicts),
			foreignRepos: row.ForeignRepos,
		}
	}
	return m
}

// floatPtrToInt converts a nullable SQLite SUM (returned as *float64) to int64.
func floatPtrToInt(f *float64) int64 {
	if f == nil {
		return 0
	}
	return int64(*f)
}

// designRevisionMap returns the latest design revision number per task id.
// Best effort: nil on error.
func (h *TasksHandler) designRevisionMap(ctx context.Context) map[string]int64 {
	rows, err := h.q.ListLatestDesignRevisionNumbers(ctx)
	if err != nil || len(rows) == 0 {
		return nil
	}
	m := make(map[string]int64, len(rows))
	for _, r := range rows {
		m[r.TaskID] = r.Number
	}
	return m
}

func applyDesignRevision(resp taskResponse, revs map[string]int64) taskResponse {
	resp.DesignRevisionNumber = revs[resp.ID]
	return resp
}

// applyRollup sets the derived subtask rollup on a response from the map.
func applyRollup(resp taskResponse, rollups map[string]subtaskRollup) taskResponse {
	if r, ok := rollups[resp.ID]; ok {
		resp.SubtaskTotal = r.total
		resp.SubtaskDone = r.done
		resp.SubtaskConflicts = r.conflicts
		if r.foreignRepos > 0 {
			resp.ChangeSetRepoCount = r.foreignRepos + 1
		}
	}
	return resp
}

// queuePositionMap fetches the current agent-pickup queue (already ordered by
// priority DESC, created_at ASC by ListAgentPickupTasks) and returns each
// task's 0-based rank in it, keyed by task id. Tasks not currently eligible
// for dispatch (blocked, paused, archived, already running, etc.) are absent
// from the map. One query serves a whole page, mirroring dependencyCountMap.
//
// Unlike dependencyCountMap/subtaskRollupMap, this is intentionally NOT
// scoped to the requested page's ids: a task's queue position is its rank
// among *all* currently pickup-eligible tasks, so computing it requires the
// full ordered candidate set regardless of which page is being rendered.
// This keeps ListAgentPickupTasks unfiltered by design; the indexes added in
// migration 048 (plus the existing task_dependencies/workflow_labels/
// workflow_transitions indexes) keep that query's per-candidate subqueries
// cheap. Narrowing this is a separate, larger change (e.g. capping/paginating
// the queue itself) and is out of scope here.
//
// The map is only populated when the worker pool has no free slot (i.e. the
// task would actually have to wait its turn). When the pool has idle
// capacity — or no pool is wired at all (h.canceller nil, e.g. in tests) —
// an eligible task will be picked up on the next sweep rather than sitting
// in a real queue, so it's not surfaced as "queued" and this returns nil.
//
// Saturated counts queued and reserved slots too, so tasks whose runs are
// already queued in the pool (pending, locked) are ranked ahead of the
// pickup list.
func (h *TasksHandler) queuePositionMap(ctx context.Context) map[string]int {
	if h.canceller == nil || !h.canceller.Saturated() {
		return nil
	}
	tasks, err := h.q.ListAgentPickupTasks(ctx)
	if err != nil {
		return nil
	}
	m := make(map[string]int, len(tasks))
	// Runs already queued in the pool start first, in the pool's order; the
	// pickup-eligible tasks follow behind them.
	offset := 0
	for _, runID := range h.canceller.QueuedRunIDs() {
		run, rerr := h.q.GetAgentRun(ctx, runID)
		if rerr != nil {
			continue
		}
		m[run.TaskID] = offset
		offset++
	}
	for i, t := range tasks {
		m[t.ID] = offset + i
	}
	return m
}

// applyQueuePosition sets the derived queue position on a response from the
// map, leaving it nil when the task is not currently pickup-eligible.
func applyQueuePosition(resp taskResponse, positions map[string]int) taskResponse {
	if p, ok := positions[resp.ID]; ok {
		pos := p
		resp.QueuePosition = &pos
	}
	return resp
}

// blockReasonMap resolves the derived BlockReason for each of the given
// tasks in one shared-state pass (see agent.BlockReasonResolver), keyed by
// task id. Tasks absent from the map either aren't dispatch candidates or
// have no active block. Nil when no resolver is wired (h.blockReasons ==
// nil, e.g. some tests) — mirrors the h.canceller == nil guard elsewhere in
// this file.
func (h *TasksHandler) blockReasonMap(ctx context.Context, tasks []gen.Task) map[string]*agent.BlockReason {
	if h.blockReasons == nil || len(tasks) == 0 {
		return nil
	}
	m, err := h.blockReasons.ResolveMany(ctx, tasks)
	if err != nil {
		return nil
	}
	return m
}

// applyBlockReason sets the derived block reason on a response from the map,
// leaving it nil when the task has none.
func applyBlockReason(resp taskResponse, reasons map[string]*agent.BlockReason) taskResponse {
	if reason, ok := reasons[resp.ID]; ok {
		resp.BlockReason = reason
	}
	return resp
}

// activeRunStatusMap fetches the status of each given task's active agent run
// in one query, keyed by task id. Tasks with no active run are absent.
func (h *TasksHandler) activeRunStatusMap(ctx context.Context, ids []string) map[string]string {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListActiveRunStatusesForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]string, len(rows))
	for _, row := range rows {
		m[row.TaskID] = row.Status
	}
	return m
}

// applyActiveRunStatus sets the derived active run status on a response.
func applyActiveRunStatus(resp taskResponse, statuses map[string]string) taskResponse {
	if s, ok := statuses[resp.ID]; ok {
		resp.ActiveRunStatus = s
	}
	return resp
}

// fanoutMap fetches file scope / integration status for the given task ids in
// one query, keyed by task id.
func (h *TasksHandler) fanoutMap(ctx context.Context, ids []string) map[string]gen.TaskFanout {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskFanoutForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]gen.TaskFanout, len(rows))
	for _, r := range rows {
		m[r.TaskID] = r
	}
	return m
}

// applyFanout sets file_scope and integration_status on a response.
func applyFanout(resp taskResponse, m map[string]gen.TaskFanout) taskResponse {
	if f, ok := m[resp.ID]; ok {
		resp.FileScope = splitScope(f.FileScope)
		resp.IntegrationStatus = f.IntegrationStatus
	}
	return resp
}

// splitScope parses the stored newline-joined scope; never nil.
func splitScope(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, "\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// prReviewResponse is the wire form of a task_pr_source row.
type prReviewResponse struct {
	PRURL        string     `json:"pr_url"`
	PRNumber     int64      `json:"pr_number"`
	PRState      string     `json:"pr_state"`
	HeadSHA      string     `json:"head_sha"`
	ReviewedSHA  string     `json:"reviewed_sha"`
	ReviewPosted bool       `json:"review_posted"`
	LastPostedAt *time.Time `json:"last_posted_at"`
	// Stale is true when the PR head moved past the last posted review.
	Stale bool `json:"stale"`
}

// prReviewMap fetches review-only PR metadata for the given task ids in one query.
func (h *TasksHandler) prReviewMap(ctx context.Context, ids []string) map[string]prReviewResponse {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskPRSourcesForTasks(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]prReviewResponse, len(rows))
	for _, r := range rows {
		m[r.TaskID] = prReviewResponse{
			PRURL: r.PrUrl, PRNumber: r.PrNumber, PRState: r.PrState, HeadSHA: r.HeadSha,
			ReviewedSHA: r.ReviewedSha, ReviewPosted: r.ReviewedSha != "", LastPostedAt: r.LastPostedAt,
			Stale: r.HeadSha != r.ReviewedSha,
		}
	}
	return m
}

// applyPRReview sets the review-only PR metadata on a response.
func applyPRReview(resp taskResponse, m map[string]prReviewResponse) taskResponse {
	if p, ok := m[resp.ID]; ok {
		resp.PRReview = &p
	}
	return resp
}

// mergeOrderPred is one unmerged predecessor in a change set's merge order.
type mergeOrderPred struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	PRURL  string `json:"pr_url"`
}

// mergeOrderMap computes, for foreign-child tasks with an open PR, the
// predecessors whose PR has not merged yet. Uses the same definition as
// auto-merge (automerge.PendingPredecessors). Returns nil when nothing applies.
func (h *TasksHandler) mergeOrderMap(ctx context.Context, tasks []gen.Task) map[string][]mergeOrderPred {
	var ids []string
	for _, t := range tasks {
		if t.ParentTaskID != nil && t.GitState == "pr_open" && t.Archived == 0 {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListChangeSetPredecessorsForTasks(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil
	}
	m := map[string][]mergeOrderPred{}
	for _, id := range ids {
		for _, p := range automerge.PendingPredecessors(rows, id) {
			// Home tasks (same repo as the parent) are not change-set members.
			m[id] = append(m[id], mergeOrderPred{TaskID: p.TaskID, Title: p.Title, PRURL: p.PRURL})
		}
	}
	return m
}

// applyMergeOrder sets merge_order_pending on a response.
func applyMergeOrder(resp taskResponse, m map[string][]mergeOrderPred) taskResponse {
	if v, ok := m[resp.ID]; ok {
		resp.MergeOrderPending = v
	}
	return resp
}

// foreignChildMap returns the set of the given task ids that are children in a
// different repo than their parent (ADR 0041).
func (h *TasksHandler) foreignChildMap(ctx context.Context, ids []string) map[string]bool {
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListForeignChildIDsForTasks(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil
	}
	m := make(map[string]bool, len(rows))
	for _, id := range rows {
		m[id] = true
	}
	return m
}

// applyForeignChild sets foreign_child on a response.
func applyForeignChild(resp taskResponse, m map[string]bool) taskResponse {
	if m[resp.ID] {
		resp.ForeignChild = true
	}
	return resp
}

// designTitleMap returns design task titles keyed by id for the responses that
// came from a design. Best effort: nil on error.
func (h *TasksHandler) designTitleMap(ctx context.Context, resps []taskResponse) map[string]string {
	seen := map[string]bool{}
	var ids []string
	for _, r := range resps {
		if r.DesignTaskID != nil && !seen[*r.DesignTaskID] {
			seen[*r.DesignTaskID] = true
			ids = append(ids, *r.DesignTaskID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.q.ListTaskTitlesByIDs(ctx, ids)
	if err != nil {
		return nil
	}
	m := make(map[string]string, len(rows))
	for _, row := range rows {
		m[row.ID] = row.Title
	}
	return m
}

func applyDesignTitle(resp taskResponse, m map[string]string) taskResponse {
	if resp.DesignTaskID != nil {
		resp.DesignTitle = m[*resp.DesignTaskID]
	}
	return resp
}

// taskSummaryResponse is a taskResponse without the two large text fields
// (GET /tasks?view=summary). The shallower nil pointer fields shadow the
// embedded gen.Task ones of the same JSON name and are omitted when nil, so
// the keys are absent rather than empty.
type taskSummaryResponse struct {
	taskResponse
	Description *struct{} `json:"description,omitempty"`
	AgentNotes  *struct{} `json:"agent_notes,omitempty"`
}

func toTaskSummaries(in []taskResponse) []taskSummaryResponse {
	out := make([]taskSummaryResponse, len(in))
	for i, t := range in {
		out[i] = taskSummaryResponse{taskResponse: t}
	}
	return out
}
