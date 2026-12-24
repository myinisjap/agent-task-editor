package handlers_test

import (
	"context"

	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/backup"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type stoppedDispatcher struct {
	paused []agent.PausedProvider
	holds  []agent.UsageLimitHold
	cost   agent.GlobalCostStatus
}

func (stoppedDispatcher) LastSweep() time.Time                                     { return time.Now() }
func (d stoppedDispatcher) GlobalCostStatus() agent.GlobalCostStatus               { return d.cost }
func (d stoppedDispatcher) PausedProviders(context.Context) []agent.PausedProvider { return d.paused }
func (d stoppedDispatcher) ResumeProvider(string) bool                             { return true }
func (d stoppedDispatcher) ResumeAccount(string) bool                              { return true }
func (d stoppedDispatcher) UsageLimitHolds(context.Context) ([]agent.UsageLimitHold, error) {
	return d.holds, nil
}

type fakeBackup struct {
	st       backup.Status
	notified int
}

func (f *fakeBackup) Status() backup.Status { return f.st }
func (f *fakeBackup) Notify()               { f.notified++ }

func TestProviders_StopReasons(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	reset := time.Now().Add(time.Hour)
	d := stoppedDispatcher{
		paused: []agent.PausedProvider{{Provider: "claude", Account: "claude:login", SharedLogin: true, AccountLabel: "server login", Reason: "Not signed in", PausedAt: time.Now()}},
		holds:  []agent.UsageLimitHold{{Pool: "p", Kind: agent.UsageLimitRate, ResetsAt: &reset, ProviderConfigNames: []string{"acct"}}},
		cost:   agent.GlobalCostStatus{Tripped: true, TrippedReason: "daily"},
	}
	h := handlers.NewHealthHandler(q, db, "", "", "", 24*time.Hour, 7, "dev", false, d)
	w := httptest.NewRecorder()
	h.Providers(w, httptest.NewRequest(http.MethodGet, "/health/providers", nil))
	var resp struct {
		Checks []struct {
			ID, Status, Detail string
		} `json:"checks"`
		GlobalCost      agent.GlobalCostStatus `json:"global_cost"`
		UsageLimits     []agent.UsageLimitHold `json:"usage_limits"`
		InUseProviders  []string               `json:"in_use_providers"`
		PausedProviders []agent.PausedProvider `json:"paused_providers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range resp.Checks {
		if c.ID == "claude_cli" {
			found = true
			if c.Status != "error" || !strings.Contains(c.Detail, "Paused (server login): Not signed in") {
				t.Errorf("claude row = %+v", c)
			}
		}
		if c.ID == "codex_cli" && strings.Contains(c.Detail, "Paused") {
			t.Errorf("other provider marked paused: %+v", c)
		}
	}
	if !found {
		t.Fatal("no claude row")
	}
	if !resp.GlobalCost.Tripped || len(resp.UsageLimits) != 1 || resp.UsageLimits[0].ResetsAt == nil || resp.InUseProviders == nil || len(resp.PausedProviders) != 1 {
		t.Errorf("resp = %+v", resp)
	}
}

func TestProviders_NoStopReasonsAreEmptyArrays(t *testing.T) {
	db := openTestDB(t)
	h := handlers.NewHealthHandler(gen.New(db.SQL()), db, "", "", "", 24*time.Hour, 7, "dev", false, nil)
	w := httptest.NewRecorder()
	h.Providers(w, httptest.NewRequest(http.MethodGet, "/health/providers", nil))
	body := w.Body.String()
	for _, k := range []string{`"usage_limits":[]`, `"in_use_providers":[]`, `"paused_providers":[]`} {
		if !strings.Contains(body, k) {
			t.Errorf("missing %s in %s", k, body)
		}
	}
}

func TestProviders_BackupRowUsesSchedulerStatus(t *testing.T) {
	db := openTestDB(t)
	h := handlers.NewHealthHandler(gen.New(db.SQL()), db, "", "", "/b", 24*time.Hour, 7, "dev", false, nil)
	h.SetBackupStatus(&fakeBackup{st: backup.Status{LastFailure: time.Now().Add(-time.Minute), LastError: "disk is full"}})
	w := httptest.NewRecorder()
	h.Providers(w, httptest.NewRequest(http.MethodGet, "/health/providers", nil))
	var resp providersResp
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	for _, c := range resp.Checks {
		if c.ID == "auto_backup" {
			if c.Status != "error" || !strings.Contains(c.Detail, "disk is full") {
				t.Errorf("row = %+v", c)
			}
			return
		}
	}
	t.Fatal("no auto_backup row")
}

func TestBackupSettingsUpdate_NotifiesScheduler(t *testing.T) {
	db := openTestDB(t)
	h := handlers.NewBackupSettingsHandler(gen.New(db.SQL()))
	fb := &fakeBackup{}
	h.SetNotifier(fb)
	req := httptest.NewRequest(http.MethodPut, "/backup/settings", strings.NewReader(`{"interval_seconds":3600,"keep":3}`))
	w := httptest.NewRecorder()
	h.Update(w, req)
	if w.Code != http.StatusOK || fb.notified != 1 {
		t.Fatalf("code=%d notified=%d", w.Code, fb.notified)
	}
	w = httptest.NewRecorder()
	h.Update(w, httptest.NewRequest(http.MethodPut, "/backup/settings", strings.NewReader(`{"interval_seconds":1,"keep":3}`)))
	if fb.notified != 1 {
		t.Error("notified on rejected update")
	}
}

type resumeRecorder struct {
	stoppedDispatcher
	kinds, accounts *[]string
}

func (d resumeRecorder) ResumeProvider(p string) bool { *d.kinds = append(*d.kinds, p); return true }
func (d resumeRecorder) ResumeAccount(a string) bool {
	*d.accounts = append(*d.accounts, a)
	return true
}

func TestResumeProvider_AccountQuery(t *testing.T) {
	db := openTestDB(t)
	var kinds, accounts []string
	d := resumeRecorder{kinds: &kinds, accounts: &accounts}
	h := handlers.NewHealthHandler(gen.New(db.SQL()), db, "", "", "", 24*time.Hour, 7, "dev", false, d)
	do := func(target string) {
		req := httptest.NewRequest(http.MethodPost, target, nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("provider", "claude")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		h.ResumeProvider(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"resumed":true`) {
			t.Fatalf("resume = %d %s", w.Code, w.Body.String())
		}
	}
	do("/health/providers/claude/resume?account=pc-1")
	if len(accounts) != 1 || accounts[0] != "pc-1" || len(kinds) != 0 {
		t.Fatalf("?account= must resume only that account: kinds=%v accounts=%v", kinds, accounts)
	}
	do("/health/providers/claude/resume")
	if len(kinds) != 1 || kinds[0] != "claude" {
		t.Fatalf("without ?account= the whole kind resumes: kinds=%v", kinds)
	}
}

func TestProviders_PausedPayloadHasAccountFields(t *testing.T) {
	db := openTestDB(t)
	d := stoppedDispatcher{paused: []agent.PausedProvider{{
		Provider: "claude", Account: "pc-1", AccountLabel: "Work key", ProviderConfigIDs: []string{"pc-1"},
		ProviderConfigNames: []string{"Work key"}, Reason: "Not logged in", Hint: "Update the API key", PausedAt: time.Now(), Failures: 2,
	}}}
	h := handlers.NewHealthHandler(gen.New(db.SQL()), db, "", "", "", 24*time.Hour, 7, "dev", false, d)
	w := httptest.NewRecorder()
	h.Providers(w, httptest.NewRequest(http.MethodGet, "/health/providers", nil))
	body := w.Body.String()
	for _, want := range []string{`"account":"pc-1"`, `"account_label":"Work key"`, `"shared_login":false`, `"hint":"Update the API key"`, `"failures":2`, `"next_check_at":null`} {
		if !strings.Contains(body, want) {
			t.Errorf("payload missing %s", want)
		}
	}
}
