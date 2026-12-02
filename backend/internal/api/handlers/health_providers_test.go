package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func setupHealthRouter(t *testing.T, mcpBinary, repoBaseDir string) (http.Handler, *gen.Queries) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewHealthHandler(q, db, mcpBinary, repoBaseDir, "", 24*time.Hour, 7, "dev", false, nil)

	// Register the agents and provider-configs create routes too, so tests
	// can seed configs and observe how provider-specific checks are
	// (de)emitted. Provider-specific checks are driven by providers actually
	// *referenced* by an enabled agent config or a chat session (see
	// HealthHandler.Providers / ListInUseProviders) — not merely by the
	// existence of a provider_configs row.
	agentsH := handlers.NewAgentsHandler(q, db.SQL())
	providersH := handlers.NewProviderConfigsHandler(q)
	r := chi.NewRouter()
	r.Post("/agents", agentsH.Create)
	r.Put("/agents/{id}", agentsH.Update)
	r.Post("/provider-configs", providersH.Create)
	r.Get("/health/providers", h.Providers)
	return r, q
}

type providersResp struct {
	Checks []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
		Detail string `json:"detail"`
		Hint   string `json:"hint"`
	} `json:"checks"`
}

func getProviders(t *testing.T, router http.Handler) providersResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/health/providers", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp providersResp
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp
}

func (r providersResp) status(id string) string {
	for _, c := range r.Checks {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

func (r providersResp) has(id string) bool {
	for _, c := range r.Checks {
		if c.ID == id {
			return true
		}
	}
	return false
}

// TestProvidersEndpoint_NoConfigs verifies the always-present rows are emitted
// and no provider-specific rows appear when there are no agent configs.
func TestProvidersEndpoint_NoConfigs(t *testing.T) {
	router, _ := setupHealthRouter(t, "", "")
	resp := getProviders(t, router)

	for _, id := range []string{"claude_cli", "codex_cli", "qwen_cli", "opencode_cli", "antigravity", "mcp_sidecar", "gh_auth", "repo_base_dir", "auto_backup", "db_size"} {
		if !resp.has(id) {
			t.Errorf("expected always-present check %q", id)
		}
	}
	for _, id := range []string{"anthropic_api", "llm_api"} {
		if resp.has(id) {
			t.Errorf("did not expect provider check %q with no configs", id)
		}
	}
}

// TestProvidersEndpoint_SurfacesGlobalCostStatus verifies GET
// /health/providers includes the dispatcher's global_cost snapshot when the
// wired dispatcher implements GlobalCostReporter — this is the Health page's
// surface for a tripped daily/monthly spend ceiling.
func TestProvidersEndpoint_SurfacesGlobalCostStatus(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	disp := fakeDispatcherWithCost{
		last:   time.Now(),
		status: agent.GlobalCostStatus{Tripped: true, TrippedReason: "monthly", MonthlySpentUSD: 550, MonthlyLimitUSD: 500},
	}
	h := handlers.NewHealthHandler(q, db, "", "", "", 24*time.Hour, 7, "dev", false, disp)

	req := httptest.NewRequest(http.MethodGet, "/health/providers", nil)
	w := httptest.NewRecorder()
	h.Providers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		GlobalCost agent.GlobalCostStatus `json:"global_cost"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.GlobalCost.Tripped || body.GlobalCost.TrippedReason != "monthly" {
		t.Errorf("expected tripped monthly global_cost, got %+v", body.GlobalCost)
	}
}

// TestProvidersEndpoint_EmitsChecksForConfiguredProviders verifies a check is
// added once an *enabled* agent config references that provider, and that an
// unreferenced provider config (nothing points at it) does not produce a
// check — provider-specific checks track actual usage, not mere existence of
// a provider_configs row, so an unused/disabled config doesn't trigger a
// false-positive readiness warning.
func TestProvidersEndpoint_EmitsChecksForConfiguredProviders(t *testing.T) {
	router, _ := setupHealthRouter(t, "", "")

	var pcResp struct {
		ID string `json:"id"`
	}
	w := postJSON(t, router, "/provider-configs", map[string]any{
		"name":     "qwen-provider",
		"provider": "qwen_code",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("seed provider config: %d %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&pcResp); err != nil {
		t.Fatalf("decode provider config: %v", err)
	}

	// A provider config that exists but isn't referenced by anything yet
	// should not produce a check.
	resp := getProviders(t, router)
	if resp.status("qwen_cli") == "error" || resp.status("qwen_cli") == "warn" {
		t.Errorf("unreferenced qwen_cli must be non-blocking, got %q", resp.status("qwen_cli"))
	}

	// Once an enabled agent config references it, the check should appear.
	var agentResp struct {
		ID string `json:"id"`
	}
	w = postJSON(t, router, "/agents", map[string]any{
		"name":               "qwen-agent",
		"provider_config_id": pcResp.ID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("seed agent config: %d %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&agentResp); err != nil {
		t.Fatalf("decode agent config: %v", err)
	}

	resp = getProviders(t, router)
	if resp.status("qwen_cli") == "info" || resp.status("qwen_cli") == "" {
		t.Errorf("expected qwen_cli severity once an enabled agent config references it, got %q", resp.status("qwen_cli"))
	}
	if resp.status("opencode_cli") == "error" || resp.status("opencode_cli") == "warn" {
		t.Errorf("unused opencode_cli must be non-blocking")
	}

	// Disabling the only agent config that references the provider should
	// make the check disappear again — a disabled config shouldn't keep
	// producing a readiness warning for a provider nothing actually runs.
	if w := putJSON(t, router, "/agents/"+agentResp.ID, map[string]any{"enabled": false}); w.Code != http.StatusOK {
		t.Fatalf("disable agent config: %d %s", w.Code, w.Body.String())
	}
	resp = getProviders(t, router)
	if s := resp.status("qwen_cli"); s == "error" || s == "warn" {
		t.Errorf("qwen_cli must be non-blocking once its only referencing agent config is disabled")
	}
}

// TestProvidersEndpoint_AutoBackupCheck verifies the auto_backup check
// reflects whether BackupDir is configured.
func TestProvidersEndpoint_AutoBackupCheck(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())

	t.Run("disabled when BackupDir is empty", func(t *testing.T) {
		h := handlers.NewHealthHandler(q, db, "", "", "", 24*time.Hour, 7, "dev", false, nil)
		r := chi.NewRouter()
		r.Get("/health/providers", h.Providers)
		resp := getProviders(t, r)
		var found bool
		for _, c := range resp.Checks {
			if c.ID == "auto_backup" {
				found = true
				if c.Status != "warn" {
					t.Errorf("expected auto_backup status=warn when BackupDir unset, got %q", c.Status)
				}
			}
		}
		if !found {
			t.Fatalf("expected auto_backup check to be present")
		}
	})

	t.Run("ok when BackupDir is set", func(t *testing.T) {
		h := handlers.NewHealthHandler(q, db, "", "", "/data/backups", 24*time.Hour, 7, "dev", false, nil)
		r := chi.NewRouter()
		r.Get("/health/providers", h.Providers)
		resp := getProviders(t, r)
		var found bool
		for _, c := range resp.Checks {
			if c.ID == "auto_backup" {
				found = true
				if c.Status != "ok" {
					t.Errorf("expected auto_backup status=ok when BackupDir set, got %q", c.Status)
				}
			}
		}
		if !found {
			t.Fatalf("expected auto_backup check to be present")
		}
	})
}

// TestProvidersEndpoint_DBSizeCheck verifies the db_size check reports the
// on-disk database file size (necessarily > 0 bytes since Open() runs
// migrations, which write to the file).
func TestProvidersEndpoint_DBSizeCheck(t *testing.T) {
	router, _ := setupHealthRouter(t, "", "")
	resp := getProviders(t, router)

	var found bool
	for _, c := range resp.Checks {
		if c.ID == "db_size" {
			found = true
			if c.Status != "ok" {
				t.Errorf("expected db_size status=ok for a real DB file, got %q (detail: %q)", c.Status, c.Detail)
			}
			if c.Detail == "" {
				t.Errorf("expected a non-empty db_size detail")
			}
		}
	}
	if !found {
		t.Fatalf("expected db_size check to be present")
	}
}

// TestProvidersEndpoint_VersionCheck verifies the version check surfaces the
// running build's version, and that the update_check row only appears when
// checkForUpdates is enabled.
func TestProvidersEndpoint_VersionCheck(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())

	t.Run("version row present with configured version", func(t *testing.T) {
		h := handlers.NewHealthHandler(q, db, "", "", "", 24*time.Hour, 7, "v1.2.3", false, nil)
		r := chi.NewRouter()
		r.Get("/health/providers", h.Providers)
		resp := getProviders(t, r)

		var found bool
		for _, c := range resp.Checks {
			if c.ID == "version" {
				found = true
				if c.Status != "ok" {
					t.Errorf("expected version status=ok, got %q", c.Status)
				}
				if c.Detail != "running v1.2.3" {
					t.Errorf("expected detail 'running v1.2.3', got %q", c.Detail)
				}
			}
		}
		if !found {
			t.Fatalf("expected version check to be present")
		}
		if resp.has("update_check") {
			t.Errorf("did not expect update_check row when checkForUpdates is disabled")
		}
	})

	t.Run("update_check row present when checkForUpdates is enabled", func(t *testing.T) {
		h := handlers.NewHealthHandler(q, db, "", "", "", 24*time.Hour, 7, "dev", true, nil)
		r := chi.NewRouter()
		r.Get("/health/providers", h.Providers)
		resp := getProviders(t, r)
		if !resp.has("update_check") {
			t.Errorf("expected update_check row when checkForUpdates is enabled")
		}
	})
}
