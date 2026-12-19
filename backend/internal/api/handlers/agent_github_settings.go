package handlers

import (
	"net/http"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/ghclient"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// AgentGitHubSettingsHandler manages the DB-backed toggle controlling whether
// agents (chat sessions and headless runs) receive the server's GitHub token
// as GH_TOKEN/GITHUB_TOKEN (see migration 111_agent_github_settings). The
// spawn path reads it fresh each time, so changes need no restart.
type AgentGitHubSettingsHandler struct {
	q *gen.Queries
}

func NewAgentGitHubSettingsHandler(q *gen.Queries) *AgentGitHubSettingsHandler {
	return &AgentGitHubSettingsHandler{q: q}
}

type agentGitHubSettingsResponse struct {
	Enabled        bool      `json:"enabled"`
	TokenAvailable bool      `json:"token_available"`
	TokenSource    string    `json:"token_source"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func agentGitHubResponse(row gen.AgentGithubSetting) agentGitHubSettingsResponse {
	ok, note := ghclient.GHAuthStatus()
	return agentGitHubSettingsResponse{
		Enabled:        row.Enabled != 0,
		TokenAvailable: ok,
		TokenSource:    note,
		UpdatedAt:      row.UpdatedAt,
	}
}

// Get returns the current setting plus whether a server token exists.
//
// GET /api/v1/settings/agent-github
func (h *AgentGitHubSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	row, err := h.q.GetAgentGitHubSettings(r.Context())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, agentGitHubResponse(row))
}

type agentGitHubSettingsBody struct {
	Enabled *bool `json:"enabled"`
}

// Update persists the toggle.
//
// PUT /api/v1/settings/agent-github
func (h *AgentGitHubSettingsHandler) Update(w http.ResponseWriter, r *http.Request) {
	var body agentGitHubSettingsBody
	if err := decode(r, &body); err != nil || body.Enabled == nil {
		Err(w, http.StatusBadRequest, "invalid request body: enabled (bool) is required")
		return
	}
	var v int64
	if *body.Enabled {
		v = 1
	}
	row, err := h.q.UpsertAgentGitHubSettings(r.Context(), v)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, agentGitHubResponse(row))
}
