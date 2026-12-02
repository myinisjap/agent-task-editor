package handlers

import (
	"errors"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/myinisjap/agent-task-editor/backend/internal/logretention"
)

// GetRunLogArchive streams the gzipped JSONL archive of a run's logs. The
// file path is derived only from the DB run row (id + completed_at), never
// from request input.
//
// GET /api/v1/tasks/{id}/runs/{run_id}/logs/archive
func (h *TasksHandler) GetRunLogArchive(w http.ResponseWriter, r *http.Request) {
	run, err := h.q.GetAgentRun(r.Context(), chi.URLParam(r, "run_id"))
	if err != nil || run.TaskID != chi.URLParam(r, "id") ||
		run.LogsArchivedAt == nil || run.CompletedAt == nil || h.logArchiveDir == "" {
		Err(w, http.StatusNotFound, "log archive not found")
		return
	}
	rel, err := logretention.ArchiveRelPath(run.ID, *run.CompletedAt)
	if err != nil {
		Err(w, http.StatusNotFound, "log archive not found")
		return
	}
	full, err := logretention.ArchiveFullPath(h.logArchiveDir, rel)
	if err != nil {
		Err(w, http.StatusNotFound, "log archive not found")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			Err(w, http.StatusNotFound, "log archive not found")
		} else {
			Err(w, http.StatusInternalServerError, "failed to open log archive")
		}
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to open log archive")
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+run.ID+`.jsonl.gz"`)
	http.ServeContent(w, r, "", st.ModTime(), f)
}
