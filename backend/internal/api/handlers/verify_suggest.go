package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/verifysuggest"
)

// VerifySuggestHandler serves the AI fallback for verify-command suggestions.
// The deterministic rules live on ReposHandler.SuggestVerify; this route is
// UI-only and is in no scoped-token or MCP profile.
type VerifySuggestHandler struct {
	svc *verifysuggest.Service
}

func NewVerifySuggestHandler(svc *verifysuggest.Service) *VerifySuggestHandler {
	return &VerifySuggestHandler{svc: svc}
}

// Ask runs the model against a read-only scratch checkout and returns up to 3
// suggestions with source "ai". Nothing is saved.
//
// POST /api/v1/repos/{id}/verify/suggest-ai   body: {"provider_config_id"?: string}
func (h *VerifySuggestHandler) Ask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderConfigID string `json:"provider_config_id"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			Err(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}
	got, err := h.svc.Ask(r.Context(), chi.URLParam(r, "id"), body.ProviderConfigID, middleware.ActorFromContext(r.Context()))
	switch {
	case err == nil:
		JSON(w, http.StatusOK, map[string]any{"suggestions": got})
	case errors.Is(err, verifysuggest.ErrNotFound):
		Err(w, http.StatusNotFound, "repo not found")
	case errors.Is(err, verifysuggest.ErrNoProvider), errors.Is(err, verifysuggest.ErrNoModel),
		errors.Is(err, verifysuggest.ErrRunning), errors.Is(err, verifysuggest.ErrCostCeiling),
		errors.Is(err, verifysuggest.ErrNoRepoPath):
		Err(w, http.StatusConflict, err.Error())
	default:
		Err(w, http.StatusBadGateway, err.Error())
	}
}
