// Package workflow implements the label-based state machine that governs task progression.
package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"sort"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// GateLabel returns a workflow's human-gate landing label — the label a task
// should start on so a human promotes it before an agent picks it up. That is
// the lowest-sort_order agent_ignore label (gate); first is the lowest-sort_order
// label overall, used as a fallback when the workflow defines no agent_ignore
// label. Both are "" when the workflow has no labels. For the default seeded
// workflow the gate is "not_ready"; this generalizes that convention to any
// workflow instead of hard-coding the name.
func GateLabel(labels []gen.WorkflowLabel) (gate, first string) {
	sorted := append([]gen.WorkflowLabel(nil), labels...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].SortOrder < sorted[j].SortOrder })
	for _, l := range sorted {
		if first == "" {
			first = l.Name
		}
		if l.AgentIgnore != 0 {
			return l.Name, first
		}
	}
	return "", first
}

// SuccessTarget returns the unambiguous to_label an agent-triggerable
// transition from fromLabel would land on for the "success" outcome. A
// transition qualifies if its trigger is not "human" and its Path is nil,
// "success", or "either". If zero or more than one transition qualifies, ok
// is false — callers should treat an ambiguous or missing target as "don't
// know" rather than guessing (e.g. skip a WIP-limit check rather than block
// on an uncertain target).
func SuccessTarget(transitions []gen.WorkflowTransition, fromLabel string) (target string, ok bool) {
	found := false
	for _, t := range transitions {
		if t.FromLabel != fromLabel {
			continue
		}
		if t.TriggerType == "human" {
			continue
		}
		if t.Path != nil && *t.Path != "success" && *t.Path != "either" {
			continue
		}
		if found {
			return "", false
		}
		target = t.ToLabel
		found = true
	}
	return target, found
}

// ActorPRFeedbackSync is the reserved actor_id recorded on label moves made by
// ghsync's PR-feedback auto-transition (trigger stays "human"). Readers that
// measure human judgment (gate exits, rule-proposal evidence, escapes) exclude it.
// Must match the literals in config.go, SQL queries, migration 086 and the frontend.
const ActorPRFeedbackSync = "pr-feedback-sync"

// ActorPRReviewSync is the reserved actor_id recorded when a pushed commit on a
// reviewed PR re-opens its review-only task. Excluded from autonomy escapes like
// ActorPRFeedbackSync. Must match config.go and the SQL literals.
const ActorPRReviewSync = "pr-review-sync"

// ActorAutoMerge is the reserved actor_id on the label-history row recorded
// when ATE merges a task's PR itself (auto-merge policy). Like
// ActorPRFeedbackSync it is not a human decision and is excluded from gate
// metrics. Must match config.go, the SQL queries and the frontend.
const ActorAutoMerge = "auto-merge"

// TransitionTrigger identifies who initiated a label change.
type TransitionTrigger string

const (
	TriggerAgent TransitionTrigger = "agent"
	TriggerHuman TransitionTrigger = "human"
	// TriggerSubtasksComplete marks the automatic advance of a parent task once
	// all of its subtasks reach a terminal label and merge back cleanly. It is
	// recorded in task_label_history as its own trigger so the auto-advance is
	// distinguishable from a normal agent/human move. Because it is neither
	// "agent" nor "human", it bypasses the human-gate / agent_ignore checks — the
	// coordinator only ever uses it for a transition it already validated as the
	// parent's agent-success path.
	TriggerSubtasksComplete TransitionTrigger = "subtasks_complete"
)

var (
	ErrNoTransition = errors.New("no transition defined between these labels")
	ErrGateRequired = errors.New("transition requires human approval")
	ErrAgentIgnored = errors.New("label is marked agent_ignore; agents cannot move tasks here")
	ErrTaskNotFound = errors.New("task not found")
	// ErrUnknownLabel means a forced move targeted a label that does not exist
	// in the task's workflow.
	ErrUnknownLabel = errors.New("label does not exist in the task's workflow")
	// ErrStale means the task's label changed out from under this transition
	// between validation and the compare-and-swap write — a concurrent transition
	// won the race. Callers should refresh and retry.
	ErrStale = errors.New("task label changed concurrently; transition is stale")
)

// querier is the subset of gen.Queries the engine needs.
type querier interface {
	GetTask(ctx context.Context, id string) (gen.Task, error)
	GetWorkflow(ctx context.Context, id string) (gen.Workflow, error)
	UpdateTaskLabel(ctx context.Context, arg gen.UpdateTaskLabelParams) (gen.Task, error)
	GetWorkflowTransition(ctx context.Context, arg gen.GetWorkflowTransitionParams) (gen.WorkflowTransition, error)
	ListWorkflowTransitions(ctx context.Context, workflowID string) ([]gen.WorkflowTransition, error)
	ListWorkflowLabels(ctx context.Context, workflowID string) ([]gen.WorkflowLabel, error)
	CreateTaskLabelHistory(ctx context.Context, arg gen.CreateTaskLabelHistoryParams) error
	ListTaskDependents(ctx context.Context, dependsOnTaskID string) ([]gen.ListTaskDependentsRow, error)
}

// Publisher publishes a workflow event (e.g. to the WebSocket hub).
// The payload is a map that can be JSON-encoded by the caller.
type Publisher interface {
	Publish(eventType string, payload any)
}

// Engine validates and executes workflow label transitions.
type Engine struct {
	db  *sql.DB
	q   querier
	pub Publisher
	sq  *gen.Queries
	// wake nudges the side-effect worker right after a transition enqueues work.
	wake chan struct{}

	// OnTerminal, if set, makes a transition into a terminal label enqueue a
	// "terminal" side effect, which the worker (RunSideEffects) runs shortly
	// after the transition commits. Used to push the task's branch and tear down
	// its worktree. The task passed in is re-read when the effect runs. A
	// returned error is recorded and the effect retried with backoff.
	OnTerminal func(ctx context.Context, task gen.Task) error
	// OnTransitioned, if set, is called after a label transition commits. It
	// must not block; used to wake the dispatcher so the next stage starts
	// without waiting for the sweep tick. Set before the engine is shared.
	OnTransitioned func(taskID, from, to string)
	// OnSideEffectFailed, if set, is called after a terminal or create_pr
	// effect is parked as permanently failed (ADR 0041 stage 6: a foreign
	// child whose PR could not land may make its parent a partial change set).
	// Runs synchronously on the worker; keep it cheap.
	OnSideEffectFailed func(ctx context.Context, taskID string)
	// OnLeaveNotReady, if set, makes a transition off the workflow's human-gate
	// label (the label GateLabel resolves to, "not_ready" for the default
	// workflow) enqueue a "leave_not_ready" side effect. Used to apply an "agent
	// is already working on this" signal to an imported task's source issue.
	OnLeaveNotReady func(ctx context.Context, task gen.Task) error
	// OnCreatePR, if set, makes a transition into a label marked create_pr
	// enqueue a "create_pr" side effect, regardless of who triggered the move.
	// Used to push the task's branch and open a pull request.
	OnCreatePR func(ctx context.Context, task gen.Task) error
	// OnPRReviewPost, if set, makes a transition of a review-only PR task
	// (forge.IsReviewSource) into a terminal label enqueue a "pr_review_post"
	// side effect that posts the agent's review on the PR.
	OnPRReviewPost func(ctx context.Context, task gen.Task) error

	// OnAutoMerge runs the "auto_merge" side effect enqueued by
	// EnqueueAutoMerge: merge the task's PR through the forge. Wrap errors in
	// Permanent when a retry cannot help (e.g. branch protection refused).
	OnAutoMerge func(ctx context.Context, task gen.Task) error
	// OnReviewReply, if set, runs the "review_reply" side effect enqueued by
	// EnqueueReviewReply: it posts the agent's resolutions of ingested forge
	// review comments onto their threads (see internal/reviewreply).
	OnReviewReply func(ctx context.Context, task gen.Task) error
	// OnChangeSetLinks, if set, runs the "change_set_links" side effect enqueued
	// by EnqueueChangeSetLinks: it refreshes the change-set section of the task's
	// PR body (see prflow.Service.SyncChangeSetLinks).
	OnChangeSetLinks func(ctx context.Context, task gen.Task) error

	// SideEffectBackoff returns the delay before the next attempt after the given
	// number of failed attempts (1-based). Nil uses DefaultSideEffectBackoff.
	SideEffectBackoff func(attempts int) time.Duration
	// SideEffectTimeout bounds one execution of a hook. Zero uses
	// DefaultSideEffectTimeout.
	SideEffectTimeout time.Duration
}

// New creates a new Engine.
func New(db *sql.DB, pub Publisher) *Engine {
	return &Engine{db: db, q: gen.New(db), sq: gen.New(db), pub: pub, wake: make(chan struct{}, 1)}
}

// Transition validates and executes a label change for a task.
//
//   - Returns ErrNoTransition if (from→to) is not defined in the workflow.
//   - Returns ErrGateRequired if the transition requires human input but trigger is agent.
//   - Returns ErrAgentIgnored if the destination label has agent_ignore set (except a design_gate label).
func (e *Engine) Transition(ctx context.Context, taskID, toLabel string, trigger TransitionTrigger, actorID, note string) error {
	return e.TransitionExpecting(ctx, taskID, toLabel, trigger, actorID, note, "")
}

// TransitionExpecting is Transition with an optional expected from-label. When
// expectedFrom is non-empty and the task is no longer on that label, the
// transition is refused with ErrStale instead of being resolved against
// whatever label the task is on now. Agent-triggered transitions use this to
// pass the label the run was dispatched on, so an agent outcome can never be
// applied on top of a human move that landed after the run finished. The
// final UPDATE is already a compare-and-swap on the label, so the check is
// atomic. An empty expectedFrom behaves exactly like Transition.
func (e *Engine) TransitionExpecting(ctx context.Context, taskID, toLabel string, trigger TransitionTrigger, actorID, note, expectedFrom string) error {
	return e.transition(ctx, taskID, toLabel, trigger, actorID, note, expectedFrom, false)
}

// ForcedNotePrefix is prepended to the note of every label move made through
// ForceTransition, so the forced move is visible in task_label_history.
const ForcedNotePrefix = "Forced move"

// ForceTransition moves a task to any label of its workflow, bypassing the
// transition table (an escape hatch for wedged tasks). It is human-only by
// construction: the trigger recorded is always TriggerHuman. Everything else
// matches Transition: the compare-and-swap label update, clearing
// active_agent_run_id, the history row, the task.label_changed event, and the
// side-effect outbox rows (see OnTerminal / OnCreatePR / OnLeaveNotReady). The history note is
// ForcedNotePrefix, followed by ": " and the caller's note when non-empty.
// Returns ErrUnknownLabel if toLabel is not a label of the task's workflow.
// Like Transition, it refuses a design gate -> success move (ErrDesignApproveRequired).
// Callers are responsible for refusing the move while an agent run is live.
func (e *Engine) ForceTransition(ctx context.Context, taskID, toLabel, actorID, note string) error {
	n := ForcedNotePrefix
	if note != "" {
		n += ": " + note
	}
	return e.transition(ctx, taskID, toLabel, TriggerHuman, actorID, n, "", true)
}

func (e *Engine) transition(ctx context.Context, taskID, toLabel string, trigger TransitionTrigger, actorID, note, expectedFrom string, force bool) error {
	task, err := e.q.GetTask(ctx, taskID)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	if expectedFrom != "" && task.Label != expectedFrom {
		return fmt.Errorf("%w: task is on %q, expected %q", ErrStale, task.Label, expectedFrom)
	}

	wf, err := e.q.GetWorkflow(ctx, task.WorkflowID)
	if err != nil {
		return fmt.Errorf("load workflow: %w", err)
	}
	labels, err := e.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return fmt.Errorf("list labels: %w", err)
	}
	if wf.Kind == KindDesign {
		// Taking the gate's success transition finishes the design, so only the
		// design approve flow (which creates build tasks, with its own SQL) may.
		// Applies to forced moves too.
		trs, err := e.q.ListWorkflowTransitions(ctx, task.WorkflowID)
		if err != nil {
			return fmt.Errorf("list transitions: %w", err)
		}
		gate, targets := DesignGateSuccessTargets(labels, trs)
		if gate != "" && task.Label == gate && targets[toLabel] {
			return designApproveRequiredErr(toLabel)
		}
	}

	if !force {
		trans, err := e.q.GetWorkflowTransition(ctx, gen.GetWorkflowTransitionParams{
			WorkflowID: task.WorkflowID,
			FromLabel:  task.Label,
			ToLabel:    toLabel,
		})
		if err != nil {
			return ErrNoTransition
		}

		if trigger == TriggerAgent && trans.TriggerType == "human" {
			return ErrGateRequired
		}
	}

	toIsTerminal := false
	toCreatePR := false
	found := false
	for _, l := range labels {
		if l.Name == toLabel {
			found = true
			// design_gate labels are agent_ignore (no agent is dispatched there; exits
			// are human-only) but agents may move a task in: the critic hands off.
			if l.AgentIgnore != 0 && l.DesignGate == 0 && trigger == TriggerAgent {
				return ErrAgentIgnored
			}
			toIsTerminal = l.IsTerminal != 0
			toCreatePR = l.CreatePr != 0
		}
	}
	if force && !found {
		return ErrUnknownLabel
	}

	fromLabel := task.Label

	notePtr := (*string)(nil)
	if note != "" {
		notePtr = &note
	}
	actorPtr := (*string)(nil)
	if actorID != "" {
		actorPtr = &actorID
	}

	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	tq := gen.New(tx)
	// Compare-and-swap on the label: only update if the task is still on the
	// label we validated against (fromLabel). If a concurrent transition already
	// moved it, this matches 0 rows and we report a stale conflict rather than
	// silently clobbering the other write. Run as raw SQL (mirroring the
	// generated UpdateTaskLabel, plus the `AND label = ?` guard and always
	// clearing active_agent_run_id) because sqlc's SQLite analyzer miscompiles
	// this particular query — see the byte-offset note on SearchTasksPage.
	//
	// active_agent_run_id is intentionally cleared unconditionally here (not
	// scoped to a specific run id): this transition is the authoritative label
	// move for the task, and releasing the lock is part of moving the task off
	// whatever run currently holds it, whoever that is. The ownership guarantee
	// against a *finished* run wiping a *newer* run's lock lives instead in
	// ClearActiveAgentRunIfOwner (used by every run-owned cleanup path) plus the
	// MoveLabel handler refusing a human transition while a run is `running`
	// (see issue #244) — scoping the CAS clear itself to a run id would either
	// be a no-op (human transitions carry no run id) or wrongly reject the
	// agent's own transition.
	res, err := tx.ExecContext(ctx,
		`UPDATE tasks SET label = ?, current_agent_run_id = ?, active_agent_run_id = NULL, consecutive_failure_count = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND label = ?`,
		toLabel, task.CurrentAgentRunID, taskID, fromLabel)
	if err != nil {
		return fmt.Errorf("update task label: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("update task label: %w", err)
	} else if n == 0 {
		return ErrStale
	}
	if err := tq.CreateTaskLabelHistory(ctx, gen.CreateTaskLabelHistoryParams{
		ID:        uuid.NewString(),
		TaskID:    taskID,
		FromLabel: &fromLabel,
		ToLabel:   toLabel,
		Trigger:   string(trigger),
		ActorID:   actorPtr,
		Note:      notePtr,
	}); err != nil {
		return fmt.Errorf("record history: %w", err)
	}
	// Side effects are written to the outbox in the same transaction as the
	// label change, so they exist if and only if the move committed. The worker
	// runs them out of band; nothing here waits on git or the forge.
	var effects []string
	if toIsTerminal && e.OnTerminal != nil {
		effects = append(effects, SideEffectTerminal)
	}
	if toIsTerminal && e.OnPRReviewPost != nil && forge.IsReviewSource(task.Source) {
		effects = append(effects, SideEffectPRReviewPost)
	}
	if toCreatePR && e.OnCreatePR != nil {
		effects = append(effects, SideEffectCreatePR)
	}
	// Enqueue leave_not_ready when a task first moves off the workflow's
	// human-gate label (GateLabel). We deliberately key only on the real
	// agent_ignore gate, not GateLabel's first-label fallback: the
	// "agent-in-progress" write-back signals that a task has left a human-review
	// column, which is only meaningful when such a column exists.
	if gate, _ := GateLabel(labels); gate != "" && fromLabel == gate && toLabel != gate && e.OnLeaveNotReady != nil {
		effects = append(effects, SideEffectLeaveNotReady)
	}
	for _, kind := range effects {
		if err := tq.EnqueueTaskSideEffect(ctx, gen.EnqueueTaskSideEffectParams{
			ID:     uuid.NewString(),
			TaskID: taskID,
			Kind:   kind,
		}); err != nil {
			return fmt.Errorf("enqueue %s side effect: %w", kind, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if len(effects) > 0 {
		e.nudgeWorker()
	}
	if e.OnTransitioned != nil {
		e.OnTransitioned(taskID, fromLabel, toLabel)
	}

	if e.pub != nil {
		e.pub.Publish(wsevent.TypeTaskLabelChanged, wsevent.TaskLabelChanged{
			TaskID: taskID,
			From:   fromLabel,
			To:     toLabel,
			Note:   note,
		})
		// A label change can satisfy or un-satisfy edges that point at this task
		// (e.g. moving into or out of a terminal label). Nudge dependents so their
		// "blocked by N" badges refresh live instead of going stale on the board.
		if deps, derr := e.q.ListTaskDependents(ctx, taskID); derr == nil {
			for _, d := range deps {
				e.pub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: d.TaskID})
			}
		}
	}

	return nil
}

// AvailableTransitions returns the labels a task can move to from its current state,
// filtered to those permitted for the given trigger type.
func (e *Engine) AvailableTransitions(ctx context.Context, taskID string, trigger TransitionTrigger) ([]string, error) {
	task, err := e.q.GetTask(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	all, err := e.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return nil, fmt.Errorf("list transitions: %w", err)
	}

	var out []string
	for _, t := range all {
		if t.FromLabel != task.Label {
			continue
		}
		if trigger == TriggerAgent && t.TriggerType == "human" {
			continue
		}
		out = append(out, t.ToLabel)
	}
	return out, nil
}

// AgentPickupLabels returns all labels in a workflow where agents are allowed to
// initiate transitions (trigger_type = 'agent' or 'both') and the label itself
// is not marked agent_ignore.
func (e *Engine) AgentPickupLabels(ctx context.Context, workflowID string) ([]string, error) {
	labels, err := e.q.ListWorkflowLabels(ctx, workflowID)
	if err != nil {
		return nil, fmt.Errorf("list labels: %w", err)
	}
	agentIgnored := map[string]bool{}
	for _, l := range labels {
		if l.AgentIgnore != 0 {
			agentIgnored[l.Name] = true
		}
	}

	transitions, err := e.q.ListWorkflowTransitions(ctx, workflowID)
	if err != nil {
		return nil, fmt.Errorf("list transitions: %w", err)
	}

	seen := map[string]bool{}
	var out []string
	for _, t := range transitions {
		if t.TriggerType == "human" {
			continue
		}
		if agentIgnored[t.FromLabel] {
			continue
		}
		if !seen[t.FromLabel] {
			seen[t.FromLabel] = true
			out = append(out, t.FromLabel)
		}
	}
	return out, nil
}

// IsHumanGateLabel reports whether labelName is a "human gate" within the
// workflow described by labels/transitions: a label a task can be sitting on
// where nothing but a human can move it forward. This is the Go twin of
// frontend/src/lib/humanGate.ts's isHumanGateLabel — keep the two in sync;
// see that file's doc comment for the rationale behind each rule.
//
// Rules:
//   - A terminal label (IsTerminal) is never a gate — the task is done, not
//     stuck waiting on a person.
//   - A label with AgentIgnore set is always a gate: the dispatcher will
//     never pick up a task sitting on it, regardless of what transitions
//     exist.
//   - Otherwise, the label is a gate only if it has at least one outgoing
//     transition and every outgoing transition has TriggerType "human" (no
//     agent/both edge the dispatcher could take on its own). A label with
//     zero outgoing transitions is a dead end, not a human gate.
//
// Returns false if labelName does not exist in labels.
func IsHumanGateLabel(labels []gen.WorkflowLabel, transitions []gen.WorkflowTransition, labelName string) bool {
	var label *gen.WorkflowLabel
	for i := range labels {
		if labels[i].Name == labelName {
			label = &labels[i]
			break
		}
	}
	if label == nil {
		return false
	}
	if label.IsTerminal != 0 {
		return false
	}
	if label.AgentIgnore != 0 {
		return true
	}

	found := false
	for _, t := range transitions {
		if t.FromLabel != labelName {
			continue
		}
		found = true
		if t.TriggerType != "human" {
			return false
		}
	}
	return found
}
