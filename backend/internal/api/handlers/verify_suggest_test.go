package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/repomap"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/verifysuggest"
)

type fakeVerifyModel struct{ text string }

func (f fakeVerifyModel) Complete(context.Context, string, string) (repomap.Completion, error) {
	return repomap.Completion{Text: f.text, CostUSD: 0.01}, nil
}

func TestVerifySuggestAsk(t *testing.T) {
	base := t.TempDir()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	repoDir := base + "/r"
	initBareGitRepo(t, repoDir)
	for _, args := range [][]string{{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-q", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v\n%s", err, out)
		}
	}
	repo, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{ID: uuid.NewString(), Name: "r", Path: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateProviderConfig(context.Background(), gen.CreateProviderConfigParams{ID: "pc1", Name: "pc", Provider: "claude", Model: "m", Env: "{}"}); err != nil {
		t.Fatal(err)
	}
	svc := verifysuggest.New(db.SQL(), q, func(gen.ProviderConfig) verifysuggest.Model {
		return fakeVerifyModel{text: "<<<VERIFY\n[{\"command\":\"make check\",\"reason\":\"r\"}]\nVERIFY>>>"}
	})
	h := handlers.NewVerifySuggestHandler(svc)
	router := chi.NewRouter()
	router.Post("/repos/{id}/verify/suggest-ai", h.Ask)

	do := func(id, body string) *httptest.ResponseRecorder {
		rw := httptest.NewRecorder()
		router.ServeHTTP(rw, httptest.NewRequest(http.MethodPost, "/repos/"+id+"/verify/suggest-ai", strings.NewReader(body)))
		return rw
	}
	if rw := do("nope", `{"provider_config_id":"pc1"}`); rw.Code != http.StatusNotFound {
		t.Errorf("unknown repo: %d", rw.Code)
	}
	if rw := do(repo.ID, ``); rw.Code != http.StatusConflict {
		t.Errorf("no provider: %d %s", rw.Code, rw.Body.String())
	}
	if rw := do(repo.ID, `{bad`); rw.Code != http.StatusBadRequest {
		t.Errorf("bad json: %d", rw.Code)
	}
	rw := do(repo.ID, `{"provider_config_id":"pc1"}`)
	if rw.Code != http.StatusOK {
		t.Fatalf("ask: %d %s", rw.Code, rw.Body.String())
	}
	var body struct {
		Suggestions []struct{ Command, Source string } `json:"suggestions"`
	}
	_ = json.NewDecoder(rw.Body).Decode(&body)
	if len(body.Suggestions) != 1 || body.Suggestions[0].Command != "make check" || body.Suggestions[0].Source != "ai" {
		t.Errorf("suggestions = %+v", body.Suggestions)
	}
	stored, _ := q.GetRepo(context.Background(), repo.ID)
	if stored.VerifyCommand != "" {
		t.Errorf("AI suggestion must not be saved: %q", stored.VerifyCommand)
	}
}
