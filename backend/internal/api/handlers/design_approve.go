package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

type designApproveTaskBody struct {
	Ordinal        int64     `json:"ordinal"`
	Include        *bool     `json:"include"`
	Title          *string   `json:"title"`
	Description    *string   `json:"description"`
	RepoID         *string   `json:"repo_id"`
	RelatedRepoIDs *[]string `json:"related_repo_ids"`
	DependsOn      *[]int64  `json:"depends_on"`
}

type designApproveBody struct {
	Revision         int64                   `json:"revision"`
	TargetWorkflowID string                  `json:"target_workflow_id"`
	TargetLabel      string                  `json:"target_label"`
	Tasks            []designApproveTaskBody `json:"tasks"`
	Save             designSaveBody          `json:"save"`
	Note             string                  `json:"note"`
}

type approveFail struct {
	status int
	msg    string
}

func (e *approveFail) Error() string { return e.msg }

func failf(status int, format string, a ...any) error {
	return &approveFail{status, fmt.Sprintf(format, a...)}
}

func toApprovalJSON(a gen.DesignApproval) designApprovalJSON {
	return designApprovalJSON{ID: a.ID, RevisionID: a.RevisionID, ActorID: a.ActorID,
		TargetWorkflowID: a.TargetWorkflowID, TargetLabel: a.TargetLabel,
		CreatedTaskIDs: jsonSlice[string](a.CreatedTaskIds), SaveToRepo: a.SaveToRepo != 0,
		SavePath: a.SavePath, SaveStatus: a.SaveStatus, SavePRURL: a.SavePrUrl,
		SaveError: a.SaveError, Note: a.Note, CreatedAt: a.CreatedAt}
}

// approvalForRevision returns the approval recorded for the revision, if any.
func approvalForRevision(ctx context.Context, q *gen.Queries, taskID, revID string) (*gen.DesignApproval, error) {
	apps, err := q.ListDesignApprovals(ctx, taskID)
	if err != nil {
		return nil, err
	}
	for i := range apps {
		if apps[i].RevisionID == revID {
			return &apps[i], nil
		}
	}
	return nil, nil
}

// approveCtx carries what the approval transaction needs.
type approveCtx struct {
	task        gen.Task
	rev         gen.DesignRevision
	gate        string
	successTo   string
	targetWF    string
	targetLabel string
	planned     []design.PlannedTask
	labels      []gen.WorkflowLabel
	actor       string
	note        string
	createdIDs  []string
	save        *saveSpec
}

// ApproveDesign implements POST /tasks/{id}/design/approve (spec §8).
func (h *TasksHandler) ApproveDesign(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body designApproveBody
	if err := decode(r, &body); err != nil || body.Revision < 1 {
		Err(w, http.StatusBadRequest, "invalid request body: revision is required")
		return
	}
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	wf, err := h.q.GetWorkflow(ctx, task.WorkflowID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load workflow")
		return
	}
	if wf.Kind != workflow.KindDesign {
		Err(w, http.StatusBadRequest, "task is not in a design workflow")
		return
	}
	rev, ok := h.designRevByNumber(w, r, task.ID, body.Revision)
	if !ok {
		return
	}
	// Idempotency first: after approval the task is no longer on the gate.
	if ap, err := approvalForRevision(ctx, h.q, task.ID, rev.ID); err != nil {
		Err(w, http.StatusInternalServerError, "failed to load approvals")
		return
	} else if ap != nil {
		JSON(w, http.StatusOK, toApprovalJSON(*ap))
		return
	}
	ac, err := h.prepareApproval(ctx, task, wf, rev, body)
	if err == nil {
		err = h.commitApproval(ctx, ac)
	}
	var created *gen.DesignApproval
	var af *approveFail
	var dup *dupApproval
	switch {
	case err == nil:
	case errors.As(err, &dup):
		JSON(w, http.StatusOK, toApprovalJSON(dup.a))
		return
	case errors.Is(err, design.ErrInvalidApproval):
		Err(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), design.ErrInvalidApproval.Error()+": "))
		return
	case errors.As(err, &af):
		Err(w, af.status, af.msg)
		return
	default:
		slog.Error("design approve", "task", task.ID, "err", err)
		Err(w, http.StatusInternalServerError, "failed to approve design")
		return
	}
	created, err = approvalForRevision(ctx, h.q, task.ID, rev.ID)
	if err != nil || created == nil {
		Err(w, http.StatusInternalServerError, "failed to load approval")
		return
	}
	h.wakeDispatcher()
	h.publishApproved(ac, *created)
	if ac.save != nil && ac.save.mode == design.SaveModeOwnPR {
		h.startDesignSave(task.ID, created.ID)
	}
	JSON(w, http.StatusCreated, toApprovalJSON(*created))
}

type dupApproval struct{ a gen.DesignApproval }

func (e *dupApproval) Error() string { return "design already approved" }

// prepareApproval runs every check that doesn't need the transaction.
func (h *TasksHandler) prepareApproval(ctx context.Context, task gen.Task, wf gen.Workflow, rev gen.DesignRevision, body designApproveBody) (*approveCtx, error) {
	labels, err := h.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return nil, err
	}
	transitions, err := h.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return nil, err
	}
	gate, ok := workflow.DesignGateLabel(labels)
	if !ok || task.Label != gate {
		return nil, failf(http.StatusConflict, "task is not on the design gate (%s)", gate)
	}
	latest, err := h.q.GetLatestDesignRevision(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	if latest.ID != rev.ID {
		return nil, failf(http.StatusConflict, "revision %d is not the latest (latest is %d); reload the design", rev.Number, latest.Number)
	}
	if h.taskRunIsLive(ctx, task) {
		return nil, failf(http.StatusConflict, "%s", errRunLive.Error())
	}
	successTo, err := workflow.HumanPathTarget(transitions, gate, "success")
	if err != nil {
		return nil, failf(http.StatusBadRequest, "%s", err.Error())
	}
	targetWF, targetLabel, err := h.resolveDesignTarget(ctx, wf, body)
	if err != nil {
		return nil, err
	}
	planned, err := h.planDesignTasks(ctx, task, rev, body)
	if err != nil {
		return nil, err
	}
	var save *saveSpec
	if body.Save.Enabled {
		if save, err = h.prepareDesignSave(ctx, task, wf, rev, body.Save, planned); err != nil {
			return nil, err
		}
	}
	return &approveCtx{task: task, rev: rev, gate: gate, successTo: successTo, targetWF: targetWF,
		targetLabel: targetLabel, planned: planned, labels: labels,
		actor: middleware.ActorFromContext(ctx), note: body.Note, save: save}, nil
}

func (h *TasksHandler) resolveDesignTarget(ctx context.Context, wf gen.Workflow, body designApproveBody) (string, string, error) {
	wfID, label := body.TargetWorkflowID, body.TargetLabel
	if wfID == "" && wf.DesignTargetWorkflowID != nil {
		wfID = *wf.DesignTargetWorkflowID
	}
	if label == "" && wf.DesignTargetLabel != nil {
		label = *wf.DesignTargetLabel
	}
	if wfID == "" || label == "" {
		return "", "", failf(http.StatusBadRequest, "target_workflow_id and target_label are required (none configured on the workflow)")
	}
	twf, err := h.q.GetWorkflow(ctx, wfID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", failf(http.StatusBadRequest, "target workflow not found")
		}
		return "", "", err
	}
	if twf.Kind == workflow.KindDesign {
		return "", "", failf(http.StatusBadRequest, "target workflow must be a build workflow")
	}
	tlabels, err := h.q.ListWorkflowLabels(ctx, wfID)
	if err != nil {
		return "", "", err
	}
	for _, l := range tlabels {
		if l.Name == label {
			if l.IsTerminal != 0 {
				return "", "", failf(http.StatusBadRequest, "target label %q is terminal", label)
			}
			return wfID, label, nil
		}
	}
	return "", "", failf(http.StatusBadRequest, "target label %q not found in the target workflow", label)
}

// planDesignTasks loads the proposed tasks, applies the body overrides and
// checks that every repo is the design repo or one of its related repos.
func (h *TasksHandler) planDesignTasks(ctx context.Context, task gen.Task, rev gen.DesignRevision, body designApproveBody) ([]design.PlannedTask, error) {
	pts, err := h.q.ListDesignProposedTasks(ctx, rev.ID)
	if err != nil {
		return nil, err
	}
	proposed := make([]design.Proposed, 0, len(pts))
	for _, p := range pts {
		proposed = append(proposed, design.Proposed{Ordinal: p.Ordinal, Title: p.Title, Description: p.Description,
			Type: p.Type, RepoID: p.RepoID, RelatedRepoIDs: jsonSlice[string](p.RelatedRepoIds),
			DependsOn: jsonSlice[int64](p.DependsOn), FileScope: jsonSlice[string](p.FileScope)})
	}
	in := make([]design.ApproveTaskInput, 0, len(body.Tasks))
	for _, t := range body.Tasks {
		in = append(in, design.ApproveTaskInput(t))
	}
	planned, err := design.PlanApproval(proposed, in, task.RepoID)
	if err != nil {
		return nil, err
	}
	related, err := h.q.ListTaskRelatedRepos(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{task.RepoID: true}
	for _, id := range related {
		allowed[id] = true
	}
	for _, t := range planned {
		for _, id := range append([]string{t.RepoID}, t.RelatedRepoIDs...) {
			if !allowed[id] {
				return nil, failf(http.StatusBadRequest, "T%d: repo %q is not the design repo or one of its related repos", t.Ordinal, id)
			}
			if _, err := h.q.GetRepo(ctx, id); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, failf(http.StatusBadRequest, "T%d: repo %q not found", t.Ordinal, id)
				}
				return nil, err
			}
		}
	}
	return planned, nil
}

// commitApproval creates the tasks, edges, approval row and the gate
// transition in one transaction. It stores the created ids on ac.
func (h *TasksHandler) commitApproval(ctx context.Context, ac *approveCtx) error {
	if h.db == nil {
		return errors.New("database not configured")
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	tq := h.q.WithTx(tx)

	ids, err := insertApprovedTasksTx(ctx, tq, ac)
	if err != nil {
		return err
	}
	idJSON, _ := json.Marshal(ids)
	ac.createdIDs = ids
	saveToRepo, savePath, saveStatus := int64(0), "", "none"
	if ac.save != nil {
		saveToRepo, savePath, saveStatus = 1, ac.save.path, "pending"
		if ac.save.mode == design.SaveModeFirstTask {
			saveStatus = design.SaveStatusWaitingTask
		}
	}
	if _, err := tq.CreateDesignApproval(ctx, gen.CreateDesignApprovalParams{
		SaveToRepo: saveToRepo, SavePath: savePath,
		ID: uuid.NewString(), TaskID: ac.task.ID, RevisionID: ac.rev.ID, ActorID: ac.actor,
		TargetWorkflowID: ac.targetWF, TargetLabel: ac.targetLabel, CreatedTaskIds: string(idJSON),
		SaveStatus: saveStatus, Note: ac.note, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	moved, err := moveDesignGateTx(ctx, tx, tq, ac)
	if err != nil {
		return err
	}
	if !moved {
		_ = tx.Rollback()
		if ap, aerr := approvalForRevision(ctx, h.q, ac.task.ID, ac.rev.ID); aerr == nil && ap != nil {
			return &dupApproval{*ap}
		}
		return failf(http.StatusConflict, "task moved off the design gate")
	}
	return tx.Commit()
}

// insertApprovedTasksTx creates the planned tasks (in ordinal order) with
// their design origin, file scope, related repos and dependency edges.
func insertApprovedTasksTx(ctx context.Context, tq *gen.Queries, ac *approveCtx) ([]string, error) {
	ids := []string{}
	byOrd := map[int64]string{}
	for _, p := range ac.planned {
		id := uuid.NewString()
		if _, err := tq.CreateTask(ctx, gen.CreateTaskParams{ID: id, Title: p.Title, Description: p.Description,
			Type: p.Type, Label: ac.targetLabel, RepoID: p.RepoID, WorkflowID: ac.targetWF, Attachments: "[]"}); err != nil {
			return nil, err
		}
		if err := tq.SetTaskDesignOrigin(ctx, gen.SetTaskDesignOriginParams{
			DesignTaskID: &ac.task.ID, DesignRevisionID: &ac.rev.ID, ID: id}); err != nil {
			return nil, err
		}
		if len(p.FileScope) > 0 {
			if err := tq.UpsertTaskFileScope(ctx, gen.UpsertTaskFileScopeParams{TaskID: id, FileScope: strings.Join(p.FileScope, "\n")}); err != nil {
				return nil, err
			}
		}
		// Related repos make the task a multi-repo change-set parent (spec 5.6);
		// no children are created.
		for _, rid := range p.RelatedRepoIDs {
			if err := tq.AddTaskRelatedRepo(ctx, gen.AddTaskRelatedRepoParams{TaskID: id, RepoID: rid}); err != nil {
				return nil, err
			}
		}
		byOrd[p.Ordinal] = id
		ids = append(ids, id)
	}
	for _, p := range ac.planned {
		for _, d := range p.DependsOn {
			if err := tq.CreateTaskDependency(ctx, gen.CreateTaskDependencyParams{
				TaskID: byOrd[p.Ordinal], DependsOnTaskID: byOrd[d]}); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

// NOTE: workflow.Engine refuses this gate->success edge on purpose
// (ErrDesignApproveRequired), so this SQL copy must stay separate from
// Engine.transition.
// moveDesignGateTx takes the gate's success transition inside the approve
// transaction. It copies the CAS, history and side-effect logic of
// workflow.Engine.transition (which opens its own tx); keep the two in sync.
// Returns false when the task is no longer on the gate.
func moveDesignGateTx(ctx context.Context, tx *sql.Tx, tq *gen.Queries, ac *approveCtx) (bool, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE tasks SET label = ?, current_agent_run_id = ?, active_agent_run_id = NULL, consecutive_failure_count = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND label = ?`,
		ac.successTo, ac.task.CurrentAgentRunID, ac.task.ID, ac.gate)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	var actorPtr, notePtr *string
	if ac.actor != "" {
		actorPtr = &ac.actor
	}
	if ac.note != "" {
		notePtr = &ac.note
	}
	if err := tq.CreateTaskLabelHistory(ctx, gen.CreateTaskLabelHistoryParams{ID: uuid.NewString(),
		TaskID: ac.task.ID, FromLabel: &ac.gate, ToLabel: ac.successTo, Trigger: string(workflow.TriggerHuman),
		ActorID: actorPtr, Note: notePtr}); err != nil {
		return false, err
	}
	var effects []string
	for _, l := range ac.labels {
		if l.Name == ac.successTo && l.IsTerminal != 0 {
			effects = append(effects, workflow.SideEffectTerminal)
		}
	}
	if g, _ := workflow.GateLabel(ac.labels); g != "" && g == ac.gate && ac.successTo != g {
		effects = append(effects, workflow.SideEffectLeaveNotReady)
	}
	for _, kind := range effects {
		if err := tq.EnqueueTaskSideEffect(ctx, gen.EnqueueTaskSideEffectParams{
			ID: uuid.NewString(), TaskID: ac.task.ID, Kind: kind}); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (h *TasksHandler) publishApproved(ac *approveCtx, ap gen.DesignApproval) {
	if h.pub == nil {
		return
	}
	h.pub.Publish(wsevent.TypeTaskLabelChanged, wsevent.TaskLabelChanged{
		TaskID: ac.task.ID, From: ac.gate, To: ac.successTo, Note: ac.note})
	for i, p := range ac.planned {
		h.pub.Publish(wsevent.TypeTaskCreated, wsevent.TaskCreated{
			ID: ac.createdIDs[i], Title: p.Title, Label: ac.targetLabel, RepoID: p.RepoID})
	}
	h.pub.Publish(wsevent.TypeTaskDesignApproved, wsevent.TaskDesignApproved{
		TaskID: ac.task.ID, RevisionID: ac.rev.ID, ApprovalID: ap.ID, CreatedTaskIDs: ac.createdIDs})
}

// onDesignGate reports whether the task sits on its design workflow's design
// gate. Plain approve must not move it: only the design approve endpoint
// creates the tasks. (The autonomy policy also skips this handler but cannot
// reach a design gate: its autonomy is pinned to ask.) Lookup errors report
// false so the normal approve path produces its usual 404/500.
func (h *TasksHandler) onDesignGate(ctx context.Context, taskID string) bool {
	task, err := h.q.GetTask(ctx, taskID)
	if err != nil {
		return false
	}
	wf, err := h.q.GetWorkflow(ctx, task.WorkflowID)
	if err != nil || wf.Kind != workflow.KindDesign {
		return false
	}
	labels, err := h.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return false
	}
	gate, ok := workflow.DesignGateLabel(labels)
	return ok && gate == task.Label
}
