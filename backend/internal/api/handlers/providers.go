package handlers

import (
	"fmt"
	"math"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// ProviderConfigsHandler owns CRUD for Provider Configs: the provider/model/
// env (API key) triple that Agent Configs and Chat Sessions reference by id.
// Splitting this out of Agent Config lets Chat Sessions reuse the same
// provider/API-key setup without duplicating env vars per feature.
type ProviderConfigsHandler struct {
	q *gen.Queries
}

func NewProviderConfigsHandler(q *gen.Queries) *ProviderConfigsHandler {
	return &ProviderConfigsHandler{q: q}
}

// List returns a page of provider configs, newest first. Query parameters:
//   - limit: page size (default 200, capped at 500)
//   - after: cursor (the id of the last config from the previous page)
//
// The body is a plain JSON array. When more configs remain, the id to pass
// as the next ?after= cursor is returned in the X-Next-Cursor header.
func (h *ProviderConfigsHandler) List(w http.ResponseWriter, r *http.Request) {
	limit := parsePageLimit(r.URL.Query().Get("limit"), defaultConfigPageLimit, maxConfigPageLimit)
	configs, err := h.q.ListProviderConfigsPage(r.Context(), gen.ListProviderConfigsPageParams{
		Column1: r.URL.Query().Get("after"),
		Limit:   int64(limit) + 1,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(configs) > limit {
		configs = configs[:limit]
		w.Header().Set("X-Next-Cursor", configs[len(configs)-1].ID)
	}
	if configs == nil {
		configs = []gen.ProviderConfig{}
	}
	redacted := make([]gen.ProviderConfig, len(configs))
	for i, c := range configs {
		redacted[i] = redactedProviderConfig(c)
	}
	JSON(w, http.StatusOK, redacted)
}

func (h *ProviderConfigsHandler) Get(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.q.GetProviderConfig(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "provider config not found")
		return
	}
	JSON(w, http.StatusOK, redactedProviderConfig(cfg))
}

func (h *ProviderConfigsHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name                  string   `json:"name"`
		Provider              string   `json:"provider"`
		Model                 string   `json:"model"`
		Env                   string   `json:"env"`
		MonthlyCreditLimitUSD *float64 `json:"monthly_credit_limit_usd"`
		CreditResetDay        *int     `json:"credit_reset_day"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Name == "" || body.Provider == "" {
		Err(w, http.StatusBadRequest, "name and provider are required")
		return
	}
	if agent.IsRemovedProvider(body.Provider) {
		Err(w, http.StatusBadRequest, agent.RemovedProviderMessage(body.Provider))
		return
	}
	if !knownProviders[body.Provider] {
		Err(w, http.StatusBadRequest, fmt.Sprintf("unknown provider %q; valid: claude, opencode, qwen_code, codex_cli, antigravity", body.Provider))
		return
	}
	if body.Env == "" {
		body.Env = "{}"
	}
	// mergeEnvJSON against an empty existing map both validates body.Env is a
	// JSON object of string values (any other shape 400s) and strips any key
	// whose value is the redacted sentinel (EnvRedactedValue) — a client that
	// re-POSTs a previously-read (and thus redacted) config shouldn't end up
	// persisting the literal "***" as a secret value.
	mergedEnv, err := mergeEnvJSON(body.Env, "{}")
	if err != nil {
		Err(w, http.StatusBadRequest, "env must be a JSON object of string values")
		return
	}
	body.Env = mergedEnv
	limit, resetDay, verr := validateCreditFields(body.MonthlyCreditLimitUSD, body.CreditResetDay, nil, 1)
	if verr != "" {
		Err(w, http.StatusBadRequest, verr)
		return
	}
	cfg, err := h.q.CreateProviderConfig(r.Context(), gen.CreateProviderConfigParams{
		ID:                    uuid.NewString(),
		Name:                  body.Name,
		Provider:              body.Provider,
		Model:                 body.Model,
		Env:                   body.Env,
		MonthlyCreditLimitUsd: limit,
		CreditResetDay:        int64(resetDay),
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusCreated, redactedProviderConfig(cfg))
}

func (h *ProviderConfigsHandler) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name                  string   `json:"name"`
		Provider              string   `json:"provider"`
		Model                 string   `json:"model"`
		Env                   string   `json:"env"`
		MonthlyCreditLimitUSD *float64 `json:"monthly_credit_limit_usd"`
		CreditResetDay        *int     `json:"credit_reset_day"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	existing, err := h.q.GetProviderConfig(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "provider config not found")
		return
	}

	// A legacy config on a removed provider may still be edited (name, env,
	// ...) with its provider omitted/unchanged so it can be cleaned up, but
	// switching *to* a removed or unknown provider is rejected.
	if body.Provider != "" && body.Provider != existing.Provider {
		if agent.IsRemovedProvider(body.Provider) {
			Err(w, http.StatusBadRequest, agent.RemovedProviderMessage(body.Provider))
			return
		}
		if !knownProviders[body.Provider] {
			Err(w, http.StatusBadRequest, fmt.Sprintf("unknown provider %q; valid: claude, opencode, qwen_code, codex_cli, antigravity", body.Provider))
			return
		}
	}

	if body.Name == "" {
		body.Name = existing.Name
	}
	if body.Provider == "" {
		body.Provider = existing.Provider
	}
	if body.Env == "" {
		// Omitted env means "unchanged" — keep the existing stored value
		// verbatim (do not run it through mergeEnvJSON; there's nothing to
		// merge and existing.Env is already resolved, not redacted).
		body.Env = existing.Env
	} else {
		// A key set to EnvRedactedValue ("***") means "keep the existing
		// value for this key"; any other value overwrites; a key present in
		// existing but omitted here is deleted. See provider_env.go.
		merged, merr := mergeEnvJSON(body.Env, existing.Env)
		if merr != nil {
			Err(w, http.StatusBadRequest, "env must be a JSON object of string values")
			return
		}
		body.Env = merged
	}
	if body.Model == "" {
		body.Model = existing.Model
	}
	limit, resetDay, verr := validateCreditFields(body.MonthlyCreditLimitUSD, body.CreditResetDay, existing.MonthlyCreditLimitUsd, int(existing.CreditResetDay))
	if verr != "" {
		Err(w, http.StatusBadRequest, verr)
		return
	}

	cfg, err := h.q.UpdateProviderConfig(r.Context(), gen.UpdateProviderConfigParams{
		Name:                  body.Name,
		Provider:              body.Provider,
		Model:                 body.Model,
		Env:                   body.Env,
		MonthlyCreditLimitUsd: limit,
		CreditResetDay:        int64(resetDay),
		ID:                    chi.URLParam(r, "id"),
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, redactedProviderConfig(cfg))
}

// Delete blocks deletion (409) if any agent config or chat session still
// references this provider config — removing it out from under them would
// silently break dispatch/chat.
func (h *ProviderConfigsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if n, err := h.q.CountAgentConfigsByProviderConfig(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	} else if n > 0 {
		Err(w, http.StatusConflict, fmt.Sprintf("provider config is used by %d agent config(s)", n))
		return
	}
	if n, err := h.q.CountChatSessionsByProviderConfig(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	} else if n > 0 {
		Err(w, http.StatusConflict, fmt.Sprintf("provider config is used by %d chat session(s)", n))
		return
	}
	if err := h.q.DeleteProviderConfig(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// validateCreditFields resolves the monthly credit limit / reset day for a
// create or update. A nil input keeps the fallback (existing value, or the
// default on create). A limit of 0 is stored as NULL: both mean "no limit".
// Returns a non-empty message on invalid input.
func validateCreditFields(limitIn *float64, dayIn *int, curLimit *float64, curDay int) (*float64, int, string) {
	limit := curLimit
	if limitIn != nil {
		if *limitIn < 0 || math.IsNaN(*limitIn) || math.IsInf(*limitIn, 0) {
			return nil, 0, "monthly_credit_limit_usd must be >= 0"
		}
		if *limitIn == 0 {
			limit = nil
		} else {
			v := *limitIn
			limit = &v
		}
	}
	day := curDay
	if dayIn != nil {
		if *dayIn < 1 || *dayIn > 28 {
			return nil, 0, "credit_reset_day must be between 1 and 28"
		}
		day = *dayIn
	}
	if day < 1 || day > 28 {
		day = 1
	}
	return limit, day, ""
}
