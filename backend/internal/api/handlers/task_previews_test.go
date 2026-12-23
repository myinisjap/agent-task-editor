package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestRepos_PreviewConfig(t *testing.T) {
	base := t.TempDir()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewReposHandler(q, base, nil)
	router := chi.NewRouter()
	router.Post("/repos", h.Create)
	router.Patch("/repos/{id}", h.Update)
	repoDir := filepath.Join(base, "myrepo")
	initBareGitRepo(t, repoDir)

	w := postJSON(t, router, "/repos", map[string]any{
		"name": "myrepo", "path": repoDir,
		"preview_command": "  npm run dev  ", "preview_routes": "/\r\n  /tasks \n\n/inbox", "preview_paths_glob": "web/**\n",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var repo map[string]any
	_ = json.NewDecoder(w.Body).Decode(&repo)
	id := repo["id"].(string)
	if repo["preview_command"] != "npm run dev" || repo["preview_routes"] != "/\n/tasks\n/inbox" || repo["preview_paths_glob"] != "web/**" {
		t.Fatalf("create round-trip: %v", repo)
	}

	// Unrelated patch preserves.
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"name": "renamed"}); w.Code != http.StatusOK {
		t.Fatalf("patch: %d", w.Code)
	}
	stored, _ := q.GetRepo(context.Background(), id)
	if stored.PreviewCommand != "npm run dev" || stored.PreviewRoutes != "/\n/tasks\n/inbox" {
		t.Errorf("unrelated PATCH changed preview config: %+v", stored)
	}

	// Clear one field.
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"preview_routes": ""}); w.Code != http.StatusOK {
		t.Fatalf("clear: %d", w.Code)
	}
	stored, _ = q.GetRepo(context.Background(), id)
	if stored.PreviewRoutes != "" || stored.PreviewCommand != "npm run dev" {
		t.Errorf("after clear: %+v", stored)
	}

	for _, bad := range []map[string]any{
		{"preview_routes": "tasks"},
		{"preview_routes": "http://evil.example/x"},
		{"preview_routes": "/a b"},
		{"preview_command": "x\x00y"},
	} {
		if w = patchJSON(t, router, "/repos/"+id, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%v: want 400, got %d", bad, w.Code)
		}
	}
}

func TestTasks_ListPreviews(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work"})
	if err != nil {
		t.Fatal(err)
	}
	get := func() map[string]any {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID+"/previews", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var out map[string]any
		_ = json.NewDecoder(w.Body).Decode(&out)
		return out
	}
	if got := get(); got["capture"] != nil {
		t.Fatalf("want null capture, got %v", got)
	}

	c, err := q.CreatePreviewCapture(ctx, gen.CreatePreviewCaptureParams{ID: uuid.NewString(), TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := get()["capture"].(map[string]any); got["status"] != "running" {
		t.Errorf("running: %v", got)
	}
	if err := q.CreatePreviewImage(ctx, gen.CreatePreviewImageParams{
		ID: uuid.NewString(), CaptureID: c.ID, TaskID: task.ID, Route: "/", Variant: "after", Width: 1280, Height: 800, Path: task.ID + "/preview-x.png",
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishPreviewCapture(ctx, gen.FinishPreviewCaptureParams{Status: "ok", ID: c.ID}); err != nil {
		t.Fatal(err)
	}
	got := get()["capture"].(map[string]any)
	imgs := got["images"].([]any)
	if got["status"] != "ok" || len(imgs) != 1 {
		t.Fatalf("ok capture: %v", got)
	}
	if u := imgs[0].(map[string]any)["url"]; u != "/api/v1/uploads/"+task.ID+"/preview-x.png" {
		t.Errorf("url = %v", u)
	}

	c2, _ := q.CreatePreviewCapture(ctx, gen.CreatePreviewCaptureParams{ID: uuid.NewString(), TaskID: task.ID})
	_ = q.FinishPreviewCapture(ctx, gen.FinishPreviewCaptureParams{Status: "failed", Error: "boom", ID: c2.ID})
	got = get()["capture"].(map[string]any)
	if got["status"] != "failed" || got["error"] != "boom" || len(got["images"].([]any)) != 0 {
		t.Errorf("failed capture: %v", got)
	}
}

func TestRepos_AutoMergeConfig(t *testing.T) {
	base := t.TempDir()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewReposHandler(q, base, nil)
	router := chi.NewRouter()
	router.Post("/repos", h.Create)
	router.Patch("/repos/{id}", h.Update)
	repoDir := filepath.Join(base, "amrepo")
	initBareGitRepo(t, repoDir)

	w := postJSON(t, router, "/repos", map[string]any{"name": "amrepo", "path": repoDir})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var repo map[string]any
	_ = json.NewDecoder(w.Body).Decode(&repo)
	id := repo["id"].(string)
	if repo["auto_merge_mode"] != "off" || repo["auto_merge_method"] != "squash" {
		t.Fatalf("defaults must be off/squash, got %v / %v", repo["auto_merge_mode"], repo["auto_merge_method"])
	}

	if repo["auto_merge_without_approval"] != float64(0) {
		t.Fatalf("without-approval must default off, got %v", repo["auto_merge_without_approval"])
	}
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"auto_merge_mode": "when_green", "auto_merge_method": "rebase"}); w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body.String())
	}
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"name": "renamed"}); w.Code != http.StatusOK {
		t.Fatalf("unrelated patch: %d", w.Code)
	}
	stored, _ := q.GetRepo(context.Background(), id)
	if stored.AutoMergeWithoutApproval != 0 {
		t.Errorf("omitted field must stay off")
	}
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"auto_merge_without_approval": true}); w.Code != http.StatusOK {
		t.Fatalf("opt-in patch: %d", w.Code)
	}
	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"name": "again"}); w.Code != http.StatusOK {
		t.Fatalf("unrelated patch: %d", w.Code)
	}
	if again, _ := q.GetRepo(context.Background(), id); again.AutoMergeWithoutApproval != 1 {
		t.Errorf("opt-in must persist across unrelated patches")
	}
	if stored.AutoMergeMode != "when_green" || stored.AutoMergeMethod != "rebase" {
		t.Errorf("stored = %q/%q", stored.AutoMergeMode, stored.AutoMergeMethod)
	}
	for _, bad := range []map[string]any{{"auto_merge_mode": "always"}, {"auto_merge_method": "ff"}} {
		if w = patchJSON(t, router, "/repos/"+id, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%v: want 400, got %d", bad, w.Code)
		}
	}
}

func TestRepos_DesignKitPaths(t *testing.T) {
	base := t.TempDir()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewReposHandler(q, base, nil)
	router := chi.NewRouter()
	router.Post("/repos", h.Create)
	router.Patch("/repos/{id}", h.Update)
	router.Get("/repos/{id}", h.Get)
	repoDir := filepath.Join(base, "kitrepo")
	initBareGitRepo(t, repoDir)

	w := postJSON(t, router, "/repos", map[string]any{
		"name": "kitrepo", "path": repoDir, "design_kit_paths": " frontend/src/index.css \r\n\n frontend/tailwind.config.*\n",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var repo map[string]any
	_ = json.NewDecoder(w.Body).Decode(&repo)
	id := repo["id"].(string)
	const want = "frontend/src/index.css\nfrontend/tailwind.config.*"
	if repo["design_kit_paths"] != want {
		t.Fatalf("create round-trip: %v", repo["design_kit_paths"])
	}

	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"name": "renamed"}); w.Code != http.StatusOK {
		t.Fatalf("patch: %d", w.Code)
	}
	stored, _ := q.GetRepo(context.Background(), id)
	if stored.DesignKitPaths != want {
		t.Errorf("unrelated PATCH changed kit: %q", stored.DesignKitPaths)
	}

	gw := httptest.NewRecorder()
	router.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, "/repos/"+id, nil))
	var got map[string]any
	_ = json.NewDecoder(gw.Body).Decode(&got)
	if got["design_kit_paths"] != want {
		t.Errorf("GET: %v", got["design_kit_paths"])
	}

	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"design_kit_paths": "a.css"}); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	stored, _ = q.GetRepo(context.Background(), id)
	if stored.DesignKitPaths != "a.css" {
		t.Errorf("set: %q", stored.DesignKitPaths)
	}

	many := ""
	for i := 0; i < 21; i++ {
		many += "a/b\n"
	}
	for _, bad := range []string{"/abs/x", "../x", "a/../b", "x\x00y", many} {
		if w = patchJSON(t, router, "/repos/"+id, map[string]any{"design_kit_paths": bad}); w.Code != http.StatusBadRequest {
			t.Errorf("%q: want 400, got %d", bad, w.Code)
		}
	}

	if w = patchJSON(t, router, "/repos/"+id, map[string]any{"design_kit_paths": ""}); w.Code != http.StatusOK {
		t.Fatalf("clear: %d", w.Code)
	}
	stored, _ = q.GetRepo(context.Background(), id)
	if stored.DesignKitPaths != "" {
		t.Errorf("clear: %q", stored.DesignKitPaths)
	}
}
