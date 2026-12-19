package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

func TestTasksDelete_RejectsUnsafeID(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	root := t.TempDir()
	upload := filepath.Join(root, "uploads")
	if err := os.MkdirAll(upload, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(root, "sentinel")
	if err := os.WriteFile(sentinel, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), upload, &fakeCanceller{found: map[string]bool{}}, nil, nil)
	for _, id := range []string{"..", ".", "a/b"} {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		req := httptest.NewRequest(http.MethodDelete, "/tasks/x", nil)
		req = req.WithContext(withRouteCtx(req, rctx))
		w := httptest.NewRecorder()
		h.Delete(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("id %q: got %d", id, w.Code)
		}
	}
	if _, err := os.Stat(upload); err != nil {
		t.Fatalf("upload dir removed: %v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel removed: %v", err)
	}
}

func withRouteCtx(req *http.Request, rctx *chi.Context) context.Context {
	return context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
}
