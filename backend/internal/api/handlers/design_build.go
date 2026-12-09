package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type designBuildBlockerJSON struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	Label  string `json:"label"`
}

type designBuildTaskJSON struct {
	ID           string                   `json:"id"`
	Title        string                   `json:"title"`
	Label        string                   `json:"label"`
	WorkflowID   string                   `json:"workflow_id"`
	RepoID       string                   `json:"repo_id"`
	Archived     bool                     `json:"archived"`
	Done         bool                     `json:"done"`
	PRURL        string                   `json:"pr_url"`
	MergeStatus  string                   `json:"merge_status"`
	VerifyStatus string                   `json:"verify_status"`
	BlockedBy    []designBuildBlockerJSON `json:"blocked_by"`
}

type designBuildDocsJSON struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path"`
	Status  string `json:"status"`
	PRURL   string `json:"pr_url"`
	Error   string `json:"error"`
}

type designBuildJSON struct {
	Approval designApprovalJSON    `json:"approval"`
	Total    int                   `json:"total"`
	Done     int                   `json:"done"`
	Tasks    []designBuildTaskJSON `json:"tasks"`
	Docs     designBuildDocsJSON   `json:"docs"`
}

// DesignBuild implements GET /tasks/{id}/design/build: progress of the build
// tasks created from an approved design.
func (h *TasksHandler) DesignBuild(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	app, err := h.q.GetDesignApprovalForTask(ctx, task.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "design not approved")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load design approval")
		}
		return
	}
	tasks, err := h.q.ListTasksByDesignTask(ctx, &task.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load build tasks")
		return
	}
	tasks = orderByCreated(tasks, jsonSlice[string](app.CreatedTaskIds))
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	verify := map[string]string{}
	blockers := map[string][]designBuildBlockerJSON{}
	if len(ids) > 0 {
		vr, err := h.q.ListLatestVerifyStatusForTasks(ctx, ids)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to load verify status")
			return
		}
		for _, v := range vr {
			verify[v.TaskID] = v.Status
		}
		br, err := h.q.ListUnsatisfiedBlockersForTasks(ctx, ids)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to load blockers")
			return
		}
		for _, b := range br {
			blockers[b.TaskID] = append(blockers[b.TaskID], designBuildBlockerJSON{TaskID: b.BlockerTaskID, Title: b.BlockerTitle, Label: b.BlockerLabel})
		}
	}
	terminal := map[string]map[string]bool{}
	out := designBuildJSON{Approval: toApprovalJSON(app), Tasks: make([]designBuildTaskJSON, 0, len(tasks))}
	for _, t := range tasks {
		term, err := h.terminalLabels(ctx, terminal, t.WorkflowID)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to load workflow labels")
			return
		}
		done := t.Archived != 0 || term[t.Label]
		bb := blockers[t.ID]
		if bb == nil {
			bb = []designBuildBlockerJSON{}
		}
		out.Tasks = append(out.Tasks, designBuildTaskJSON{ID: t.ID, Title: t.Title, Label: t.Label,
			WorkflowID: t.WorkflowID, RepoID: t.RepoID, Archived: t.Archived != 0, Done: done,
			PRURL: t.PrUrl, MergeStatus: t.MergeStatus, VerifyStatus: verify[t.ID], BlockedBy: bb})
		if done {
			out.Done++
		}
	}
	out.Total = len(out.Tasks)
	out.Docs = designBuildDocsJSON{Enabled: app.SaveToRepo != 0, Path: app.SavePath, Status: app.SaveStatus,
		PRURL: app.SavePrUrl, Error: app.SaveError}
	JSON(w, http.StatusOK, out)
}

func (h *TasksHandler) terminalLabels(ctx context.Context, cache map[string]map[string]bool, wfID string) (map[string]bool, error) {
	if m, ok := cache[wfID]; ok {
		return m, nil
	}
	ls, err := h.q.ListWorkflowLabels(ctx, wfID)
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, l := range ls {
		if l.IsTerminal != 0 {
			m[l.Name] = true
		}
	}
	cache[wfID] = m
	return m, nil
}

// orderByCreated sorts tasks by position in the approval's created ids; tasks
// not listed follow, ordered by created_at.
func orderByCreated(tasks []gen.Task, created []string) []gen.Task {
	pos := make(map[string]int, len(created))
	for i, id := range created {
		pos[id] = i
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		pi, iok := pos[tasks[i].ID]
		pj, jok := pos[tasks[j].ID]
		switch {
		case iok && jok:
			return pi < pj
		case iok != jok:
			return iok
		}
		return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
	})
	return tasks
}
