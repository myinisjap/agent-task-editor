package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestAgentGitHubSettingsHandler_DefaultOnThenToggle(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-token-value")
	db := openTestDB(t)
	h := handlers.NewAgentGitHubSettingsHandler(gen.New(db.SQL()))

	decode := func(w *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret-token-value") {
			t.Fatal("response leaked the token")
		}
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/settings/agent-github", nil))
	m := decode(w)
	if m["enabled"] != true || m["token_available"] != true {
		t.Fatalf("unexpected defaults: %v", m)
	}

	w = httptest.NewRecorder()
	h.Update(w, httptest.NewRequest(http.MethodPut, "/settings/agent-github", strings.NewReader(`{"enabled": false}`)))
	if m := decode(w); m["enabled"] != false {
		t.Fatalf("expected disabled: %v", m)
	}

	w = httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/settings/agent-github", nil))
	if m := decode(w); m["enabled"] != false {
		t.Fatalf("not persisted: %v", m)
	}
}

func TestAgentGitHubSettingsHandler_UpdateRequiresEnabled(t *testing.T) {
	db := openTestDB(t)
	h := handlers.NewAgentGitHubSettingsHandler(gen.New(db.SQL()))
	for _, body := range []string{`{}`, `nope`} {
		w := httptest.NewRecorder()
		h.Update(w, httptest.NewRequest(http.MethodPut, "/settings/agent-github", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("body %q: expected 400, got %d", body, w.Code)
		}
	}
}
