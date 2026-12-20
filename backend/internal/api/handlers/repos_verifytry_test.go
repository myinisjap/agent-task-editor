package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type fakeTry struct {
	mu      sync.Mutex
	err     error
	gotCmd  string
	gotTime time.Duration
	state   *agent.VerifyTryState
}

func (f *fakeTry) Start(repo gen.Repo, cmd string, d time.Duration) (agent.VerifyTryState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return agent.VerifyTryState{}, f.err
	}
	f.gotCmd, f.gotTime = cmd, d
	st := agent.VerifyTryState{ID: "verify-try-1", RepoID: repo.ID, Command: cmd, Status: "running"}
	f.state = &st
	return st, nil
}

func (f *fakeTry) Get(id string) (agent.VerifyTryState, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == nil {
		return agent.VerifyTryState{}, false
	}
	return *f.state, true
}

func tryRouter(t *testing.T, svc handlers.VerifyTryService) (http.Handler, string) {
	t.Helper()
	base := t.TempDir()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewReposHandler(q, base, nil)
	if svc != nil {
		h.SetVerifyTry(svc)
	}
	router := chi.NewRouter()
	router.Post("/repos", h.Create)
	router.Patch("/repos/{id}", h.Update)
	router.Post("/repos/{id}/verify/try", h.TryVerify)
	router.Get("/repos/{id}/verify/try", h.GetVerifyTry)
	repoDir := filepath.Join(base, "myrepo")
	initBareGitRepo(t, repoDir)
	w := postJSON(t, router, "/repos", map[string]any{"name": "myrepo", "path": repoDir})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var repo map[string]any
	_ = json.NewDecoder(w.Body).Decode(&repo)
	return router, repo["id"].(string)
}

func TestVerifyTry_Validation(t *testing.T) {
	router, id := tryRouter(t, &fakeTry{})
	cases := []struct {
		name string
		body map[string]any
	}{
		{"empty", map[string]any{"command": "   "}},
		{"too long", map[string]any{"command": strings.Repeat("a", 4097)}},
		{"nul", map[string]any{"command": "echo \x00"}},
		{"timeout 0", map[string]any{"command": "true", "timeout_seconds": 0}},
		{"timeout 3601", map[string]any{"command": "true", "timeout_seconds": 3601}},
	}
	for _, c := range cases {
		if w := postJSON(t, router, "/repos/"+id+"/verify/try", c.body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400: %s", c.name, w.Code, w.Body.String())
		}
	}
	if w := postJSON(t, router, "/repos/nope/verify/try", map[string]any{"command": "true"}); w.Code != http.StatusNotFound {
		t.Errorf("unknown repo: got %d", w.Code)
	}
}

func TestVerifyTry_DefaultsAndGet(t *testing.T) {
	f := &fakeTry{}
	router, id := tryRouter(t, f)

	get := func() int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/repos/"+id+"/verify/try", nil))
		return w.Code
	}
	if c := get(); c != http.StatusNotFound {
		t.Fatalf("get before try: %d", c)
	}
	w := postJSON(t, router, "/repos/"+id+"/verify/try", map[string]any{"command": "  go test  "})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if f.gotCmd != "go test" || f.gotTime != 600*time.Second {
		t.Errorf("got %q / %v", f.gotCmd, f.gotTime)
	}
	if c := get(); c != http.StatusOK {
		t.Errorf("get after try: %d", c)
	}

	if w := patchJSON(t, router, "/repos/"+id, map[string]any{"verify_timeout_seconds": 90}); w.Code != http.StatusOK {
		t.Fatalf("patch: %d", w.Code)
	}
	postJSON(t, router, "/repos/"+id+"/verify/try", map[string]any{"command": "x"})
	if f.gotTime != 90*time.Second {
		t.Errorf("repo default timeout: %v", f.gotTime)
	}
	postJSON(t, router, "/repos/"+id+"/verify/try", map[string]any{"command": "x", "timeout_seconds": 5})
	if f.gotTime != 5*time.Second {
		t.Errorf("explicit timeout: %v", f.gotTime)
	}
}

func TestVerifyTry_ConflictAndUnavailable(t *testing.T) {
	router, id := tryRouter(t, &fakeTry{err: agent.ErrVerifyTryRunning})
	if w := postJSON(t, router, "/repos/"+id+"/verify/try", map[string]any{"command": "true"}); w.Code != http.StatusConflict {
		t.Errorf("running: got %d", w.Code)
	}
	router, id = tryRouter(t, nil)
	if w := postJSON(t, router, "/repos/"+id+"/verify/try", map[string]any{"command": "true"}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("unconfigured: got %d", w.Code)
	}
}
