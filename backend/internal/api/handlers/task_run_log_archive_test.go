package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/logretention"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

type archiveEnv struct {
	router http.Handler
	taskID string
	runID  string
	dir    string
	full   string
	exec   func(q string, args ...any)
}

func setupArchiveEnv(t *testing.T, withDir bool) archiveEnv {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "running")
	exec := func(s string, args ...any) {
		if _, err := db.SQL().Exec(s, args...); err != nil {
			t.Fatal(err)
		}
	}
	completed := time.Date(2024, 5, 3, 12, 0, 0, 0, time.UTC)
	exec(`UPDATE agent_runs SET status='completed', completed_at=? WHERE id=?`, completed, runID)

	dir := t.TempDir()
	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	if withDir {
		h.SetLogArchiveDir(dir)
	}
	r := chi.NewRouter()
	r.Get("/tasks/{id}/runs/{run_id}/logs/archive", h.GetRunLogArchive)
	rel, _ := logretention.ArchiveRelPath(runID, completed)
	return archiveEnv{router: r, taskID: taskID, runID: runID, dir: dir, full: filepath.Join(dir, rel), exec: exec}
}

func (e archiveEnv) get(taskID, runID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/tasks/"+taskID+"/runs/"+runID+"/logs/archive", nil)
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func (e archiveEnv) markArchived() {
	e.exec(`UPDATE agent_runs SET logs_archived_at=CURRENT_TIMESTAMP WHERE id=?`, e.runID)
}

func TestGetRunLogArchive_Streams(t *testing.T) {
	e := setupArchiveEnv(t, true)
	e.markArchived()
	body := []byte("\x1f\x8bfake-gzip-bytes")
	_ = os.MkdirAll(filepath.Dir(e.full), 0o750)
	if err := os.WriteFile(e.full, body, 0o600); err != nil {
		t.Fatal(err)
	}
	w := e.get(e.taskID, e.runID)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if w.Body.String() != string(body) {
		t.Error("body mismatch")
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Errorf("content-type %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="`+e.runID+`.jsonl.gz"` {
		t.Errorf("content-disposition %q", cd)
	}
}

func TestGetRunLogArchive_NotArchived404(t *testing.T) {
	e := setupArchiveEnv(t, true)
	_ = os.MkdirAll(filepath.Dir(e.full), 0o750)
	_ = os.WriteFile(e.full, []byte("x"), 0o600)
	if w := e.get(e.taskID, e.runID); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestGetRunLogArchive_MissingFile404(t *testing.T) {
	e := setupArchiveEnv(t, true)
	e.markArchived()
	if w := e.get(e.taskID, e.runID); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestGetRunLogArchive_OtherTask404(t *testing.T) {
	e := setupArchiveEnv(t, true)
	e.markArchived()
	_ = os.MkdirAll(filepath.Dir(e.full), 0o750)
	_ = os.WriteFile(e.full, []byte("x"), 0o600)
	if w := e.get(uuid.NewString(), e.runID); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestGetRunLogArchive_Traversal404(t *testing.T) {
	e := setupArchiveEnv(t, true)
	e.markArchived()
	// A file outside the dir that a naive join would reach.
	secret := filepath.Join(filepath.Dir(e.dir), "secret.jsonl.gz")
	_ = os.WriteFile(secret, []byte("secret"), 0o600)
	for _, id := range []string{"..%2F..%2Fetc%2Fpasswd", "..%2Fsecret", "%2e%2e"} {
		if w := e.get(e.taskID, id); w.Code != http.StatusNotFound {
			t.Errorf("run id %q: got %d", id, w.Code)
		}
	}
}

func TestGetRunLogArchive_DirUnset404(t *testing.T) {
	e := setupArchiveEnv(t, false)
	e.markArchived()
	_ = os.MkdirAll(filepath.Dir(e.full), 0o750)
	_ = os.WriteFile(e.full, []byte("x"), 0o600)
	if w := e.get(e.taskID, e.runID); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}
