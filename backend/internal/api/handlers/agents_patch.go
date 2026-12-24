package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// Patch changes only what the body says: the enabled flag and/or single labels
// added to or removed from the stored label list. It never needs the full
// record, so the Active switch, bulk enable and the stage checkboxes cannot
// overwrite anything else. If-Match is optional.
func (h *AgentsHandler) Patch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled      *flexBool `json:"enabled"`
		AddLabels    []string  `json:"add_labels"`
		RemoveLabels []string  `json:"remove_labels"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Enabled == nil && len(body.AddLabels) == 0 && len(body.RemoveLabels) == 0 {
		Err(w, http.StatusBadRequest, "nothing to change: send enabled, add_labels or remove_labels")
		return
	}
	ifRev, hasIfRev, ok := parseIfMatchRevision(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()
	tq := h.q.WithTx(tx)
	cfg, ok := lockCheckAgent(ctx, tq, w, id, ifRev, hasIfRev)
	if !ok {
		return
	}

	if len(body.AddLabels) > 0 || len(body.RemoveLabels) > 0 {
		var labels []string
		_ = json.Unmarshal([]byte(cfg.Labels), &labels)
		next := make([]string, 0, len(labels)+len(body.AddLabels))
		drop := map[string]bool{}
		for _, l := range body.RemoveLabels {
			drop[l] = true
		}
		seen := map[string]bool{}
		for _, l := range labels {
			if !drop[l] && !seen[l] {
				seen[l] = true
				next = append(next, l)
			}
		}
		for _, l := range body.AddLabels {
			if l != "" && !seen[l] {
				seen[l] = true
				next = append(next, l)
			}
		}
		b, _ := json.Marshal(next)
		if cfg, err = tq.SetAgentConfigLabelsReturning(ctx, gen.SetAgentConfigLabelsReturningParams{Labels: string(b), ID: id}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	var conflict string
	if body.Enabled != nil {
		enabled := int64(0)
		if *body.Enabled {
			enabled = 1
			// Informational only, as in Update and Create.
			if conflict, err = agentLabelConflictQ(ctx, tq, cfg.Labels, id); err != nil {
				Err(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		if cfg, err = tq.SetAgentConfigEnabled(ctx, gen.SetAgentConfigEnabledParams{Enabled: enabled, ID: id}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := tx.Commit(); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if conflict != "" {
		w.Header().Set("X-Label-Conflict", conflict)
	}
	setETag(w, cfg.Revision)
	JSON(w, http.StatusOK, h.safeConfig(r, cfg))
}
