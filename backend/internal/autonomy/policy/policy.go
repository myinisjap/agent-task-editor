// Package policy evaluates the autonomy policy when a task lands on a gate and
// acts on approve decisions. It subscribes to task.label_changed through
// notify.FanOut and does all work on one goroutine (Run): recording decisions,
// the hold=0 immediate approval and the periodic sweep of due pending
// approvals are therefore serialized. Approvals go through the engine's shared
// Approve path as a human-equivalent transition with actor "policy".
package policy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy/escape"
	"github.com/myinisjap/agent-task-editor/backend/internal/needsme"
	"github.com/myinisjap/agent-task-editor/backend/internal/reviewbrief"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

const queueCap = 256

// DefaultSweepInterval is how often due pending approvals are looked for.
const DefaultSweepInterval = 10 * time.Second

type event struct {
	taskID  string
	to      string
	recheck bool
}

// Approver is the part of *workflow.Engine the policy needs.
type Approver interface {
	Approve(ctx context.Context, taskID string, o workflow.ApproveOptions) (string, error)
	RunIsLive(ctx context.Context, task gen.Task) bool
}

type publisher interface {
	Publish(eventType string, payload any)
}

// Service is an event subscriber that evaluates and acts on autonomy decisions.
type Service struct {
	q     *gen.Queries
	cache *reviewbrief.Cache
	queue chan event

	approver Approver
	pub      publisher
	rec      *escape.Recorder
	// SweepInterval is the period of the due-approval sweep (default 10s).
	SweepInterval time.Duration
	now           func() time.Time
}

// New creates a Service.
func New(q *gen.Queries) *Service {
	return &Service{q: q, cache: reviewbrief.NewCache(), queue: make(chan event, queueCap),
		SweepInterval: DefaultSweepInterval, now: func() time.Time { return time.Now().UTC() }}
}

// SetApprover wires the engine (built after the Service in main).
func (r *Service) SetApprover(a Approver) { r.approver = a }

// SetPublisher wires the event publisher for the policy's own events. Publish
// only reacts to task.label_changed, so publishing through the fan-out that
// contains this Service cannot loop.
func (r *Service) SetPublisher(p publisher) { r.pub = p }

// SetEscapeRecorder wires the escape recorder used for automatic escape
// sources (a later reject or reopen of a policy-approved task). Without it
// escape detection is off.
func (r *Service) SetEscapeRecorder(rec *escape.Recorder) { r.rec = rec }

func (r *Service) publish(eventType string, payload any) {
	if r.pub != nil {
		r.pub.Publish(eventType, payload)
	}
}

// Publish enqueues label-change events. It never blocks; a full queue drops
// the event.
func (r *Service) Publish(eventType string, payload any) {
	if r == nil || eventType != wsevent.TypeTaskLabelChanged {
		return
	}
	m := wsevent.ToMap(payload)
	taskID, _ := m["task_id"].(string)
	to, _ := m["to"].(string)
	if taskID == "" || to == "" {
		return
	}
	select {
	case r.queue <- event{taskID: taskID, to: to}:
	default:
		slog.Warn("autonomy policy: queue full, dropping event", "task_id", taskID)
	}
}

// Run drains the queue and sweeps due approvals until ctx is cancelled. It
// sweeps once immediately, which makes pending approvals restart-safe.
func (r *Service) Run(ctx context.Context) {
	if r == nil {
		return
	}
	iv := r.SweepInterval
	if iv <= 0 {
		iv = DefaultSweepInterval
	}
	tick := time.NewTicker(iv)
	defer tick.Stop()
	r.Sweep(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.Sweep(ctx)
		case ev := <-r.queue:
			if ev.recheck {
				r.recheckPending(ctx, ev.taskID)
			} else {
				r.Handle(ctx, ev.taskID, ev.to)
			}
		}
	}
}

// Handle evaluates and records a decision for a task that landed on label
// toLabel, and acts on it. It logs and returns on every error and recovers
// from panics.
func (r *Service) Handle(ctx context.Context, taskID, toLabel string) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("autonomy policy: panic", "task_id", taskID, "panic", rec)
		}
	}()
	if err := r.handle(ctx, taskID, toLabel); err != nil {
		slog.Warn("autonomy policy: skipped", "task_id", taskID, "err", err)
	}
}

func (r *Service) handle(ctx context.Context, taskID, toLabel string) error {
	task, err := r.q.GetTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	r.detectEscape(ctx, task, toLabel)
	// A pending approval for any other label is stale (a person moved the task).
	now := r.now()
	if err := r.q.SupersedePendingAutonomy(ctx, gen.SupersedePendingAutonomyParams{OutcomeAt: &now, TaskID: task.ID, Label: toLabel}); err != nil {
		slog.Warn("autonomy policy: supersede failed", "task_id", task.ID, "err", err)
	}
	if task.Archived != 0 || task.Label != toLabel {
		return nil
	}
	labels, err := r.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return err
	}
	transitions, err := r.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return err
	}
	if !needsme.IsHumanGate(needsme.WorkflowDef{Labels: labels, Transitions: transitions}, toLabel) {
		return nil
	}
	var label *gen.WorkflowLabel
	for i := range labels {
		if labels[i].Name == toLabel {
			label = &labels[i]
			break
		}
	}
	if label == nil || label.AutonomyMode == string(autonomy.ModeAsk) {
		return nil
	}
	row, err := r.evaluate(ctx, task, *label)
	if err != nil {
		// The gate is non-ask, so a person must still hear about the task.
		r.publishAsked(task.ID, toLabel, "", wsevent.AskedEvaluationError, nil)
		return err
	}
	if err := r.q.CreateAutonomyDecision(ctx, row); err != nil {
		r.publishAsked(task.ID, toLabel, "", wsevent.AskedEvaluationError, nil)
		return err
	}
	if ids := matchedRuleIDs(row.Reasons); len(ids) > 0 {
		at := r.now()
		if err := r.q.RecordAskRuleHits(ctx, gen.RecordAskRuleHitsParams{At: &at, Ids: ids}); err != nil {
			slog.Warn("autonomy policy: record rule hits failed", "task_id", task.ID, "err", err)
		}
	}
	if row.Decision == autonomy.DecisionAsk {
		r.publishAsked(task.ID, toLabel, row.ID, wsevent.AskedPolicy, reasonCodes(row.Reasons))
		return nil
	}
	if row.HoldSeconds != nil && *row.HoldSeconds > 0 {
		r.publish(wsevent.TypeTaskAutonomyPending, wsevent.TaskAutonomyPending{
			TaskID: task.ID, Label: toLabel, DecisionID: row.ID,
			DueAt: row.DueAt.UTC().Format(time.RFC3339), HoldSeconds: int(*row.HoldSeconds),
		})
		r.publish(wsevent.TypeTaskUpdated, map[string]any{"id": task.ID})
		return nil
	}
	stored, err := r.q.GetAutonomyDecision(ctx, row.ID)
	if err != nil {
		return err
	}
	r.processRow(ctx, stored, true)
	return nil
}

// evaluate builds the input, evaluates, and returns the row to insert (outcome
// pending with hold/due/note for approve decisions, nil outcome for ask).
func (r *Service) evaluate(ctx context.Context, task gen.Task, label gen.WorkflowLabel) (gen.CreateAutonomyDecisionParams, error) {
	var zero gen.CreateAutonomyDecisionParams
	in, mode, err := r.buildInput(ctx, task, label, false)
	if err != nil {
		return zero, err
	}
	return r.rowFor(task, label, in, mode)
}

// buildInput gathers the evaluator input from current state. In strict mode a
// diff that is needed but unavailable is an error (the re-check fails safe).
func (r *Service) buildInput(ctx context.Context, task gen.Task, label gen.WorkflowLabel, strict bool) (autonomy.Input, autonomy.Mode, error) {
	var zero autonomy.Input
	mode, err := autonomy.ParseMode(label.AutonomyMode)
	if err != nil {
		return zero, "", err
	}
	var askOn []string
	if err := json.Unmarshal([]byte(label.AutonomyAskOn), &askOn); err != nil {
		return zero, "", err
	}
	cost, err := r.q.SumTaskCost(ctx, task.ID)
	if err != nil {
		return zero, "", err
	}
	in := autonomy.Input{
		Mode:       mode,
		AskOn:      askOn,
		AlwaysAsk:  task.AlwaysAsk != 0,
		CostUSD:    cost,
		MaxCostUSD: label.AutonomyMaxCostUsd,
	}
	// An undo writes its label-history row before the label_changed event, so
	// this read cannot race it.
	h, err := r.q.GetLatestTaskLabelHistory(ctx, task.ID)
	switch {
	case err == nil:
		if h.ToLabel == task.Label && h.Note != nil && *h.Note == autonomy.UndoNote {
			in.Undone = true
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return zero, "", err
	}
	if task.CurrentAgentRunID != nil {
		v, err := r.q.GetRunVerification(ctx, *task.CurrentAgentRunID)
		switch {
		case err == nil:
			in.VerifyStatus = v.Status
		case errors.Is(err, sql.ErrNoRows):
		default:
			return zero, "", err
		}
	}
	rules, err := LoadApplicableRules(ctx, r.q, task)
	if err != nil {
		return zero, "", err
	}
	in.Rules = rules
	needDiff := mode == autonomy.ModeOnFlags
	for _, ru := range rules {
		needDiff = needDiff || ru.NeedsDiff()
	}
	in.Facts.TaskType = task.Type
	if needDiff {
		res, err := r.cache.Diff(ctx, r.q, task)
		if err == nil && strict && !res.Available {
			err = errors.New("diff not available")
		}
		if err != nil {
			if strict {
				return zero, "", err
			}
			slog.Warn("autonomy policy: diff failed", "task_id", task.ID, "err", err)
		} else if res.Available && res.Changed.Files > 0 {
			in.Facts.HasDiff = true
			in.Facts.Files = res.Paths
			in.Facts.ChangedLines = res.Changed.Additions + res.Changed.Deletions
			if mode == autonomy.ModeOnFlags {
				in.HasDiff = true
				for _, f := range res.Flags {
					in.Flags = append(in.Flags, f.Code)
				}
			}
		}
	}
	return in, mode, nil
}

// rowFor evaluates the input and builds the decision row.
func (r *Service) rowFor(task gen.Task, label gen.WorkflowLabel, in autonomy.Input, mode autonomy.Mode) (gen.CreateAutonomyDecisionParams, error) {
	var zero gen.CreateAutonomyDecisionParams
	d := autonomy.Evaluate(in)
	reasons, err := json.Marshal(d.Reasons)
	if err != nil {
		return zero, err
	}
	row := gen.CreateAutonomyDecisionParams{
		ID:         uuid.NewString(),
		TaskID:     task.ID,
		WorkflowID: task.WorkflowID,
		Label:      task.Label,
		RunID:      task.CurrentAgentRunID,
		Mode:       string(mode),
		Decision:   d.Decision,
		Reasons:    string(reasons),
	}
	if d.Decision == autonomy.DecisionApprove {
		hold := label.AutonomyHoldSeconds
		due := r.now().Add(time.Duration(hold) * time.Second)
		note := autonomy.ApprovalNote(mode, in.Flags, in.VerifyStatus, int(hold))
		pending := autonomy.OutcomePending
		row.Outcome = &pending
		row.HoldSeconds = &hold
		row.DueAt = &due
		row.Note = &note
	}
	return row, nil
}

func reasonCodes(reasonsJSON string) []string {
	var rs []autonomy.Reason
	_ = json.Unmarshal([]byte(reasonsJSON), &rs)
	out := make([]string, 0, len(rs))
	for _, x := range rs {
		out = append(out, x.Code)
	}
	return out
}

func (r *Service) publishAsked(taskID, label, decisionID, reason string, codes []string) {
	if codes == nil {
		codes = []string{}
	}
	r.publish(wsevent.TypeTaskAutonomyAsked, wsevent.TaskAutonomyAsked{
		TaskID: taskID, Label: label, DecisionID: decisionID, Reason: reason, Reasons: codes,
	})
}

// Sweep processes every pending approval whose hold window has ended.
func (r *Service) Sweep(ctx context.Context) {
	if r == nil || r.q == nil {
		return
	}
	now := r.now()
	rows, err := r.q.ListDueAutonomyApprovals(ctx, &now)
	if err != nil {
		slog.Warn("autonomy policy: list due approvals failed", "err", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		r.safeProcess(ctx, row)
	}
}

func (r *Service) safeProcess(ctx context.Context, row gen.AutonomyDecision) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("autonomy policy: panic", "task_id", row.TaskID, "panic", rec)
		}
	}()
	r.processRow(ctx, row, false)
}

func (r *Service) setOutcome(ctx context.Context, id, outcome, note string) {
	now := r.now()
	actor := autonomy.PolicyActor
	var np *string
	if note != "" {
		np = &note
	}
	if err := r.q.SetAutonomyOutcome(ctx, gen.SetAutonomyOutcomeParams{Outcome: &outcome, Note: np, OutcomeAt: &now, OutcomeActor: &actor, ID: id}); err != nil {
		slog.Warn("autonomy policy: set outcome failed", "decision_id", id, "err", err)
	}
}

// process acts on one pending approve decision: it approves only if the task
// is still on the gate, not paused, has no live or waiting run, and the row was
// not held in the meantime (the claim is the race-free arbiter with Hold).
func (r *Service) processRow(ctx context.Context, row gen.AutonomyDecision, skipRecheck bool) {
	if r.approver == nil {
		return
	}
	task, err := r.q.GetTask(ctx, row.TaskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			r.setOutcome(ctx, row.ID, autonomy.OutcomeSuperseded, "")
		} else {
			slog.Warn("autonomy policy: load task failed", "task_id", row.TaskID, "err", err)
		}
		return
	}
	if task.Archived != 0 || task.Label != row.Label {
		r.setOutcome(ctx, row.ID, autonomy.OutcomeSuperseded, "")
		return
	}
	cause := ""
	switch {
	case task.Paused != 0:
		cause = "task is paused"
	case r.approver.RunIsLive(ctx, task):
		cause = "a run is active on the task"
	case task.ActiveAgentRunID != nil:
		if run, err := r.q.GetAgentRun(ctx, *task.ActiveAgentRunID); err == nil && run.Status == "waiting_human" {
			cause = "the active run is waiting for a person"
		}
	}
	if cause != "" {
		r.setOutcome(ctx, row.ID, autonomy.OutcomeSkipped, "Auto-approval skipped: "+cause)
		r.publishAsked(task.ID, row.Label, row.ID, wsevent.AskedSkipped, nil)
		return
	}
	// Re-check the gate with current state right before the claim. A change
	// made between this check and the claim is not caught (small window).
	if !skipRecheck {
		if cause, codes, evalErr := r.recheck(ctx, row, task); cause != "" {
			r.cancelPending(ctx, row, task, cause, codes, evalErr)
			return
		}
	}
	now := r.now()
	n, err := r.q.ClaimAutonomyApproval(ctx, gen.ClaimAutonomyApprovalParams{OutcomeAt: &now, ID: row.ID})
	if err != nil {
		slog.Warn("autonomy policy: claim failed", "decision_id", row.ID, "err", err)
		return
	}
	if n == 0 {
		return // held (or already processed)
	}
	note := ""
	if row.Note != nil {
		note = *row.Note
	}
	target, err := r.approver.Approve(ctx, task.ID, workflow.ApproveOptions{Actor: autonomy.PolicyActor, Note: note, ExpectedFrom: row.Label})
	if err != nil {
		if errors.Is(err, workflow.ErrStale) || errors.Is(err, workflow.ErrTaskNotFound) {
			r.setOutcome(ctx, row.ID, autonomy.OutcomeSuperseded, "")
			return
		}
		r.setOutcome(ctx, row.ID, autonomy.OutcomeFailed, fmt.Sprintf("Auto-approval failed: %v", err))
		r.publishAsked(task.ID, row.Label, row.ID, wsevent.AskedFailed, nil)
		return
	}
	r.publish(wsevent.TypeTaskAutonomyApproved, wsevent.TaskAutonomyApproved{
		TaskID: task.ID, DecisionID: row.ID, From: row.Label, To: target, Note: note,
	})
}

// LoadApplicableRules returns the stored ask rules that apply to a task's
// gate (workflow, current label, repo), converted for the evaluator.
func LoadApplicableRules(ctx context.Context, q *gen.Queries, task gen.Task) ([]autonomy.AskRule, error) {
	label := task.Label
	repo := task.RepoID
	rows, err := q.ListApplicableAskRules(ctx, gen.ListApplicableAskRulesParams{WorkflowID: task.WorkflowID, Label: &label, RepoID: &repo})
	if err != nil {
		return nil, err
	}
	return RulesFromRows(rows), nil
}

// RulesFromRows converts stored rules; a row with unparseable globs is
// skipped (it could never match).
func RulesFromRows(rows []gen.AutonomyAskRule) []autonomy.AskRule {
	out := make([]autonomy.AskRule, 0, len(rows))
	for _, row := range rows {
		var globs []string
		if err := json.Unmarshal([]byte(row.PathGlobs), &globs); err != nil {
			slog.Warn("autonomy: bad ask rule path_globs", "rule_id", row.ID, "err", err)
			continue
		}
		ru := autonomy.AskRule{ID: row.ID, RepoID: row.RepoID, Label: row.Label, PathGlobs: globs, TaskType: row.TaskType}
		if row.MinChangedLines != nil {
			n := int(*row.MinChangedLines)
			ru.MinChangedLines = &n
		}
		out = append(out, ru)
	}
	return out
}

func matchedRuleIDs(reasonsJSON string) []string {
	var rs []autonomy.Reason
	_ = json.Unmarshal([]byte(reasonsJSON), &rs)
	var ids []string
	for _, x := range rs {
		if x.Code == autonomy.ReasonAskRule && x.RuleID != "" {
			ids = append(ids, x.RuleID)
		}
	}
	return ids
}

// detectEscape records an automatic escape when a person has just moved a
// policy-approved task out of a later human gate (a reject) or out of a
// terminal label (a reopen), within autonomy.EscapeWindow of the approval.
// Best effort: the policy queue drops events when full. It never fails the
// caller.
func (r *Service) detectEscape(ctx context.Context, task gen.Task, toLabel string) {
	if r.rec == nil {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("autonomy policy: escape detection panic", "task_id", task.ID, "panic", rec)
		}
	}()
	if err := r.doDetectEscape(ctx, task, toLabel); err != nil {
		slog.Warn("autonomy policy: escape detection failed", "task_id", task.ID, "err", err)
	}
}

func (r *Service) doDetectEscape(ctx context.Context, task gen.Task, toLabel string) error {
	h, err := r.q.GetLatestTaskLabelHistory(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if h.ToLabel != toLabel || h.FromLabel == nil || h.Trigger != "human" {
		return nil
	}
	if h.ActorID != nil && (*h.ActorID == autonomy.PolicyActor || *h.ActorID == workflow.ActorPRFeedbackSync || *h.ActorID == workflow.ActorPRReviewSync || *h.ActorID == workflow.ActorAutoMerge) {
		return nil
	}
	if h.Note != nil && *h.Note == autonomy.UndoNote {
		return nil // undo records its own escape
	}
	from := *h.FromLabel
	d, err := r.q.GetLatestApprovedAutonomyDecision(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if d.OutcomeAt == nil || d.OutcomeAt.After(h.CreatedAt) || h.CreatedAt.Sub(*d.OutcomeAt) > autonomy.EscapeWindow {
		return nil
	}
	labels, err := r.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return err
	}
	transitions, err := r.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return err
	}
	terminal := map[string]bool{}
	for _, l := range labels {
		terminal[l.Name] = l.IsTerminal != 0
	}
	source, note := "", ""
	if needsme.IsHumanGate(needsme.WorkflowDef{Labels: labels, Transitions: transitions}, from) {
		for _, t := range transitions {
			if t.FromLabel == from && t.ToLabel == toLabel && t.TriggerType == "human" && t.Path != nil && *t.Path == "failure" {
				source, note = autonomy.EscapeSourceRejected, "Rejected at "+from
				break
			}
		}
	}
	if source == "" && terminal[from] && !terminal[toLabel] {
		source, note = autonomy.EscapeSourceReopened, "Reopened from "+from
	}
	if source == "" {
		return nil
	}
	existing, err := r.q.ListAutonomyEscapesForDecision(ctx, &d.ID)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}
	_, _, err = r.rec.Record(ctx, escape.Input{
		TaskID: task.ID, WorkflowID: d.WorkflowID, Label: d.Label, Source: source,
		DecisionID: &d.ID, Actor: h.ActorID, Note: &note,
	})
	return err
}

// RecheckPending asks Run to re-check pending approvals now ("" = every
// task), so a tightened gate cancels the visible countdown promptly. It never
// blocks; a dropped request is covered by the re-check at due time.
func (r *Service) RecheckPending(taskID string) {
	if r == nil {
		return
	}
	select {
	case r.queue <- event{taskID: taskID, recheck: true}:
	default:
		slog.Warn("autonomy policy: queue full, dropping recheck", "task_id", taskID)
	}
}

func (r *Service) recheckPending(ctx context.Context, taskID string) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("autonomy policy: recheck panic", "task_id", taskID, "panic", rec)
		}
	}()
	rows, err := r.q.ListPendingAutonomyApprovals(ctx)
	if err != nil {
		slog.Warn("autonomy policy: list pending failed", "err", err)
		return
	}
	for _, row := range rows {
		if taskID != "" && row.TaskID != taskID {
			continue
		}
		task, err := r.q.GetTask(ctx, row.TaskID)
		if err != nil {
			continue
		}
		if cause, codes, evalErr := r.recheck(ctx, row, task); cause != "" {
			r.cancelPending(ctx, row, task, cause, codes, evalErr)
		}
	}
}

// cancelPending records a skipped outcome for a still-pending row (a
// conditional update, so a concurrent Hold wins) and tells the UI.
func (r *Service) cancelPending(ctx context.Context, row gen.AutonomyDecision, task gen.Task, cause string, codes []string, evalErr bool) {
	now := r.now()
	note := "Auto-approval cancelled: " + cause
	n, err := r.q.CancelPendingAutonomy(ctx, gen.CancelPendingAutonomyParams{Outcome: &autonomySkipped, Note: &note, OutcomeAt: &now, ID: row.ID})
	if err != nil {
		slog.Warn("autonomy policy: cancel pending failed", "decision_id", row.ID, "err", err)
		return
	}
	if n == 0 {
		return
	}
	reason := wsevent.AskedSkipped
	if evalErr {
		reason = wsevent.AskedEvaluationError
	}
	r.publishAsked(task.ID, row.Label, row.ID, reason, codes)
	r.publish(wsevent.TypeTaskUpdated, map[string]any{"id": task.ID})
}

var autonomySkipped = autonomy.OutcomeSkipped

// recheck evaluates the gate again with current state. A non-empty cause means
// the approval must not go through; evalErr marks "could not re-check".
func (r *Service) recheck(ctx context.Context, row gen.AutonomyDecision, task gen.Task) (cause string, codes []string, evalErr bool) {
	fail := func(err error) (string, []string, bool) {
		return "could not re-check the gate: " + err.Error(), nil, true
	}
	labels, err := r.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return fail(err)
	}
	transitions, err := r.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return fail(err)
	}
	var label *gen.WorkflowLabel
	for i := range labels {
		if labels[i].Name == task.Label {
			label = &labels[i]
			break
		}
	}
	if label == nil || !needsme.IsHumanGate(needsme.WorkflowDef{Labels: labels, Transitions: transitions}, task.Label) {
		return "gate is no longer a human gate", nil, false
	}
	if label.AutonomyMode == string(autonomy.ModeAsk) || label.AutonomyMode == "" {
		return "gate is now set to Always ask", []string{autonomy.ReasonModeAsk}, false
	}
	in, _, err := r.buildInput(ctx, task, *label, true)
	if err != nil {
		return fail(err)
	}
	comments, err := r.q.ListOpenTaskReviewComments(ctx, task.ID)
	if err != nil {
		return fail(err)
	}
	since := row.CreatedAt.Truncate(time.Second) // CURRENT_TIMESTAMP has second resolution
	for _, c := range comments {
		if !c.CreatedAt.Before(since) {
			in.NewReviewComments++
		}
	}
	d := autonomy.Evaluate(in)
	if d.Decision != autonomy.DecisionAsk {
		return "", nil, false
	}
	var parts, cs []string
	for _, x := range d.Reasons {
		cs = append(cs, x.Code)
		switch x.Code {
		case autonomy.ReasonModeAsk:
			parts = append(parts, "gate is now set to Always ask")
		case autonomy.ReasonAlwaysAsk:
			parts = append(parts, "task is marked Always ask")
		case autonomy.ReasonAskRule:
			parts = append(parts, "ask rule matched: "+x.Detail)
		default:
			parts = append(parts, x.Detail)
		}
	}
	return strings.Join(parts, "; "), cs, false
}
