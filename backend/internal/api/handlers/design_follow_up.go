package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// errApprovedDesignLocked is the 409 message for any label change of a design
// task on its terminal label (spec §3.1): approved designs are never reopened.
const errApprovedDesignLocked = "approved designs can't be reopened; start a new design from it"

// maxDesignReferences bounds how many designs one task may reference (prompt size).
const maxDesignReferences = 5

// isLockedDesign reports whether the task is a design-workflow task sitting on
// its terminal label. Lookup errors report false so normal paths surface them.
func (h *TasksHandler) isLockedDesign(ctx context.Context, task gen.Task) bool {
	wf, err := h.q.GetWorkflow(ctx, task.WorkflowID)
	if err != nil || wf.Kind != workflow.KindDesign {
		return false
	}
	return h.labelIsTerminal(ctx, task.WorkflowID, task.Label)
}

func (h *TasksHandler) labelIsTerminal(ctx context.Context, workflowID, label string) bool {
	labels, err := h.q.ListWorkflowLabels(ctx, workflowID)
	if err != nil {
		return false
	}
	for _, l := range labels {
		if l.Name == label {
			return l.IsTerminal != 0
		}
	}
	return false
}

// rejectIfDesignLocked writes the 409 and returns true when task is a locked design.
func (h *TasksHandler) rejectIfDesignLocked(ctx context.Context, w http.ResponseWriter, task gen.Task) bool {
	if !h.isLockedDesign(ctx, task) {
		return false
	}
	Err(w, http.StatusConflict, errApprovedDesignLocked)
	return true
}

type resolvedDesignRef struct {
	taskID     string
	revisionID string
}

// validateDesignReferences dedupes ids and checks each is an approved design.
func validateDesignReferences(ctx context.Context, q *gen.Queries, ids []string) ([]resolvedDesignRef, int, string) {
	seen := map[string]bool{}
	var out []resolvedDesignRef
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		t, err := q.GetTask(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, http.StatusBadRequest, fmt.Sprintf("reference_design_task_ids: task %s not found", id)
			}
			return nil, http.StatusInternalServerError, "failed to load referenced task"
		}
		notApproved := fmt.Sprintf("reference %s is not an approved design", id)
		wf, err := q.GetWorkflow(ctx, t.WorkflowID)
		if err != nil || wf.Kind != workflow.KindDesign {
			return nil, http.StatusBadRequest, notApproved
		}
		labels, _ := q.ListWorkflowLabels(ctx, t.WorkflowID)
		terminal := false
		for _, l := range labels {
			if l.Name == t.Label && l.IsTerminal != 0 {
				terminal = true
			}
		}
		ap, err := q.GetDesignApprovalForTask(ctx, id)
		if !terminal || err != nil {
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, http.StatusInternalServerError, "failed to load approval"
			}
			return nil, http.StatusBadRequest, notApproved
		}
		out = append(out, resolvedDesignRef{taskID: id, revisionID: ap.RevisionID})
	}
	if len(out) > maxDesignReferences {
		return nil, http.StatusBadRequest, fmt.Sprintf("at most %d design references are allowed", maxDesignReferences)
	}
	return out, 0, ""
}

func insertDesignReferences(ctx context.Context, q *gen.Queries, taskID string, refs []resolvedDesignRef) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, r := range refs {
		if err := q.CreateDesignReference(ctx, gen.CreateDesignReferenceParams{
			TaskID: taskID, ReferencedTaskID: r.taskID, RevisionID: r.revisionID, CreatedAt: now}); err != nil {
			return err
		}
	}
	return nil
}

// FollowUp implements POST /tasks/{id}/design/follow-up.
func (h *TasksHandler) FollowUp(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body struct {
		Title            string   `json:"title"`
		Description      string   `json:"description"`
		ReferenceTaskIDs []string `json:"reference_task_ids"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			Err(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	src, err := h.q.GetTask(ctx, chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "task not found")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load task")
		}
		return
	}
	if _, st, msg := h.approvedDesignRef(ctx, src); st != 0 {
		Err(w, st, msg)
		return
	}
	ids := append([]string{src.ID}, body.ReferenceTaskIDs...)
	refs, st, msg := validateDesignReferences(ctx, h.q, ids)
	if st != 0 {
		Err(w, st, msg)
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "Follow-up: " + src.Title
	}
	label, lerr := h.resolveInitialLabel(ctx, src.WorkflowID, "idea")
	if lerr != nil {
		label, lerr = h.resolveInitialLabel(ctx, src.WorkflowID, "")
		if lerr != nil {
			Err(w, http.StatusInternalServerError, lerr.Error())
			return
		}
	}
	if h.db == nil {
		Err(w, http.StatusInternalServerError, "database not configured")
		return
	}
	related, _ := h.q.ListTaskRelatedRepos(ctx, src.ID)
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()
	tq := h.q.WithTx(tx)
	task, err := tq.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: title, Description: body.Description, Type: "feature",
		Label: label, RepoID: src.RepoID, WorkflowID: src.WorkflowID, Attachments: "[]",
		Priority: int64(PriorityNormal),
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, rid := range related {
		if err := tq.AddTaskRelatedRepo(ctx, gen.AddTaskRelatedRepoParams{TaskID: task.ID, RepoID: rid}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := insertDesignReferences(ctx, tq, task.ID, refs); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.wakeDispatcher()
	h.publishTaskCreated(task)
	JSON(w, http.StatusCreated, h.withIntake(ctx, toTaskResponse(task), task))
}

// approvedDesignRef checks that task is an approved design (design workflow,
// terminal label, approval row). It returns a non-zero status otherwise (409).
func (h *TasksHandler) approvedDesignRef(ctx context.Context, task gen.Task) (gen.DesignApproval, int, string) {
	notApproved := "task is not an approved design"
	if !h.isLockedDesign(ctx, task) {
		return gen.DesignApproval{}, http.StatusConflict, notApproved
	}
	ap, err := h.q.GetDesignApprovalForTask(ctx, task.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return gen.DesignApproval{}, http.StatusConflict, notApproved
		}
		return gen.DesignApproval{}, http.StatusInternalServerError, "failed to load approval"
	}
	return ap, 0, ""
}

type designLinkJSON struct {
	TaskID         string `json:"task_id"`
	Title          string `json:"title"`
	Label          string `json:"label"`
	RevisionNumber *int64 `json:"revision_number,omitempty"`
}

// DesignLinks implements GET /tasks/{id}/design/links.
func (h *TasksHandler) DesignLinks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	resp := struct {
		BasedOn   []designLinkJSON `json:"based_on"`
		FollowUps []designLinkJSON `json:"follow_ups"`
	}{BasedOn: []designLinkJSON{}, FollowUps: []designLinkJSON{}}
	out, err := h.q.ListDesignReferences(ctx, task.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load design references")
		return
	}
	for _, ref := range out {
		t, err := h.q.GetTask(ctx, ref.ReferencedTaskID)
		if err != nil {
			continue
		}
		l := designLinkJSON{TaskID: t.ID, Title: t.Title, Label: t.Label}
		if rev, err := h.q.GetDesignRevision(ctx, ref.RevisionID); err == nil {
			n := rev.Number
			l.RevisionNumber = &n
		}
		resp.BasedOn = append(resp.BasedOn, l)
	}
	by, err := h.q.ListDesignReferencedBy(ctx, task.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load design references")
		return
	}
	for _, ref := range by {
		t, err := h.q.GetTask(ctx, ref.TaskID)
		if err != nil {
			continue
		}
		resp.FollowUps = append(resp.FollowUps, designLinkJSON{TaskID: t.ID, Title: t.Title, Label: t.Label})
	}
	JSON(w, http.StatusOK, resp)
}

// strandedDesign reports whether task is a design on a terminal label with no
// approval record (moved there without "Approve design"), and its gate label.
// Any lookup error other than "no approval" reports false (stays locked).
func (h *TasksHandler) strandedDesign(ctx context.Context, task gen.Task) (string, bool) {
	if !h.isLockedDesign(ctx, task) {
		return "", false
	}
	labels, err := h.q.ListWorkflowLabels(ctx, task.WorkflowID)
	if err != nil {
		return "", false
	}
	gate, ok := workflow.DesignGateLabel(labels)
	if !ok {
		return "", false
	}
	if _, err := h.q.GetDesignApprovalForTask(ctx, task.ID); !errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	return gate, true
}
