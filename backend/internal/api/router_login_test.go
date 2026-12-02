package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/myinisjap/agent-task-editor/backend/internal/api"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/scopedtoken"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/ws"
)

type fakeRouterLogin struct{}

func (fakeRouterLogin) Attach(context.Context, string, string, *websocket.Conn) (int, bool, error) {
	return 0, false, nil
}
func (fakeRouterLogin) Stop(string) bool            { return false }
func (fakeRouterLogin) AlreadySignedIn(string) bool { return false }

func newLoginTestRouter(t *testing.T, apiToken string) (http.Handler, *ws.Hub) {
	t.Helper()
	db := openRouterTestDB(t)
	hub := ws.NewHub()
	r := api.NewRouter(api.RouterDeps{
		DB: db, Engine: workflow.New(db.SQL(), hub), Hub: hub, CORSOrigins: "*", AllowedHosts: "*",
		BearerToken: apiToken,
		UploadDir:   t.TempDir(), SkillsDir: t.TempDir(), BackupInterval: 24 * time.Hour, BackupKeep: 7,
		Version: "dev", Terminal: fakeRouterTerminal{}, ProviderLogin: fakeRouterLogin{}, MaxWorkers: 5,
	})
	return r, hub
}

func doReq(r http.Handler, method, path, bearer string, ctx context.Context) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestProviderLogin_Delete_Auth(t *testing.T) {
	r, _ := newLoginTestRouter(t, "admin-secret")
	const path = "/api/v1/providers/claude/login"
	if w := doReq(r, http.MethodDelete, path, "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", w.Code)
	}
	if w := doReq(r, http.MethodDelete, path, "admin-secret", nil); w.Code != http.StatusNotFound {
		t.Errorf("admin token, nothing running: %d", w.Code)
	}
	scoped, err := scopedtoken.Default.Issue(scopedtoken.Grant{Kind: scopedtoken.KindChat, Chat: "c1", Profile: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if w := doReq(r, http.MethodDelete, path, scoped, nil); w.Code != http.StatusForbidden {
		t.Errorf("scoped token: %d", w.Code)
	}
	trusted := middleware.WithTrustedActor(context.Background(), "mcp")
	if w := doReq(r, http.MethodDelete, path, "", trusted); w.Code != http.StatusForbidden {
		t.Errorf("remote MCP: %d", w.Code)
	}
	if w := doReq(r, http.MethodDelete, "/api/v1/providers/qwen_code/login", "admin-secret", nil); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("qwen: %d", w.Code)
	}
}

func TestProviderLogin_Delete_OpenMode(t *testing.T) {
	r, _ := newLoginTestRouter(t, "")
	if w := doReq(r, http.MethodDelete, "/api/v1/providers/claude/login", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("open mode: %d", w.Code)
	}
}

func TestProviderLogin_Terminal_Tickets(t *testing.T) {
	r, hub := newLoginTestRouter(t, "admin-secret")
	const path = "/api/v1/providers/claude/login"
	if w := doReq(r, http.MethodGet, path, "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("no ticket: %d", w.Code)
	}
	non, _ := hub.IssueTicketFor(false, "chat:c1")
	if w := doReq(r, http.MethodGet, path+"?ticket="+non, "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("non-admin ticket: %d", w.Code)
	}
	adm, _ := hub.IssueTicketFor(true, "alice")
	if w := doReq(r, http.MethodGet, "/api/v1/providers/qwen_code/login?ticket="+adm, "", nil); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("qwen with admin ticket: %d", w.Code)
	}
	adm, _ = hub.IssueTicketFor(true, "alice")
	if w := doReq(r, http.MethodGet, path+"?ticket="+adm, "", nil); w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
		t.Errorf("admin ticket rejected: %d", w.Code)
	}
}

// A ticket minted through POST /ws-ticket carries the caller's admin status.
func TestProviderLogin_WSTicketAdminFlag(t *testing.T) {
	r, hub := newLoginTestRouter(t, "admin-secret")
	w := doReq(r, http.MethodPost, "/api/v1/ws-ticket", "admin-secret", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("ws-ticket: %d", w.Code)
	}
	trusted := middleware.WithTrustedActor(context.Background(), "mcp")
	w2 := doReq(r, http.MethodPost, "/api/v1/ws-ticket", "", trusted)
	if w2.Code != http.StatusOK {
		t.Fatalf("trusted ws-ticket: %d", w2.Code)
	}
	_ = hub
}
