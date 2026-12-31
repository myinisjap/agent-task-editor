package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/writeback"
)

// apiTask mirrors the JSON wire format returned by the tasks handler.
// The Attachments field is []string because the handler serialises the stored
// JSON string as a proper JSON array, not a raw string.
type apiTask struct {
	ID                string             `json:"id"`
	Title             string             `json:"title"`
	Description       string             `json:"description"`
	Type              string             `json:"type"`
	Label             string             `json:"label"`
	RepoID            string             `json:"repo_id"`
	WorkflowID        string             `json:"workflow_id"`
	AgentNotes        string             `json:"agent_notes"`
	Attachments       []string           `json:"attachments"`
	Paused            bool               `json:"paused"`
	Archived          bool               `json:"archived"`
	Priority          int                `json:"priority"`
	QueuePosition     *int               `json:"queue_position"`
	CumulativeCostUsd float64            `json:"cumulative_cost_usd"`
	BlockReason       *agent.BlockReason `json:"block_reason"`
	ActiveRunStatus   string             `json:"active_run_status"`
}

// noopPub satisfies agent.Publisher / workflow.Publisher without doing anything.
type noopPub struct{}

func (noopPub) Publish(string, any) {}

// fakeCanceller records the run IDs it was asked to cancel and reports whether
// each was "active" via the found map. saturated controls what Saturated()
// reports (defaults to false, i.e. pool has idle capacity).
type fakeCanceller struct {
	called     []string
	notStarted []string
	queued     []string
	found      map[string]bool
	saturated  bool
}

func (c *fakeCanceller) Cancel(runID string) bool {
	c.called = append(c.called, runID)
	return c.found[runID]
}

func (c *fakeCanceller) CancelIfNotStarted(runID string) bool {
	c.notStarted = append(c.notStarted, runID)
	return c.found[runID]
}

func (c *fakeCanceller) QueuedRunIDs() []string { return c.queued }

func (c *fakeCanceller) Saturated() bool {
	return c.saturated
}

// openTestDB creates a temp SQLite database, seeds the default workflow,
// and registers cleanup functions.
func openTestDB(t *testing.T) *storage.DB {
	t.Helper()
	f, err := os.CreateTemp("", "handler-test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })

	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := storage.SeedDefaultWorkflow(context.Background(), db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return db
}

// setupTaskRouter wires a chi router with tasks routes and returns the
// underlying queries, workflow ID, and repo ID for use in tests.
func setupTaskRouter(t *testing.T) (http.Handler, *gen.Queries, string, string) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	_, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         repoID,
		Name:       "test-repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	})
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)

	r := chi.NewRouter()
	r.Get("/tasks", h.List)
	r.Post("/tasks", h.Create)
	r.Post("/tasks/bulk", h.Bulk)
	r.Get("/tasks/{id}", h.Get)
	r.Patch("/tasks/{id}", h.Update)
	r.Delete("/tasks/{id}", h.Delete)
	r.Patch("/tasks/{id}/label", h.MoveLabel)
	r.Get("/tasks/{id}/runs", h.ListRuns)
	r.Get("/tasks/{id}/verifications", h.ListVerifications)
	r.Get("/tasks/{id}/previews", h.ListPreviews)
	r.Get("/tasks/{id}/runs/{run_id}", h.GetRun)
	r.Get("/tasks/{id}/runs/{run_id}/logs", h.GetRunLogs)
	r.Post("/tasks/{id}/runs/{run_id}/cancel", h.CancelRun)
	r.Patch("/tasks/{id}/pause", h.SetPaused)
	r.Patch("/tasks/{id}/always-ask", h.SetAlwaysAsk)
	r.Get("/tasks/{id}/autonomy-decision", handlers.NewAutonomyHandler(q).GetDecision)
	r.Patch("/tasks/{id}/archive", h.SetArchived)
	r.Post("/tasks/{id}/pr", h.CreatePR)
	r.Patch("/tasks/{id}/git-state", h.UpdateGitState)
	r.Get("/tasks/{id}/label-history", h.ListLabelHistory)
	r.Get("/tasks/{id}/source-comments", h.ListSourceComments)
	r.Get("/tasks/{id}/human-decisions", h.ListHumanDecisions)
	r.Post("/tasks/{id}/approve", h.Approve)
	r.Post("/tasks/{id}/reject", h.Reject)
	r.Patch("/tasks/{id}/notes", h.UpdateNotes)
	r.Post("/tasks/{id}/rerun", h.Rerun)
	r.Get("/tasks/{id}/diff", h.Diff)
	r.Get("/tasks/{id}/diff/head", h.DiffHead)
	r.Post("/tasks/{id}/side-effects/retry", h.RetrySideEffects)
	r.Delete("/tasks/{id}/side-effects", h.DismissSideEffects)
	r.Post("/tasks/{id}/source-update/apply", h.ApplySourceUpdate)
	r.Delete("/tasks/{id}/source-update", h.DiscardSourceUpdate)

	return r, q, wfID, repoID
}

// setupTaskRouterWithWriteback is like setupTaskRouter but also wires a
// writeback.Writeback backed by fake gh-calling functions onto the handler,
// returning the fake so tests can assert on write-back actions without
// shelling out to a real gh binary.
func setupTaskRouterWithWriteback(t *testing.T) (http.Handler, *gen.Queries, string, string, *fakeWriteback) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         repoID,
		Name:       "test-repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)

	fwb := &fakeWriteback{}
	h.SetWriteback(writeback.NewWithClient(q,
		func(ctx context.Context, repoName string, issueNumber int, label string) error {
			fwb.labelCalls = append(fwb.labelCalls, label)
			return nil
		},
		func(ctx context.Context, repoName string, issueNumber int, body string) error {
			fwb.commentCalls = append(fwb.commentCalls, body)
			return nil
		},
		func(ctx context.Context, repoName string, issueNumber int, body string) error {
			fwb.closeCalls = append(fwb.closeCalls, body)
			return nil
		},
	))

	r := chi.NewRouter()
	r.Patch("/tasks/{id}/git-state", h.UpdateGitState)
	r.Post("/tasks/{id}/pr", h.CreatePR)
	r.Get("/tasks/{id}/github-status", h.GitHubStatus)

	return r, q, wfID, repoID, fwb
}

// fakeWriteback records calls made through the writeback seam, mirroring the
// same helper used by internal/ghsync's tests.
type fakeWriteback struct {
	labelCalls   []string
	commentCalls []string
	closeCalls   []string
}

// setupCancelRouter wires just the cancel route against a caller-supplied
// canceller so tests can assert on what the handler signals.
func setupCancelRouter(t *testing.T, canceller handlers.RunCanceller) (http.Handler, *gen.Queries, string, string) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         repoID,
		Name:       "test-repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), canceller, nil, nil)
	r := chi.NewRouter()
	r.Post("/tasks/{id}/runs/{run_id}/steer", h.SteerRun)
	r.Post("/tasks/{id}/runs/{run_id}/cancel", h.CancelRun)
	r.Patch("/tasks/{id}/pause", h.SetPaused)
	r.Post("/tasks/{id}/rerun", h.Rerun)
	return r, q, wfID, repoID
}

// seedRunningRun creates a task plus an agent run in the given status and
// returns their IDs.
func seedRunningRun(t *testing.T, q *gen.Queries, wfID, repoID, status string) (taskID, runID string) {
	t.Helper()
	ctx := context.Background()
	taskID = uuid.NewString()
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: taskID, Title: "Cancel me", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	runID = uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: taskID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: status, ID: runID}); err != nil {
		t.Fatalf("set run status: %v", err)
	}
	return taskID, runID
}

func TestTasks_CancelRun_OK(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "running")
	c.found[runID] = true

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d (%s)", w.Code, w.Body.String())
	}
	if len(c.called) != 1 || c.called[0] != runID {
		t.Errorf("expected Cancel(%s) once, got %v", runID, c.called)
	}
}

func TestTasks_CancelRun_NotRunning(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "completed")

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", w.Code)
	}
	if len(c.called) != 0 {
		t.Errorf("expected Cancel not called for a non-running run, got %v", c.called)
	}
}

func TestTasks_CancelRun_NoLongerActive(t *testing.T) {
	// Run is 'running' in the DB but the pool no longer has it registered.
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "running")

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", w.Code)
	}
}

func TestTasks_CancelRun_WrongTask(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	_, runID := seedRunningRun(t, q, wfID, repoID, "running")

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+uuid.NewString()+"/runs/"+runID+"/cancel", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func jsonBody(t *testing.T, v any) *bytes.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

// ---------- Create ----------

func TestTasks_Create_OK(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{
		"title":       "Fix the bug",
		"description": "details here",
		"repo_id":     repoID,
		"workflow_id": wfID,
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.Title != "Fix the bug" {
		t.Errorf("title: want %q, got %q", "Fix the bug", task.Title)
	}
	if task.Label != "not_ready" {
		t.Errorf("initial label: want 'not_ready', got %q", task.Label)
	}
	if task.Type != "feature" {
		t.Errorf("default type: want 'feature', got %q", task.Type)
	}
	if task.Attachments == nil {
		t.Errorf("attachments: expected empty array, got nil")
	}
}

func TestTasks_Create_WithLabel_LandsDirectlyOnColumn(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	// "work" is not reachable from "not_ready" via a transition edge, but initial
	// placement is not a transition — the task should land straight on "work".
	body := map[string]string{
		"title":       "Ship it",
		"repo_id":     repoID,
		"workflow_id": wfID,
		"label":       "work",
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.Label != "work" {
		t.Errorf("initial label: want 'work', got %q", task.Label)
	}
}

func TestTasks_Create_UnknownLabel_Returns400(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{
		"title":       "bad label",
		"repo_id":     repoID,
		"workflow_id": wfID,
		"label":       "nonexistent",
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for unknown label, got %d: %s", w.Code, w.Body)
	}
}

func TestTasks_Create_MissingTitle_Returns400(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{"repo_id": repoID, "workflow_id": wfID}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestTasks_Create_MissingRepo_Returns400(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	body := map[string]string{"title": "only title"}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

// TestTasks_Create_OmittedWorkflowID_DefaultsToDefaultWorkflow verifies that
// when workflow_id is omitted from the request, the task lands on the
// seeded "Default" workflow rather than requiring the caller to know its id.
func TestTasks_Create_OmittedWorkflowID_DefaultsToDefaultWorkflow(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{
		"title":   "No workflow specified",
		"repo_id": repoID,
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.WorkflowID != wfID {
		t.Errorf("expected task to default to seeded Default workflow %q, got %q", wfID, task.WorkflowID)
	}
}

// TestTasks_Create_OmittedWorkflowID_Multipart_DefaultsToDefaultWorkflow is
// the multipart-form-data equivalent of the JSON-body test above.
func TestTasks_Create_OmittedWorkflowID_Multipart_DefaultsToDefaultWorkflow(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("title", "No workflow specified (multipart)")
	_ = mw.WriteField("repo_id", repoID)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.WorkflowID != wfID {
		t.Errorf("expected task to default to seeded Default workflow %q, got %q", wfID, task.WorkflowID)
	}
}

// TestTasks_Create_Multipart_AttachmentExtensionDerivedFromSniff is an
// end-to-end regression test for #142: an image uploaded via the
// "attachments" multipart field under a dangerous client filename
// (".html") must come back in the created task's attachments list with an
// extension derived from the sniffed content type, not the client name.
func TestTasks_Create_Multipart_AttachmentExtensionDerivedFromSniff(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("title", "Task with polyglot attachment")
	_ = mw.WriteField("repo_id", repoID)
	_ = mw.WriteField("workflow_id", wfID)
	fw, err := mw.CreateFormFile("attachments", "x.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(imgBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if len(task.Attachments) != 1 {
		t.Fatalf("expected exactly 1 attachment, got %v", task.Attachments)
	}
	if filepath.Ext(task.Attachments[0]) != ".png" {
		t.Errorf("expected stored attachment to end in .png (from sniff), got %q", task.Attachments[0])
	}
}

func TestTasks_Create_WithPriority_OK(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]any{
		"title":       "Urgent fix",
		"repo_id":     repoID,
		"workflow_id": wfID,
		"priority":    2,
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.Priority != 2 {
		t.Errorf("expected priority 2, got %d", task.Priority)
	}
}

func TestTasks_Create_DefaultPriority_IsNormal(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{"title": "No priority given", "repo_id": repoID, "workflow_id": wfID}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.Priority != 0 {
		t.Errorf("expected default priority 0 (normal), got %d", task.Priority)
	}
}

func TestTasks_Create_InvalidPriority_Returns400(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]any{
		"title":       "Bad priority",
		"repo_id":     repoID,
		"workflow_id": wfID,
		"priority":    99,
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", w.Code, w.Body)
	}
}

// ---------- List ----------

func TestTasks_List_Empty(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var tasks []apiTask
	if err := json.NewDecoder(w.Body).Decode(&tasks); err != nil {
		t.Fatal(err)
	}
	// tasks may be null in JSON; both nil and empty slice are acceptable
}

func TestTasks_List_WithLabel(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	_, _ = q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Task A",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})
	_, _ = q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Task B",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "done",
	})

	req := httptest.NewRequest(http.MethodGet, "/tasks?label=work", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var tasks []apiTask
	_ = json.NewDecoder(w.Body).Decode(&tasks)
	for _, task := range tasks {
		if task.Label != "work" {
			t.Errorf("label filter returned task with label %q", task.Label)
		}
	}
}

// ---------- Get ----------

func TestTasks_Get_NotFound(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/tasks/does-not-exist", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestTasks_Get_Found(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Fetched",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var got apiTask
	_ = json.NewDecoder(w.Body).Decode(&got)
	if got.ID != task.ID {
		t.Errorf("expected task ID %s, got %s", task.ID, got.ID)
	}
}

// TestTasks_Get_CumulativeCostUsd verifies GET /tasks/{id} surfaces the
// task's lifetime recorded cost across every run (SumTaskCost), not just what
// the first page of GET /tasks/{id}/runs would sum to.
func TestTasks_Get_CumulativeCostUsd(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Costed task",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	for _, cost := range []float64{1.25, 2.50} {
		run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
		if err != nil {
			t.Fatalf("create run: %v", err)
		}
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status:  "completed",
			CostUsd: cost,
			ID:      run.ID,
		}); err != nil {
			t.Fatalf("complete run: %v", err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var got apiTask
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.CumulativeCostUsd != 3.75 {
		t.Errorf("expected cumulative_cost_usd 3.75, got %v", got.CumulativeCostUsd)
	}
}

// ---------- Update ----------

func TestTasks_Update_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Original",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	body := map[string]string{"title": "Updated Title", "description": "new desc", "type": "bug"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Title != "Updated Title" {
		t.Errorf("expected title 'Updated Title', got %q", updated.Title)
	}
	if updated.Type != "bug" {
		t.Errorf("expected type 'bug', got %q", updated.Type)
	}
}

func TestTasks_Update_Priority_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Original",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	body := map[string]any{"priority": 1}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Priority != 1 {
		t.Errorf("expected priority 1, got %d", updated.Priority)
	}
}

func TestTasks_Update_PriorityOmitted_Preserved(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Original",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
		Priority:   2,
	})

	body := map[string]string{"title": "Renamed only"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Priority != 2 {
		t.Errorf("expected priority to be preserved at 2, got %d", updated.Priority)
	}
}

func TestTasks_Update_TitleDescriptionTypeOmitted_Preserved(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:          uuid.NewString(),
		Title:       "Original Title",
		Description: "Original description",
		Type:        "feature",
		WorkflowID:  wfID,
		RepoID:      repoID,
		Label:       "work",
	})

	body := map[string]any{"priority": 2}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Title != "Original Title" {
		t.Errorf("expected title to be preserved, got %q", updated.Title)
	}
	if updated.Description != "Original description" {
		t.Errorf("expected description to be preserved, got %q", updated.Description)
	}
	if updated.Type != "feature" {
		t.Errorf("expected type to be preserved, got %q", updated.Type)
	}
}

func TestTasks_Update_EmptyTitle_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Original",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	body := map[string]string{"title": ""}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body)
	}

	// Confirm the title was not blanked.
	updated, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.Title != "Original" {
		t.Errorf("expected title to remain 'Original', got %q", updated.Title)
	}
}

func TestTasks_Update_InvalidPriority_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Original",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	body := map[string]any{"priority": -7}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", w.Code, w.Body)
	}
}

// ---------- Delete ----------

func TestTasks_Delete_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "To Delete",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	req := httptest.NewRequest(http.MethodDelete, "/tasks/"+task.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("expected 204, got %d", w.Code)
	}

	// Subsequent GET should 404
	req2 := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Errorf("expected 404 after delete, got %d", w2.Code)
	}
}

// TestTasks_Delete_RunLive_Returns409 guards against deleting a task (and
// tearing down its worktree) out from under a live agent run.
func TestTasks_Delete_RunLive_Returns409(t *testing.T) {
	for _, started := range []bool{false, true} { // pending, running
		r, q, wfID, repoID := setupTaskRouter(t)
		ctx := context.Background()
		task, _ := q.CreateTask(ctx, gen.CreateTaskParams{
			ID: uuid.NewString(), Title: "Busy", WorkflowID: wfID, RepoID: repoID, Label: "work",
		})
		runID := uuid.NewString()
		if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
			t.Fatalf("create run: %v", err)
		}
		if started {
			if _, err := q.SetAgentRunStarted(ctx, runID); err != nil {
				t.Fatalf("start run: %v", err)
			}
		}
		if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
			CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: task.ID,
		}); err != nil {
			t.Fatalf("set active run: %v", err)
		}

		req := httptest.NewRequest(http.MethodDelete, "/tasks/"+task.ID, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusConflict {
			t.Fatalf("started=%v: expected 409, got %d: %s", started, w.Code, w.Body)
		}
		if _, err := q.GetTask(ctx, task.ID); err != nil {
			t.Errorf("started=%v: task should still exist: %v", started, err)
		}
		if _, err := q.GetAgentRun(ctx, runID); err != nil {
			t.Errorf("started=%v: run should still exist: %v", started, err)
		}
	}
}

// TestTasks_Delete_IdleTask_RemovesWorktreeAndRow verifies delete of an idle
// task tears down its worktree (keeping the branch) and removes the row.
func TestTasks_Delete_IdleTask_RemovesWorktreeAndRow(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Idle delete", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	wtPath, branch, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch: branch, WorktreePath: wtPath, BaseRef: "main", ID: task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/tasks/"+task.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("expected worktree dir removed, stat err=%v", err)
	}
	if _, err := q.GetTask(ctx, task.ID); err == nil {
		t.Error("expected task row to be deleted")
	}
	if out, err := exec.Command("git", "-C", repoDir, "branch", "--list", branch).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) == "" {
		t.Errorf("expected branch kept (err=%v out=%q)", err, out)
	}
}

// ---------- MoveLabel ----------

func TestTasks_MoveLabel_ValidTransition(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	// not_ready → plan is a valid human transition in the default workflow
	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Label Mover",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "not_ready",
	})

	body := map[string]string{"to_label": "plan"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Label != "plan" {
		t.Errorf("expected label 'plan', got %q", updated.Label)
	}
}

func TestTasks_MoveLabel_MissingToLabel_Returns400(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	body := map[string]string{}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/any-id/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestTasks_MoveLabel_InvalidTransition_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "No jump",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	// work → done has no direct transition defined
	body := map[string]string{"to_label": "done"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid transition, got %d", w.Code)
	}
}

// TestTasks_MoveLabel_RunningRun_Returns409 guards against issue #244: moving
// the label while a run is `running` must be refused rather than silently
// clearing the dispatch lock out from under the live run. See also
// TestTasks_MoveLabel_PendingRun_Returns409 for the narrower "pending" window.
func TestTasks_MoveLabel_RunningRun_Returns409(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Label Mover",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.SetAgentRunStarted(context.Background(), runID); err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                task.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	body := map[string]string{"to_label": "plan"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 while a run is live, got %d: %s", w.Code, w.Body)
	}

	// The label (and the lock) must be untouched.
	unchanged, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if unchanged.Label != "not_ready" {
		t.Errorf("expected label to remain 'not_ready', got %q", unchanged.Label)
	}
	if unchanged.ActiveAgentRunID == nil || *unchanged.ActiveAgentRunID != runID {
		t.Errorf("expected active_agent_run_id to remain %q, got %v", runID, unchanged.ActiveAgentRunID)
	}
}

// TestTasks_MoveLabel_PendingRun_Returns409 guards against the narrower
// window in issue #244 where a run has claimed the task's active-run lock
// (SetTaskActiveRun, done at dispatch time) but the pool worker hasn't yet
// dequeued the job and flipped its status to "running". A human moving the
// label during that "pending" window is just as unsafe as during "running":
// the transition's CAS clears the lock, a new run gets dispatched onto the
// same worktree, and when the pool eventually executes the orphaned pending
// run it can collide with the new one.
func TestTasks_MoveLabel_PendingRun_Returns409(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Label Mover",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	// Deliberately do NOT call SetAgentRunStarted — the run stays "pending",
	// matching the real dispatch sequence where SetTaskActiveRun runs before
	// the pool worker ever picks the job off the queue.
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                task.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if run.Status != "pending" {
		t.Fatalf("test setup expected run status 'pending', got %q", run.Status)
	}

	body := map[string]string{"to_label": "plan"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 while a run is pending (not yet running), got %d: %s", w.Code, w.Body)
	}

	// The label (and the lock) must be untouched.
	unchanged, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if unchanged.Label != "not_ready" {
		t.Errorf("expected label to remain 'not_ready', got %q", unchanged.Label)
	}
	if unchanged.ActiveAgentRunID == nil || *unchanged.ActiveAgentRunID != runID {
		t.Errorf("expected active_agent_run_id to remain %q, got %v", runID, unchanged.ActiveAgentRunID)
	}
}

// TestTasks_MoveLabel_WaitingHumanRun_Allowed asserts the 409 guard is scoped
// to live statuses (running/pending): a `waiting_human` run (the normal state
// while a human decides how to act on an escalation) must not block moving
// the label.
func TestTasks_MoveLabel_WaitingHumanRun_Allowed(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Label Mover",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(context.Background(), gen.UpdateAgentRunStatusParams{Status: "waiting_human", ID: runID}); err != nil {
		t.Fatalf("set run status: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                task.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	body := map[string]string{"to_label": "plan"}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for a waiting_human active run, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Label != "plan" {
		t.Errorf("expected label 'plan', got %q", updated.Label)
	}
}

// ---------- Runs ----------

func TestTasks_ListRuns_Empty(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "No runs yet",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID+"/runs", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

// listRunsPage GETs /tasks/{id}/runs with the given query and returns the
// decoded runs plus the X-Next-Cursor header.
func listRunsPage(t *testing.T, r http.Handler, taskID, query string) ([]gen.AgentRun, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/tasks/"+taskID+"/runs"+query, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET runs%s: expected 200, got %d: %s", query, w.Code, w.Body)
	}
	var runs []gen.AgentRun
	if err := json.NewDecoder(w.Body).Decode(&runs); err != nil {
		t.Fatal(err)
	}
	return runs, w.Header().Get("X-Next-Cursor")
}

func TestTasks_ListRuns_Pagination(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Task with many runs",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Create 5 runs; created_at is assigned by CURRENT_TIMESTAMP so several may
	// share a second — the (created_at, id) cursor must still not skip or repeat.
	for i := 0; i < 5; i++ {
		if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
			ID:     uuid.NewString(),
			TaskID: task.ID,
		}); err != nil {
			t.Fatalf("create run: %v", err)
		}
	}

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		q := "?limit=2"
		if cursor != "" {
			q += "&after=" + cursor
		}
		page, next := listRunsPage(t, r, task.ID, q)
		pages++
		if len(page) > 2 {
			t.Fatalf("page returned %d runs, expected <= 2", len(page))
		}
		for _, run := range page {
			if seen[run.ID] {
				t.Fatalf("run %s returned on more than one page", run.ID)
			}
			seen[run.ID] = true
		}
		if next == "" {
			break
		}
		cursor = next
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 5 {
		t.Fatalf("expected to page through all 5 runs, saw %d", len(seen))
	}
	if _, next := listRunsPage(t, r, task.ID, "?limit=5"); next != "" {
		t.Errorf("a full-size page covering every run should have no next cursor, got %q", next)
	}
}

func TestTasks_ListRuns_LimitCapped(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}

	// An over-max limit must be clamped rather than rejected.
	page, _ := listRunsPage(t, r, task.ID, "?limit=100000")
	if len(page) != 1 {
		t.Fatalf("expected the single run back, got %d", len(page))
	}
}

// ---------- Pause ----------

func TestTasks_SetPaused_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Pausable",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	body := map[string]bool{"paused": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/pause", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if !updated.Paused {
		t.Errorf("expected paused=true in response")
	}
	if updated.Label != "work" {
		t.Errorf("expected label to remain unchanged, got %q", updated.Label)
	}

	// Confirm persisted via a separate GET.
	getReq := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil)
	getW := httptest.NewRecorder()
	r.ServeHTTP(getW, getReq)
	var fetched apiTask
	_ = json.NewDecoder(getW.Body).Decode(&fetched)
	if !fetched.Paused {
		t.Errorf("expected paused to persist, got %+v", fetched)
	}
}

func TestTasks_SetPaused_Unpause(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Resumable",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	if _, err := q.SetTaskPaused(context.Background(), gen.SetTaskPausedParams{Paused: 1, ID: task.ID}); err != nil {
		t.Fatalf("seed paused: %v", err)
	}

	body := map[string]bool{"paused": false}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/pause", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Paused {
		t.Errorf("expected paused=false in response")
	}
}

// TestTasks_SetPaused_UnknownTask verifies pausing a nonexistent task
// returns 404 rather than a raw 500 "sql: no rows in result set" — SetPaused
// uses a `:one` query the same way SetArchived does, so it needs the same
// sql.ErrNoRows -> 404 mapping.
func TestTasks_SetPaused_UnknownTask(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	body := map[string]bool{"paused": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+uuid.NewString()+"/pause", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body)
	}
}

// ---------- List filters / search ----------

// listTasks is a helper that GETs /tasks with the given query string and
// decodes the response.
func listTasks(t *testing.T, r http.Handler, query string) []apiTask {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/tasks"+query, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /tasks%s: expected 200, got %d: %s", query, w.Code, w.Body)
	}
	var tasks []apiTask
	if err := json.NewDecoder(w.Body).Decode(&tasks); err != nil {
		t.Fatal(err)
	}
	return tasks
}

func TestTasks_List_SearchAndFilters(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	mk := func(title, desc, typ string) apiTask {
		task, err := q.CreateTask(ctx, gen.CreateTaskParams{
			ID:          uuid.NewString(),
			Title:       title,
			Description: desc,
			Type:        typ,
			WorkflowID:  wfID,
			RepoID:      repoID,
			Label:       "work",
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return apiTask{ID: task.ID}
	}
	flaky := mk("Fix flaky test", "the websocket test flakes", "bug")
	mk("Upgrade dependency", "bump react to 19", "chore")
	upgradeDesc := mk("Ship dark mode", "also upgrade tailwind while in there", "feature")

	// Free-text search matches title...
	got := listTasks(t, r, "?q=flaky")
	if len(got) != 1 || got[0].ID != flaky.ID {
		t.Errorf("q=flaky: expected exactly the flaky task, got %+v", got)
	}
	// ...and description, case-insensitively.
	got = listTasks(t, r, "?q=UPGRADE")
	if len(got) != 2 {
		t.Errorf("q=UPGRADE: expected 2 tasks (title + description match), got %d", len(got))
	}
	// Search combined with a type filter.
	got = listTasks(t, r, "?q=upgrade&type=feature")
	if len(got) != 1 || got[0].ID != upgradeDesc.ID {
		t.Errorf("q=upgrade&type=feature: expected the dark mode task, got %+v", got)
	}
	// repo_id filter: matching repo returns everything, unknown repo nothing.
	if got = listTasks(t, r, "?repo_id="+repoID); len(got) != 3 {
		t.Errorf("repo_id filter: expected 3 tasks, got %d", len(got))
	}
	if got = listTasks(t, r, "?repo_id=nope"); len(got) != 0 {
		t.Errorf("repo_id=nope: expected 0 tasks, got %d", len(got))
	}
	// git_state filter: nothing has a git state yet.
	if got = listTasks(t, r, "?git_state=pr_open"); len(got) != 0 {
		t.Errorf("git_state=pr_open: expected 0 tasks, got %d", len(got))
	}
}

func TestTasks_List_ArchivedFilter(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	live, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Live", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	archived, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Old", WorkflowID: wfID, RepoID: repoID, Label: "done",
	})
	if _, err := q.SetTaskArchived(ctx, gen.SetTaskArchivedParams{Archived: 1, ID: archived.ID}); err != nil {
		t.Fatalf("archive: %v", err)
	}

	// Default view hides archived tasks.
	got := listTasks(t, r, "")
	if len(got) != 1 || got[0].ID != live.ID {
		t.Errorf("default list: expected only the live task, got %+v", got)
	}
	// archived=only returns just archived tasks.
	got = listTasks(t, r, "?archived=only")
	if len(got) != 1 || got[0].ID != archived.ID || !got[0].Archived {
		t.Errorf("archived=only: expected only the archived task, got %+v", got)
	}
	// archived=all returns everything.
	if got = listTasks(t, r, "?archived=all"); len(got) != 2 {
		t.Errorf("archived=all: expected 2 tasks, got %d", len(got))
	}
	// Invalid value is rejected.
	req := httptest.NewRequest(http.MethodGet, "/tasks?archived=maybe", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("archived=maybe: expected 400, got %d", w.Code)
	}
}

// ---------- Archive ----------

func TestTasks_SetArchived_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Archivable", WorkflowID: wfID, RepoID: repoID, Label: "done",
	})

	body := map[string]bool{"archived": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if !updated.Archived {
		t.Errorf("expected archived=true in response")
	}
	if updated.Label != "done" {
		t.Errorf("expected label to remain unchanged, got %q", updated.Label)
	}
}

func TestTasks_SetArchived_NotFound(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	body := map[string]bool{"archived": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/does-not-exist/archive", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// initGitRepo creates a minimal one-commit git repo at dir, so a real
// `git worktree add`/`remove` can be exercised against it.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(dir+"/README.md", []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "init")
}

// TestTasks_SetArchived_ReclaimsWorktree verifies that archiving a task with
// a provisioned worktree removes the worktree directory (best-effort
// teardown mirroring engine.OnTerminal/Delete's), while its branch — and the
// task's own worktree_path DB field, matching every other teardown path —
// are left alone.
func TestTasks_SetArchived_ReclaimsWorktree(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Non-terminal but archived", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	wtPath, branch, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch: branch, WorktreePath: wtPath, BaseRef: "main", ID: task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("expected worktree dir to exist before archiving: %v", err)
	}

	body := map[string]bool{"archived": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir to be removed after archiving, stat err=%v", err)
	}
	if out, err := exec.Command("git", "-C", repoDir, "branch", "--list", branch).CombinedOutput(); err != nil {
		t.Fatalf("git branch --list: %v: %s", err, out)
	} else if strings.TrimSpace(string(out)) == "" {
		t.Error("expected the task's branch to survive archiving (kept for review)")
	}

	// worktree_path must be cleared, both in the DB and in the response body
	// returned from this same request — otherwise a later unarchive +
	// re-dispatch would try to reuse a directory that no longer exists (see
	// Dispatcher.ensureWorktree's defense-in-depth check for the belt-and-
	// suspenders half of this fix).
	var respBody struct {
		WorktreePath string `json:"worktree_path"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &respBody); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if respBody.WorktreePath != "" {
		t.Errorf("expected worktree_path cleared in the response body, got %q", respBody.WorktreePath)
	}
	reloaded, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if reloaded.WorktreePath != "" {
		t.Errorf("expected worktree_path cleared in the DB, got %q", reloaded.WorktreePath)
	}
	if reloaded.Branch != branch {
		t.Errorf("expected branch to remain unchanged, got %q want %q", reloaded.Branch, branch)
	}
}

// TestTasks_SetArchived_ThenUnarchive_LeavesWorktreePathEmpty is the
// handler-level half of the stale-worktree_path regression test: archiving
// clears worktree_path (see TestTasks_SetArchived_ReclaimsWorktree), and
// unarchiving must not resurrect or otherwise repopulate it — it stays empty
// until the next real dispatch reprovisions a worktree. The dispatcher-level
// half (that ensureWorktree reprovisions rather than reusing a stale,
// deleted path) is covered directly in internal/agent's dispatcher tests,
// since that's where Dispatcher.ensureWorktree lives.
func TestTasks_SetArchived_ThenUnarchive_LeavesWorktreePathEmpty(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Archive then unarchive", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	staleWtPath, _, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch: "some-branch", WorktreePath: staleWtPath, BaseRef: "main", ID: task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}

	// Archive: reclaims (removes) the worktree dir and must clear worktree_path.
	archiveBody := map[string]bool{"archived": true}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, archiveBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("archive: expected 200, got %d: %s", w.Code, w.Body)
	}

	// Unarchive: flips the flag back; must not resurrect the stale path.
	unarchiveBody := map[string]bool{"archived": false}
	req = httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, unarchiveBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unarchive: expected 200, got %d: %s", w.Code, w.Body)
	}

	unarchived, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if unarchived.WorktreePath != "" {
		t.Fatalf("worktree_path should still be empty after unarchiving (nothing re-provisions it until dispatch), got %q", unarchived.WorktreePath)
	}
}

// TestTasks_Archived_ExcludedFromAgentPickup confirms the dispatcher's
// ListAgentPickupTasks query never returns an archived task, even when its
// label is otherwise eligible for agent pickup.
func TestTasks_Archived_ExcludedFromAgentPickup(t *testing.T) {
	_, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Eligible", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{Label: "work", ID: task.ID}); err != nil {
		t.Fatalf("move label: %v", err)
	}
	if _, err := q.SetTaskArchived(ctx, gen.SetTaskArchivedParams{Archived: 1, ID: task.ID}); err != nil {
		t.Fatalf("archive task: %v", err)
	}

	pickup, err := q.ListAgentPickupTasks(ctx)
	if err != nil {
		t.Fatalf("list pickup: %v", err)
	}
	for _, p := range pickup {
		if p.ID == task.ID {
			t.Fatalf("expected archived task to be excluded from ListAgentPickupTasks")
		}
	}
}

// ---------- Bulk ----------

type bulkResponse struct {
	Results []struct {
		ID    string `json:"id"`
		Ok    bool   `json:"ok"`
		Error string `json:"error"`
	} `json:"results"`
}

func TestTasks_Bulk_Archive(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	a, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "A", WorkflowID: wfID, RepoID: repoID, Label: "done",
	})
	b, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "B", WorkflowID: wfID, RepoID: repoID, Label: "done",
	})

	body := map[string]any{"ids": []string{a.ID, b.ID}, "action": "archive"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var resp bulkResponse
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Results) != 2 || !resp.Results[0].Ok || !resp.Results[1].Ok {
		t.Fatalf("expected both results ok, got %+v", resp.Results)
	}

	for _, id := range []string{a.ID, b.ID} {
		task, err := q.GetTask(ctx, id)
		if err != nil {
			t.Fatalf("get task: %v", err)
		}
		if task.Archived == 0 {
			t.Errorf("task %s: expected archived", id)
		}
	}
}

// TestTasks_Bulk_Archive_ReclaimsWorktree verifies the bulk "archive" action
// tears down each archived task's worktree the same way the single-task
// SetArchived endpoint does.
func TestTasks_Bulk_Archive_ReclaimsWorktree(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Bulk archived", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	wtPath, branch, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch: branch, WorktreePath: wtPath, BaseRef: "main", ID: task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}

	body := map[string]any{"ids": []string{task.ID}, "action": "archive"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir to be removed after bulk archive, stat err=%v", err)
	}
}

func TestTasks_Bulk_Move_PartialFailure(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	// "not_ready" → "plan" is a valid human transition in the seeded workflow.
	movable, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Movable", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	})

	body := map[string]any{"ids": []string{movable.ID, "does-not-exist"}, "action": "move", "to_label": "plan"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207, got %d: %s", w.Code, w.Body)
	}
	var resp bulkResponse
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 results, got %+v", resp.Results)
	}
	if !resp.Results[0].Ok {
		t.Errorf("expected move of existing task to succeed: %+v", resp.Results[0])
	}
	if resp.Results[1].Ok || resp.Results[1].Error == "" {
		t.Errorf("expected move of missing task to fail with an error: %+v", resp.Results[1])
	}

	moved, _ := q.GetTask(ctx, movable.ID)
	if moved.Label != "plan" {
		t.Errorf("expected label 'plan' after bulk move, got %q", moved.Label)
	}
}

// TestTasks_Bulk_Move_RunningRun_Refused guards against issue #333: bulk
// "move" must apply the same live-run guard as the single-task
// PATCH /tasks/{id}/label endpoint (see TestTasks_MoveLabel_RunningRun_Returns409).
// Without it, engine.Transition's CAS would silently clear
// active_agent_run_id out from under a running agent run, re-opening the
// #244 double-dispatch window. One task's failure must not abort the rest
// of the batch.
func TestTasks_Bulk_Move_RunningRun_Refused(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	locked, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Locked", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	})
	clean, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Clean", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: locked.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.SetAgentRunStarted(ctx, runID); err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                locked.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	body := map[string]any{"ids": []string{locked.ID, clean.ID}, "action": "move", "to_label": "plan"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207, got %d: %s", w.Code, w.Body)
	}
	var resp bulkResponse
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 results, got %+v", resp.Results)
	}

	byID := make(map[string]struct {
		ID    string `json:"id"`
		Ok    bool   `json:"ok"`
		Error string `json:"error"`
	}, len(resp.Results))
	for _, res := range resp.Results {
		byID[res.ID] = res
	}
	lockedResult, ok := byID[locked.ID]
	if !ok {
		t.Fatalf("missing result for locked task: %+v", resp.Results)
	}
	if lockedResult.Ok || lockedResult.Error == "" {
		t.Errorf("expected locked task's move to fail with an error, got %+v", lockedResult)
	}

	cleanResult, ok := byID[clean.ID]
	if !ok {
		t.Fatalf("missing result for clean task: %+v", resp.Results)
	}
	if !cleanResult.Ok {
		t.Errorf("expected clean task's move to succeed despite the other failure: %+v", cleanResult)
	}

	// The locked task's label and lock must be untouched.
	unchanged, err := q.GetTask(ctx, locked.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if unchanged.Label != "not_ready" {
		t.Errorf("expected label to remain 'not_ready', got %q", unchanged.Label)
	}
	if unchanged.ActiveAgentRunID == nil || *unchanged.ActiveAgentRunID != runID {
		t.Errorf("expected active_agent_run_id to remain %q, got %v", runID, unchanged.ActiveAgentRunID)
	}

	// The clean task moved normally.
	moved, err := q.GetTask(ctx, clean.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if moved.Label != "plan" {
		t.Errorf("expected clean task's label 'plan', got %q", moved.Label)
	}
}

// TestTasks_Bulk_Move_PendingRun_Refused guards against the narrower window
// in issue #244/#333 where a run has claimed the task's active-run lock but
// the pool worker hasn't yet flipped its status to "running". See
// TestTasks_MoveLabel_PendingRun_Returns409 for the single-task equivalent.
func TestTasks_Bulk_Move_PendingRun_Refused(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	locked, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Locked", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: locked.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	// Deliberately do NOT call SetAgentRunStarted — the run stays "pending".
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                locked.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	body := map[string]any{"ids": []string{locked.ID}, "action": "move", "to_label": "plan"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207, got %d: %s", w.Code, w.Body)
	}
	var resp bulkResponse
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Results) != 1 || resp.Results[0].Ok || resp.Results[0].Error == "" {
		t.Fatalf("expected a single failing result, got %+v", resp.Results)
	}

	unchanged, err := q.GetTask(ctx, locked.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if unchanged.Label != "not_ready" {
		t.Errorf("expected label to remain 'not_ready', got %q", unchanged.Label)
	}
	if unchanged.ActiveAgentRunID == nil || *unchanged.ActiveAgentRunID != runID {
		t.Errorf("expected active_agent_run_id to remain %q, got %v", runID, unchanged.ActiveAgentRunID)
	}
}

// TestTasks_Bulk_Move_WaitingHumanRun_Allowed asserts the bulk guard is
// scoped to live statuses only (running/pending), mirroring
// TestTasks_MoveLabel_WaitingHumanRun_Allowed.
func TestTasks_Bulk_Move_WaitingHumanRun_Allowed(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Waiting", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	})

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: "waiting_human", ID: runID}); err != nil {
		t.Fatalf("set run status: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID,
		ActiveAgentRunID:  &runID,
		ID:                task.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	body := map[string]any{"ids": []string{task.ID}, "action": "move", "to_label": "plan"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for a waiting_human active run, got %d: %s", w.Code, w.Body)
	}
	var resp bulkResponse
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Results) != 1 || !resp.Results[0].Ok {
		t.Fatalf("expected the move to succeed, got %+v", resp.Results)
	}

	moved, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if moved.Label != "plan" {
		t.Errorf("expected label 'plan', got %q", moved.Label)
	}
}

func TestTasks_Bulk_Validation(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	tooManyIDs := make([]string, 201)
	for i := range tooManyIDs {
		tooManyIDs[i] = uuid.NewString()
	}

	cases := []map[string]any{
		{"ids": []string{}, "action": "archive"},    // empty ids
		{"ids": []string{"x"}, "action": "explode"}, // unknown action
		{"ids": []string{"x"}, "action": "move"},    // move without to_label
		{"ids": tooManyIDs, "action": "archive"},    // over the bulk-size cap
	}
	for i, body := range cases {
		req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("case %d: expected 400, got %d", i, w.Code)
		}
	}
}

func TestTasks_Bulk_Pause(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	task, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "P", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})

	body := map[string]any{"ids": []string{task.ID}, "action": "pause"}
	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(ctx, task.ID)
	if got.Paused == 0 {
		t.Errorf("expected task paused after bulk pause")
	}

	body = map[string]any{"ids": []string{task.ID}, "action": "resume"}
	req = httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	got, _ = q.GetTask(ctx, task.ID)
	if got.Paused != 0 {
		t.Errorf("expected task unpaused after bulk resume")
	}
}

// TestTasks_Paused_ExcludedFromAgentPickup confirms the dispatcher's
// ListAgentPickupTasks query never returns a paused task, even when its
// label is otherwise eligible for agent pickup.
func TestTasks_Paused_ExcludedFromAgentPickup(t *testing.T) {
	_, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	// "work" is an agent-trigger label in the seeded default workflow.
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Eligible for pickup",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{Label: "work", ID: task.ID}); err != nil {
		t.Fatalf("move label: %v", err)
	}

	pickup, err := q.ListAgentPickupTasks(ctx)
	if err != nil {
		t.Fatalf("list pickup: %v", err)
	}
	found := false
	for _, p := range pickup {
		if p.ID == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected unpaused eligible task to be returned by ListAgentPickupTasks")
	}

	if _, err := q.SetTaskPaused(ctx, gen.SetTaskPausedParams{Paused: 1, ID: task.ID}); err != nil {
		t.Fatalf("pause task: %v", err)
	}

	pickup, err = q.ListAgentPickupTasks(ctx)
	if err != nil {
		t.Fatalf("list pickup after pause: %v", err)
	}
	for _, p := range pickup {
		if p.ID == task.ID {
			t.Fatalf("expected paused task to be excluded from ListAgentPickupTasks")
		}
	}
}

// setupQueuePositionRouter wires GET /tasks/{id} against a canceller whose
// Saturated() reports the given value, so tests can assert queue_position
// gating on pool saturation.
func setupQueuePositionRouter(t *testing.T, saturated bool) (http.Handler, *gen.Queries, string, string) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         repoID,
		Name:       "test-repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}, saturated: saturated}, nil, nil)
	r := chi.NewRouter()
	r.Get("/tasks/{id}", h.Get)
	return r, q, wfID, repoID
}

// TestTasks_Get_QueuePosition verifies GET /tasks/{id} surfaces a derived
// queue_position for a task currently eligible for agent pickup when the
// worker pool is saturated, and omits it (nil) for a task that is not
// eligible (paused) regardless of saturation.
func TestTasks_Get_QueuePosition(t *testing.T) {
	r, q, wfID, repoID := setupQueuePositionRouter(t, true)
	ctx := context.Background()

	// "plan" is an agent-trigger label in the seeded default workflow.
	eligible, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Eligible",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	notEligible, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Paused, not eligible",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := q.SetTaskPaused(ctx, gen.SetTaskPausedParams{Paused: 1, ID: notEligible.ID}); err != nil {
		t.Fatalf("pause task: %v", err)
	}

	// Eligible task should have a non-nil queue position when the pool is saturated.
	req := httptest.NewRequest(http.MethodGet, "/tasks/"+eligible.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	_ = json.NewDecoder(w.Body).Decode(&got)
	if got.QueuePosition == nil {
		t.Fatalf("expected non-nil queue_position for an eligible task when pool is saturated")
	}
	if *got.QueuePosition < 0 {
		t.Errorf("expected a non-negative queue_position, got %d", *got.QueuePosition)
	}

	// Paused task should have a nil queue position even when saturated.
	req = httptest.NewRequest(http.MethodGet, "/tasks/"+notEligible.ID, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var gotPaused apiTask
	_ = json.NewDecoder(w.Body).Decode(&gotPaused)
	if gotPaused.QueuePosition != nil {
		t.Errorf("expected nil queue_position for a paused (non-eligible) task, got %d", *gotPaused.QueuePosition)
	}
}

// TestTasks_Get_QueuePosition_NotSaturated verifies that an eligible task's
// queue_position stays nil when the worker pool has idle capacity — it will
// be picked up on the next sweep rather than actually waiting, so the
// "queued" badge should not be shown.
func TestTasks_Get_QueuePosition_NotSaturated(t *testing.T) {
	r, q, wfID, repoID := setupQueuePositionRouter(t, false)
	ctx := context.Background()

	eligible, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Eligible",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+eligible.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	_ = json.NewDecoder(w.Body).Decode(&got)
	if got.QueuePosition != nil {
		t.Errorf("expected nil queue_position for an eligible task when pool has idle capacity, got %d", *got.QueuePosition)
	}
}

// fakeBlockReasonResolver returns a scripted reason for the task ids present
// in its reasons map, ignoring every other task passed to ResolveMany — good
// enough to test the handler's plumbing (blockReasonMap/applyBlockReason)
// without re-testing agent.BlockReasonResolver's own predicate logic (see
// internal/agent/blockreason_test.go for that).
type fakeBlockReasonResolver struct {
	reasons map[string]*agent.BlockReason
}

func (f *fakeBlockReasonResolver) ResolveMany(_ context.Context, tasks []gen.Task) (map[string]*agent.BlockReason, error) {
	out := make(map[string]*agent.BlockReason)
	for _, t := range tasks {
		if r, ok := f.reasons[t.ID]; ok {
			out[t.ID] = r
		}
	}
	return out, nil
}

// setupBlockReasonRouter wires both GET /tasks and GET /tasks/{id} against a
// fakeBlockReasonResolver so tests can assert block_reason plumbing without
// depending on real dispatcher state.
func setupBlockReasonRouter(t *testing.T, resolver handlers.BlockReasonResolver) (http.Handler, *gen.Queries, string, string) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         repoID,
		Name:       "test-repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, resolver)
	r := chi.NewRouter()
	r.Get("/tasks", h.List)
	r.Get("/tasks/{id}", h.Get)
	return r, q, wfID, repoID
}

// TestTasks_Get_BlockReason verifies GET /tasks/{id} surfaces the resolver's
// block_reason for a blocked task and omits it for one the resolver has no
// entry for.
func TestTasks_Get_BlockReason(t *testing.T) {
	reason := &agent.BlockReason{Code: agent.BlockPaused, Message: "task is paused"}
	resolver := &fakeBlockReasonResolver{reasons: map[string]*agent.BlockReason{}}
	r, q, wfID, repoID := setupBlockReasonRouter(t, resolver)
	ctx := context.Background()

	blockedTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Blocked", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	resolver.reasons[blockedTask.ID] = reason

	notBlocked, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Not blocked", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+blockedTask.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	_ = json.NewDecoder(w.Body).Decode(&got)
	if got.BlockReason == nil {
		t.Fatal("expected non-nil block_reason for a blocked task")
	}
	if got.BlockReason.Code != agent.BlockPaused {
		t.Errorf("expected code %q, got %q", agent.BlockPaused, got.BlockReason.Code)
	}
	if got.BlockReason.Message != "task is paused" {
		t.Errorf("expected message %q, got %q", "task is paused", got.BlockReason.Message)
	}

	req = httptest.NewRequest(http.MethodGet, "/tasks/"+notBlocked.ID, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var gotNotBlocked apiTask
	_ = json.NewDecoder(w.Body).Decode(&gotNotBlocked)
	if gotNotBlocked.BlockReason != nil {
		t.Errorf("expected nil block_reason for a non-blocked task, got %+v", gotNotBlocked.BlockReason)
	}
}

// TestTasks_Get_BlockReason_NilResolver verifies GET /tasks/{id} omits
// block_reason entirely (no panic, no error) when no resolver is wired —
// mirrors the h.canceller == nil guard used elsewhere in this handler.
func TestTasks_Get_BlockReason_NilResolver(t *testing.T) {
	r, q, wfID, repoID := setupBlockReasonRouter(t, nil)
	ctx := context.Background()

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Task", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	_ = json.NewDecoder(w.Body).Decode(&got)
	if got.BlockReason != nil {
		t.Errorf("expected nil block_reason with no resolver wired, got %+v", got.BlockReason)
	}
}

// TestTasks_List_BlockReason verifies GET /tasks surfaces block_reason per
// row using a single resolver call across the whole page (the fake records
// nothing about call count, but this exercises the List code path in
// addition to Get's).
func TestTasks_List_BlockReason(t *testing.T) {
	reason := &agent.BlockReason{Code: agent.BlockRateLimited, Message: "rate limited"}
	resolver := &fakeBlockReasonResolver{reasons: map[string]*agent.BlockReason{}}
	r, q, wfID, repoID := setupBlockReasonRouter(t, resolver)
	ctx := context.Background()

	blockedTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Blocked", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	resolver.reasons[blockedTask.ID] = reason

	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Not blocked", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got []apiTask
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	found := false
	for _, tk := range got {
		if tk.ID != blockedTask.ID {
			if tk.BlockReason != nil {
				t.Errorf("expected nil block_reason for task %q, got %+v", tk.ID, tk.BlockReason)
			}
			continue
		}
		found = true
		if tk.BlockReason == nil || tk.BlockReason.Code != agent.BlockRateLimited {
			t.Errorf("expected block_reason code %q for task %q, got %+v", agent.BlockRateLimited, tk.ID, tk.BlockReason)
		}
	}
	if !found {
		t.Fatalf("expected blocked task %q in list response", blockedTask.ID)
	}
}

func TestTasks_List_ActiveRunStatus(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	want := map[string]string{}
	for _, status := range []string{"running", "waiting_human"} {
		taskID, runID := seedRunningRun(t, q, wfID, repoID, status)
		if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
			CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
		}); err != nil {
			t.Fatalf("set active run: %v", err)
		}
		want[taskID] = status
	}
	idle, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Idle", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	want[idle.ID] = ""

	req := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got []apiTask
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	seen := 0
	for _, tk := range got {
		exp, ok := want[tk.ID]
		if !ok {
			continue
		}
		seen++
		if tk.ActiveRunStatus != exp {
			t.Errorf("task %s: active_run_status = %q, want %q", tk.ID, tk.ActiveRunStatus, exp)
		}
	}
	if seen != len(want) {
		t.Fatalf("saw %d of %d seeded tasks", seen, len(want))
	}
}

// ---------- CreatePR (POST /tasks/{id}/pr) ----------

func TestCreatePR_TaskNotFound_Returns404(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/tasks/does-not-exist/pr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body)
	}
}

func TestCreatePR_NoBranch_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Needs a branch",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+task.ID+"/pr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "no branch") {
		t.Errorf("expected 'no branch' error, got %s", w.Body)
	}
}

func TestCreatePR_RepoWithoutRemote_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)

	// The test repo is created without a remote_url, so a branched task is
	// rejected before any push/gh invocation.
	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID:         uuid.NewString(),
		Title:      "Has a branch",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "work",
	})
	if err := q.SetTaskWorktree(context.Background(), gen.SetTaskWorktreeParams{
		Branch:  "ate-has-a-branch-1234",
		BaseRef: "origin/main",
		ID:      task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+task.ID+"/pr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "remote_url") {
		t.Errorf("expected 'remote_url' error, got %s", w.Body)
	}
}

// ---------- Pagination ----------

// listTasksPage GETs /tasks with the given query and returns the decoded tasks
// plus the X-Next-Cursor header.
func listTasksPage(t *testing.T, r http.Handler, query string) ([]apiTask, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/tasks"+query, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /tasks%s: expected 200, got %d: %s", query, w.Code, w.Body)
	}
	var tasks []apiTask
	if err := json.NewDecoder(w.Body).Decode(&tasks); err != nil {
		t.Fatal(err)
	}
	return tasks, w.Header().Get("X-Next-Cursor")
}

func TestTasks_List_Pagination(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()

	// Create 5 tasks; created_at is assigned by CURRENT_TIMESTAMP so several may
	// share a second — the (created_at, id) cursor must still not skip or repeat.
	for i := 0; i < 5; i++ {
		if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
			ID:         uuid.NewString(),
			Title:      "Task",
			WorkflowID: wfID,
			RepoID:     repoID,
			Label:      "work",
		}); err != nil {
			t.Fatalf("create task: %v", err)
		}
	}

	// Walk the full list in pages of 2, collecting ids and asserting no dupes.
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		q := "?limit=2"
		if cursor != "" {
			q += "&after=" + cursor
		}
		page, next := listTasksPage(t, r, q)
		pages++
		if len(page) > 2 {
			t.Fatalf("page returned %d tasks, expected <= 2", len(page))
		}
		for _, task := range page {
			if seen[task.ID] {
				t.Fatalf("task %s returned on more than one page", task.ID)
			}
			seen[task.ID] = true
		}
		if next == "" {
			break
		}
		cursor = next
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 5 {
		t.Fatalf("expected to page through all 5 tasks, saw %d", len(seen))
	}
	// 5 tasks / 2 per page = 3 pages, and the last full page must not advertise
	// a further cursor once the extra look-ahead row is exhausted.
	if _, next := listTasksPage(t, r, "?limit=5"); next != "" {
		t.Errorf("a full-size page covering every task should have no next cursor, got %q", next)
	}
}

func TestTasks_List_LimitCapped(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	// An over-max limit must be clamped rather than rejected.
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	page, _ := listTasksPage(t, r, "?limit=100000")
	if len(page) != 1 {
		t.Fatalf("expected the single task back, got %d", len(page))
	}
}

// seedRun creates an agent run with n log entries spaced one second apart and
// returns the run id.
func seedRun(t *testing.T, q *gen.Queries, taskID string, n int) string {
	t.Helper()
	ctx := context.Background()
	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID:     runID,
		TaskID: taskID,
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		if err := q.CreateAgentLog(ctx, gen.CreateAgentLogParams{
			ID:         uuid.NewString(),
			AgentRunID: runID,
			Timestamp:  base.Add(time.Duration(i) * time.Second),
			Type:       "text",
			Content:    fmt.Sprintf("line %d", i),
		}); err != nil {
			t.Fatalf("create log: %v", err)
		}
	}
	return runID
}

// getLogsPage GETs a run's logs and returns the decoded entries plus the
// X-Has-More and X-Prev-Cursor headers.
func getLogsPage(t *testing.T, r http.Handler, taskID, runID, query string) ([]gen.AgentLog, bool, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/tasks/"+taskID+"/runs/"+runID+"/logs"+query, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET logs%s: expected 200, got %d: %s", query, w.Code, w.Body)
	}
	var logs []gen.AgentLog
	if err := json.NewDecoder(w.Body).Decode(&logs); err != nil {
		t.Fatal(err)
	}
	return logs, w.Header().Get("X-Has-More") == "true", w.Header().Get("X-Prev-Cursor")
}

func TestTasks_RunLogs_Pagination(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	task, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	runID := seedRun(t, q, task.ID, 5)

	// No cursor returns the newest page (tail), in chronological order.
	page, hasMore, prev := getLogsPage(t, r, task.ID, runID, "?limit=2")
	if len(page) != 2 {
		t.Fatalf("expected 2 log entries, got %d", len(page))
	}
	if page[0].Content != "line 3" || page[1].Content != "line 4" {
		t.Errorf("tail page should be the two newest in order, got %q,%q", page[0].Content, page[1].Content)
	}
	if !hasMore || prev == "" {
		t.Fatalf("expected has_more with a prev cursor, got hasMore=%v prev=%q", hasMore, prev)
	}
	if prev != page[0].ID {
		t.Errorf("prev cursor should be the oldest id in the page")
	}

	// Walk backwards to the start via the before cursor, collecting everything.
	seen := map[string]bool{}
	for _, l := range page {
		seen[l.ID] = true
	}
	cursor := prev
	for {
		older, more, p := getLogsPage(t, r, task.ID, runID, "?limit=2&before="+cursor)
		for i := 1; i < len(older); i++ {
			if older[i-1].Content >= older[i].Content {
				t.Errorf("page not in chronological order: %q then %q", older[i-1].Content, older[i].Content)
			}
		}
		for _, l := range older {
			if seen[l.ID] {
				t.Fatalf("log %s returned twice across pages", l.ID)
			}
			seen[l.ID] = true
		}
		if !more {
			break
		}
		cursor = p
	}
	if len(seen) != 5 {
		t.Fatalf("expected to page through all 5 log entries, saw %d", len(seen))
	}
}

// fakeReplyDispatcher records DispatchReply calls and returns a scripted result.
type fakeReplyDispatcher struct {
	calledTask string
	calledMsg  string
	runID      string
	err        error
}

func (f *fakeReplyDispatcher) DispatchReply(_ context.Context, taskID, message string) (string, error) {
	f.calledTask = taskID
	f.calledMsg = message
	if f.err != nil {
		return "", f.err
	}
	return f.runID, nil
}

// setupReplyRouter wires just the reply route against a caller-supplied dispatcher.
func setupReplyRouter(t *testing.T, disp handlers.ReplyDispatcher) (http.Handler, *gen.Queries, string, string) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID: repoID, Name: "test-repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, disp, nil)
	r := chi.NewRouter()
	r.Post("/tasks/{id}/runs/{run_id}/reply", h.ReplyRun)
	return r, q, wfID, repoID
}

// seedWaitingRun creates a task with an active waiting_human run.
func seedWaitingRun(t *testing.T, q *gen.Queries, wfID, repoID string) (taskID, runID string) {
	t.Helper()
	taskID, runID = seedRunningRun(t, q, wfID, repoID, "waiting_human")
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}
	return taskID, runID
}

func TestTasks_ReplyRun_OK(t *testing.T) {
	disp := &fakeReplyDispatcher{runID: "new-run"}
	r, q, wfID, repoID := setupReplyRouter(t, disp)
	taskID, runID := seedWaitingRun(t, q, wfID, repoID)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/reply",
		strings.NewReader(`{"message":"  use approach B  "}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d (%s)", w.Code, w.Body.String())
	}
	if disp.calledTask != taskID || disp.calledMsg != "use approach B" {
		t.Errorf("expected DispatchReply(%s, trimmed message), got (%s, %q)", taskID, disp.calledTask, disp.calledMsg)
	}
}

func TestTasks_ReplyRun_EmptyMessage(t *testing.T) {
	disp := &fakeReplyDispatcher{runID: "new-run"}
	r, q, wfID, repoID := setupReplyRouter(t, disp)
	taskID, runID := seedWaitingRun(t, q, wfID, repoID)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/reply",
		strings.NewReader(`{"message":"   "}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
	if disp.calledTask != "" {
		t.Error("dispatcher must not be called for an empty message")
	}
}

func TestTasks_ReplyRun_NotActiveRun(t *testing.T) {
	disp := &fakeReplyDispatcher{runID: "new-run"}
	r, q, wfID, repoID := setupReplyRouter(t, disp)
	// waiting_human run exists but is not marked as the task's active run.
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "waiting_human")

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/reply",
		strings.NewReader(`{"message":"hello"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestTasks_ReplyRun_WrongTask(t *testing.T) {
	disp := &fakeReplyDispatcher{runID: "new-run"}
	r, q, wfID, repoID := setupReplyRouter(t, disp)
	_, runID := seedWaitingRun(t, q, wfID, repoID)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+uuid.NewString()+"/runs/"+runID+"/reply",
		strings.NewReader(`{"message":"hello"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestTasks_ReplyRun_DispatcherNotWaiting(t *testing.T) {
	disp := &fakeReplyDispatcher{err: agent.ErrRunNotWaiting}
	r, q, wfID, repoID := setupReplyRouter(t, disp)
	taskID, runID := seedWaitingRun(t, q, wfID, repoID)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/reply",
		strings.NewReader(`{"message":"hello"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d (%s)", w.Code, w.Body.String())
	}
}

// ---------- Write-back wiring (UpdateGitState) ----------

func TestUpdateGitState_PRMerged_TriggersWriteback(t *testing.T) {
	r, q, wfID, repoID, fwb := setupTaskRouterWithWriteback(t)

	remote := "https://github.com/acme/widgets"
	if _, err := q.UpdateRepo(context.Background(), gen.UpdateRepoParams{
		ID:                    repoID,
		Name:                  "test-repo",
		Path:                  t.TempDir(),
		RemoteUrl:             &remote,
		WorkflowID:            &wfID,
		IssueWritebackEnabled: 1,
	}); err != nil {
		t.Fatalf("update repo: %v", err)
	}

	task, err := q.CreateSourcedTask(context.Background(), gen.CreateSourcedTaskParams{
		ID:          uuid.NewString(),
		Title:       "Imported task",
		WorkflowID:  wfID,
		RepoID:      repoID,
		Label:       "work",
		Attachments: "[]",
		Source:      "github",
		SourceRef:   "acme/widgets#5",
	})
	if err != nil {
		t.Fatalf("create sourced task: %v", err)
	}
	if _, err := q.SetTaskPR(context.Background(), gen.SetTaskPRParams{
		GitState: "pr_open",
		PrUrl:    "https://github.com/acme/widgets/pull/5",
		ID:       task.ID,
	}); err != nil {
		t.Fatalf("set task pr: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/git-state", strings.NewReader(`{"git_state":"pr_merged"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	if len(fwb.closeCalls) != 1 {
		t.Fatalf("expected 1 close-with-comment call, got %d: %v", len(fwb.closeCalls), fwb.closeCalls)
	}

	updated, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WritebackClosed == 0 {
		t.Error("expected writeback_closed to be set")
	}
}

func TestUpdateGitState_PRMerged_WritebackDisabled_NoOp(t *testing.T) {
	r, q, wfID, repoID, fwb := setupTaskRouterWithWriteback(t)

	// Write-back not enabled on this repo.
	task, err := q.CreateSourcedTask(context.Background(), gen.CreateSourcedTaskParams{
		ID:          uuid.NewString(),
		Title:       "Imported task",
		WorkflowID:  wfID,
		RepoID:      repoID,
		Label:       "work",
		Attachments: "[]",
		Source:      "github",
		SourceRef:   "acme/widgets#5",
	})
	if err != nil {
		t.Fatalf("create sourced task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/git-state", strings.NewReader(`{"git_state":"pr_merged"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	if len(fwb.closeCalls) != 0 {
		t.Fatalf("expected no close-with-comment calls, got %v", fwb.closeCalls)
	}
}

func TestUpdateGitState_NonMergedState_NoWriteback(t *testing.T) {
	r, q, wfID, repoID, fwb := setupTaskRouterWithWriteback(t)

	remote := "https://github.com/acme/widgets"
	if _, err := q.UpdateRepo(context.Background(), gen.UpdateRepoParams{
		ID:                    repoID,
		Name:                  "test-repo",
		Path:                  t.TempDir(),
		RemoteUrl:             &remote,
		WorkflowID:            &wfID,
		IssueWritebackEnabled: 1,
	}); err != nil {
		t.Fatalf("update repo: %v", err)
	}

	task, err := q.CreateSourcedTask(context.Background(), gen.CreateSourcedTaskParams{
		ID:          uuid.NewString(),
		Title:       "Imported task",
		WorkflowID:  wfID,
		RepoID:      repoID,
		Label:       "work",
		Attachments: "[]",
		Source:      "github",
		SourceRef:   "acme/widgets#5",
	})
	if err != nil {
		t.Fatalf("create sourced task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/git-state", strings.NewReader(`{"git_state":"pr_open"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	if len(fwb.closeCalls) != 0 {
		t.Fatalf("expected no close-with-comment calls for a non-merged state, got %v", fwb.closeCalls)
	}
}

// ---------- Approve / Reject / UpdateNotes / Rerun / ListLabelHistory ----------

func TestTasks_Approve_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/approve", jsonBody(t, map[string]string{"note": "lgtm"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Label != "done" {
		t.Errorf("expected label 'done', got %q", got.Label)
	}
}

func TestTasks_Approve_UnknownTask(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+uuid.NewString()+"/approve", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestTasks_Approve_NoHumanTransition(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	// "work" has no human transition defined from it in the default workflow.
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Working", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/approve", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body)
	}
}

func TestTasks_Approve_RunningRunBlocks(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: taskID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(context.Background(), gen.UpdateAgentRunStatusParams{Status: "running", ID: runID}); err != nil {
		t.Fatalf("set run status: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ID: taskID, CurrentAgentRunID: &runID, ActiveAgentRunID: &runID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/approve", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body)
	}
}

func TestTasks_Reject_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/reject", jsonBody(t, map[string]string{"note": "needs work"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Label != "work" {
		t.Errorf("expected label 'work', got %q", got.Label)
	}
}

func TestTasks_Reject_ToLabelOverride(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review-plan",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/reject", jsonBody(t, map[string]string{"to_label": "plan"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Label != "plan" {
		t.Errorf("expected label 'plan', got %q", got.Label)
	}
}

func TestTasks_Reject_NotePersistedAsFeedback(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: taskID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(context.Background(), gen.UpdateAgentRunStatusParams{Status: "completed", ID: runID}); err != nil {
		t.Fatalf("set run status: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ID: taskID, CurrentAgentRunID: &runID, ActiveAgentRunID: nil,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/reject", jsonBody(t, map[string]string{"note": "please fix X"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if run.Feedback == nil || *run.Feedback != "please fix X" {
		t.Errorf("expected feedback to be persisted, got %v", run.Feedback)
	}
}

func TestTasks_Reject_InvalidBody(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/reject", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestTasks_Reject_UnknownTask(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+uuid.NewString()+"/reject", jsonBody(t, map[string]string{}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestTasks_UpdateNotes_Replace(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/notes", jsonBody(t, map[string]any{"notes": "first note"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}

	req = httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/notes", jsonBody(t, map[string]any{"notes": "second note"}))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.AgentNotes != "second note" {
		t.Errorf("expected notes replaced, got %q", got.AgentNotes)
	}
}

func TestTasks_UpdateNotes_Append(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/notes", jsonBody(t, map[string]any{"notes": "first note"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}

	req = httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/notes", jsonBody(t, map[string]any{"notes": "second note", "append": true}))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var got apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := "first note\n\nsecond note"
	if got.AgentNotes != want {
		t.Errorf("expected notes %q, got %q", want, got.AgentNotes)
	}
}

func TestTasks_UpdateNotes_AppendUnknownTask(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+uuid.NewString()+"/notes", jsonBody(t, map[string]any{"notes": "x", "append": true}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestTasks_UpdateNotes_InvalidBody(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/notes", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func rerunReq(r http.Handler, taskID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/rerun", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTasks_Rerun_ClearsActiveRun(t *testing.T) {
	ctx := context.Background()
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "waiting_human")
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		ID: taskID, CurrentAgentRunID: &runID, ActiveAgentRunID: &runID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}
	if _, err := q.IncrementTaskFailureCount(ctx, taskID); err != nil {
		t.Fatalf("incr: %v", err)
	}

	if w := rerunReq(r, taskID); w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body)
	}
	task, err := q.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.ActiveAgentRunID != nil {
		t.Errorf("expected active run cleared, got %v", *task.ActiveAgentRunID)
	}
	if task.ConsecutiveFailureCount != 0 {
		t.Errorf("failure count = %d, want 0", task.ConsecutiveFailureCount)
	}
}

func TestTasks_Rerun_NoActiveRun(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID, _ := seedRunningRun(t, q, wfID, repoID, "failed")
	if w := rerunReq(r, taskID); w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body)
	}
}

func TestTasks_Rerun_InProgressRun_Conflict(t *testing.T) {
	for _, status := range []string{"running", "pending"} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			r, q, wfID, repoID := setupTaskRouter(t)
			taskID, runID := seedRunningRun(t, q, wfID, repoID, status)
			if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
				ID: taskID, CurrentAgentRunID: &runID, ActiveAgentRunID: &runID,
			}); err != nil {
				t.Fatalf("set active run: %v", err)
			}
			if _, err := q.IncrementTaskFailureCount(ctx, taskID); err != nil {
				t.Fatalf("incr: %v", err)
			}
			w := rerunReq(r, taskID)
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "run in progress") {
				t.Fatalf("expected 409 run in progress, got %d: %s", w.Code, w.Body)
			}
			task, _ := q.GetTask(ctx, taskID)
			if task.ActiveAgentRunID == nil || *task.ActiveAgentRunID != runID {
				t.Errorf("active run changed: %v", task.ActiveAgentRunID)
			}
			if task.ConsecutiveFailureCount != 1 {
				t.Errorf("failure count = %d, want 1", task.ConsecutiveFailureCount)
			}
		})
	}
}

// A run claimed between Rerun's read and its release must not be dropped.
func TestTasks_Rerun_RaceNewRunClaimed(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wfs, _ := q.ListWorkflows(ctx)
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	router := chi.NewRouter()
	router.Post("/tasks/{id}/rerun", h.Rerun)

	taskID, r1 := seedRunningRun(t, q, wfID, repoID, "waiting_human")
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{ID: taskID, CurrentAgentRunID: &r1, ActiveAgentRunID: &r1}); err != nil {
		t.Fatalf("set active: %v", err)
	}
	r2 := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: r2, TaskID: taskID}); err != nil {
		t.Fatalf("create r2: %v", err)
	}
	h.SetBeforeRerunRelease(func() {
		if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{ID: taskID, CurrentAgentRunID: &r2, ActiveAgentRunID: &r2}); err != nil {
			t.Errorf("swap active: %v", err)
		}
	})
	if w := rerunReq(router, taskID); w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body)
	}
	task, _ := q.GetTask(ctx, taskID)
	if task.ActiveAgentRunID == nil || *task.ActiveAgentRunID != r2 {
		t.Errorf("active run = %v, want %s", task.ActiveAgentRunID, r2)
	}
}

func TestTasks_Rerun_UnknownTask(t *testing.T) {
	r, _, _, _ := setupTaskRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/tasks/"+uuid.NewString()+"/rerun", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestTasks_ListLabelHistory_OrderedOldestFirst(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Task", WorkflowID: wfID, RepoID: repoID, Label: "not_ready",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	moveTo := func(label string) {
		req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/label", jsonBody(t, map[string]string{"to_label": label}))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("move to %s: expected 200, got %d: %s", label, w.Code, w.Body)
		}
	}
	moveTo("plan")
	moveTo("review-plan")

	req := httptest.NewRequest(http.MethodGet, "/tasks/"+taskID+"/label-history", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	var history []struct {
		FromLabel string `json:"from_label"`
		ToLabel   string `json:"to_label"`
		CreatedAt string `json:"created_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(history) < 2 {
		t.Fatalf("expected at least 2 history entries, got %d", len(history))
	}
	if history[0].ToLabel != "plan" {
		t.Errorf("expected first entry to be the move to 'plan', got %q", history[0].ToLabel)
	}
	if history[len(history)-1].ToLabel != "review-plan" {
		t.Errorf("expected last entry to be the move to 'review-plan', got %q", history[len(history)-1].ToLabel)
	}
}

// TestTasks_Create_DefaultsWorkflowWhenOmitted exercises
// resolveDefaultWorkflowID's happy path: creating a task without a
// workflow_id resolves to the seeded "Default" workflow rather than
// erroring or requiring the caller to already know its id.
func TestTasks_Create_DefaultsWorkflowWhenOmitted(t *testing.T) {
	r, _, wfID, repoID := setupTaskRouter(t)

	body := map[string]string{
		"title":   "No explicit workflow",
		"repo_id": repoID,
	}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.WorkflowID != wfID {
		t.Errorf("expected task to default to the seeded workflow %s, got %s", wfID, task.WorkflowID)
	}
}

// TestTasks_Create_DefaultsToAlphabeticallyFirstWorkflow_WhenNoneNamedDefault
// exercises resolveDefaultWorkflowID's fallback branch: when the "Default"
// workflow has been renamed (or never existed), task creation without an
// explicit workflow_id falls back to the alphabetically-first workflow by
// name rather than erroring.
func TestTasks_Create_DefaultsToAlphabeticallyFirstWorkflow_WhenNoneNamedDefault(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})

	wfs, err := q.ListWorkflows(context.Background())
	if err != nil || len(wfs) == 0 {
		t.Fatalf("expected a seeded workflow, err=%v wfs=%v", err, wfs)
	}
	// Rename the seeded "Default" workflow away, and add a second workflow
	// that alphabetically precedes it, so the fallback path is unambiguous.
	if _, err := q.UpdateWorkflow(context.Background(), gen.UpdateWorkflowParams{
		ID: wfs[0].ID, Name: "Zulu", Description: wfs[0].Description,
	}); err != nil {
		t.Fatalf("rename workflow: %v", err)
	}
	alpha, err := q.CreateWorkflow(context.Background(), gen.CreateWorkflowParams{
		ID: uuid.NewString(), Name: "Alpha", Description: "",
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if _, err := q.CreateWorkflowLabel(context.Background(), gen.CreateWorkflowLabelParams{
		ID: uuid.NewString(), WorkflowID: alpha.ID, Name: "not_ready", Color: "#888", SortOrder: 0, AgentIgnore: 1,
	}); err != nil {
		t.Fatalf("create label: %v", err)
	}

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID: repoID, Name: "test-repo", Path: t.TempDir(), WorkflowID: &wfs[0].ID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	r := chi.NewRouter()
	r.Post("/tasks", h.Create)

	body := map[string]string{"title": "No explicit workflow", "repo_id": repoID}
	req := httptest.NewRequest(http.MethodPost, "/tasks", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body)
	}
	var task apiTask
	if err := json.NewDecoder(w.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.WorkflowID != alpha.ID {
		t.Errorf("expected task to default to the alphabetically-first workflow %s (Alpha), got %s", alpha.ID, task.WorkflowID)
	}
}

// TestTasks_SetArchived_ReclaimWaitsForRepoGitLock asserts the archive-time
// worktree removal serializes on agent.RepoGitLock(repo.Path): while another
// git op holds the lock the worktree must survive, and once released the
// removal proceeds.
func TestTasks_SetArchived_ReclaimWaitsForRepoGitLock(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Locked archive", WorkflowID: wfID, RepoID: repoID, Label: "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	wtPath, branch, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch: branch, WorktreePath: wtPath, BaseRef: "main", ID: task.ID,
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}

	lock := agent.RepoGitLock(repoDir)
	lock.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			lock.Unlock()
		}
	}()

	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, map[string]bool{"archived": true}))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		done <- w.Code
	}()

	select {
	case code := <-done:
		t.Fatalf("archive finished (%d) while the repo git lock was held", code)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree removed while the repo git lock was held: %v", err)
	}

	lock.Unlock()
	unlocked = true
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("expected 200, got %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("archive did not finish after the lock was released")
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree removed after lock release, stat err=%v", err)
	}
}

// ---------- MoveLabel (force) ----------

func forceMove(t *testing.T, h http.Handler, taskID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/label", jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok-alice")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestTasks_MoveLabel_Force_BypassesTransitionTable(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	h := middleware.BearerAuth("", map[string]string{"alice": "tok-alice"})(r)
	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Wedged", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})

	// Without force, work -> not_ready is rejected.
	if w := forceMove(t, h, task.ID, map[string]any{"to_label": "not_ready"}); w.Code != http.StatusBadRequest {
		t.Fatalf("non-forced illegal move: expected 400, got %d: %s", w.Code, w.Body)
	}

	w := forceMove(t, h, task.ID, map[string]any{"to_label": "not_ready", "note": "stuck", "force": true})
	if w.Code != http.StatusOK {
		t.Fatalf("forced move: expected 200, got %d: %s", w.Code, w.Body)
	}
	var updated apiTask
	_ = json.NewDecoder(w.Body).Decode(&updated)
	if updated.Label != "not_ready" {
		t.Errorf("expected label not_ready, got %q", updated.Label)
	}

	hist, err := q.ListTaskLabelHistory(context.Background(), task.ID)
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v len=%d", err, len(hist))
	}
	e := hist[0]
	if e.ActorID == nil || *e.ActorID != "alice" {
		t.Errorf("expected actor alice, got %v", e.ActorID)
	}
	if e.Note == nil || *e.Note != "Forced move: stuck" {
		t.Errorf("unexpected note %v", e.Note)
	}
	if e.Trigger != "human" || e.ToLabel != "not_ready" {
		t.Errorf("unexpected history row %+v", e)
	}
}

func TestTasks_MoveLabel_Force_UnknownLabel_Returns400(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Wedged", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	w := forceMove(t, r, task.ID, map[string]any{"to_label": "no_such_label", "force": true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(context.Background(), task.ID)
	if got.Label != "work" {
		t.Errorf("label should be unchanged, got %q", got.Label)
	}
}

func TestTasks_MoveLabel_Force_LiveRun_Returns409(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	task, _ := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Busy", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.SetAgentRunStarted(context.Background(), runID); err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: task.ID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}
	w := forceMove(t, r, task.ID, map[string]any{"to_label": "not_ready", "force": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(context.Background(), task.ID)
	if got.Label != "work" || got.ActiveAgentRunID == nil {
		t.Errorf("task should be untouched, got label=%q active=%v", got.Label, got.ActiveAgentRunID)
	}
}

// ---------- Side effects (outbox) ----------

type sideEffectsView struct {
	ID          string `json:"id"`
	SideEffects []struct {
		Kind      string  `json:"kind"`
		Status    string  `json:"status"`
		Attempts  int     `json:"attempts"`
		LastError *string `json:"last_error"`
	} `json:"side_effects"`
}

func TestTasks_SideEffects_GetListAndRetry(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	task, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "T", WorkflowID: wfID, RepoID: repoID, Label: "review",
	})
	other, _ := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Other", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})

	get := func(id string) sideEffectsView {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tasks/"+id, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("get: %d %s", w.Code, w.Body)
		}
		var v sideEffectsView
		_ = json.NewDecoder(w.Body).Decode(&v)
		return v
	}

	// Empty outbox serializes as an array, not null.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tasks/"+task.ID, nil))
	if !strings.Contains(w.Body.String(), `"side_effects":[]`) {
		t.Fatalf("expected empty side_effects array, got %s", w.Body)
	}

	if err := q.EnqueueTaskSideEffect(ctx, gen.EnqueueTaskSideEffectParams{ID: uuid.NewString(), TaskID: task.ID, Kind: "create_pr"}); err != nil {
		t.Fatal(err)
	}
	msg := "gh: not authenticated"
	row, _ := q.ListDueTaskSideEffects(ctx, gen.ListDueTaskSideEffectsParams{NextAt: time.Now().Add(time.Hour), Limit: 10})
	if err := q.FailTaskSideEffect(ctx, gen.FailTaskSideEffectParams{ID: row[0].ID, Attempts: 8, LastError: &msg}); err != nil {
		t.Fatal(err)
	}

	v := get(task.ID)
	if len(v.SideEffects) != 1 || v.SideEffects[0].Kind != "create_pr" || v.SideEffects[0].Status != "failed" ||
		v.SideEffects[0].LastError == nil || *v.SideEffects[0].LastError != msg {
		t.Fatalf("unexpected side_effects: %+v", v.SideEffects)
	}
	if got := get(other.ID); len(got.SideEffects) != 0 {
		t.Fatalf("other task should have none, got %+v", got.SideEffects)
	}

	// List includes it too.
	lw := httptest.NewRecorder()
	r.ServeHTTP(lw, httptest.NewRequest(http.MethodGet, "/tasks", nil))
	var list []sideEffectsView
	_ = json.NewDecoder(lw.Body).Decode(&list)
	found := false
	for _, it := range list {
		if it.ID == task.ID && len(it.SideEffects) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("list did not include side_effects: %s", lw.Body)
	}

	// Retry requeues the failed row.
	rw := httptest.NewRecorder()
	r.ServeHTTP(rw, httptest.NewRequest(http.MethodPost, "/tasks/"+task.ID+"/side-effects/retry", nil))
	if rw.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", rw.Code, rw.Body)
	}
	if v := get(task.ID); len(v.SideEffects) != 1 || v.SideEffects[0].Status != "pending" || v.SideEffects[0].Attempts != 0 {
		t.Fatalf("expected pending after retry, got %+v", v.SideEffects)
	}

	// Nothing failed now: 409. Unknown task: 404.
	rw = httptest.NewRecorder()
	r.ServeHTTP(rw, httptest.NewRequest(http.MethodPost, "/tasks/"+task.ID+"/side-effects/retry", nil))
	if rw.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", rw.Code)
	}
	rw = httptest.NewRecorder()
	r.ServeHTTP(rw, httptest.NewRequest(http.MethodPost, "/tasks/nope/side-effects/retry", nil))
	if rw.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rw.Code)
	}
}

func TestTasks_SourceUpdate_ApplyAndDiscard(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Old", Description: "old body", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	hold := func() {
		if err := q.UpsertTaskSourcePending(ctx, gen.UpsertTaskSourcePendingParams{
			TaskID: task.ID, Title: "New", Description: "new body", Type: "bug",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing pending: both are conflicts; unknown task is 404.
	if w := do(http.MethodPost, "/tasks/"+task.ID+"/source-update/apply"); w.Code != http.StatusConflict {
		t.Errorf("apply with none pending: %d", w.Code)
	}
	if w := do(http.MethodDelete, "/tasks/"+task.ID+"/source-update"); w.Code != http.StatusConflict {
		t.Errorf("discard with none pending: %d", w.Code)
	}
	if w := do(http.MethodPost, "/tasks/nope/source-update/apply"); w.Code != http.StatusNotFound {
		t.Errorf("apply unknown task: %d", w.Code)
	}

	// The pending edit is surfaced on GET and in the list.
	hold()
	gw := do(http.MethodGet, "/tasks/"+task.ID)
	var got struct {
		SourcePendingUpdate *struct {
			Title string `json:"title"`
			Type  string `json:"type"`
		} `json:"source_pending_update"`
	}
	if err := json.NewDecoder(gw.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.SourcePendingUpdate == nil || got.SourcePendingUpdate.Title != "New" {
		t.Fatalf("source_pending_update = %+v", got.SourcePendingUpdate)
	}
	if lw := do(http.MethodGet, "/tasks"); !strings.Contains(lw.Body.String(), `"source_pending_update":{`) {
		t.Errorf("list missing source_pending_update: %s", lw.Body)
	}

	// Apply overwrites the task and clears the pending row.
	aw := do(http.MethodPost, "/tasks/"+task.ID+"/source-update/apply")
	if aw.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", aw.Code, aw.Body)
	}
	updated, _ := q.GetTask(ctx, task.ID)
	if updated.Title != "New" || updated.Description != "new body" || updated.Type != "bug" {
		t.Errorf("task after apply = %+v", updated)
	}
	if _, err := q.GetTaskSourcePending(ctx, task.ID); err == nil {
		t.Errorf("pending row should be gone after apply")
	}

	// Discard leaves the task alone and hides the edit.
	if err := q.UpsertTaskSourcePending(ctx, gen.UpsertTaskSourcePendingParams{
		TaskID: task.ID, Title: "Newer", Description: "x", Type: "bug",
	}); err != nil {
		t.Fatal(err)
	}
	dw := do(http.MethodDelete, "/tasks/"+task.ID+"/source-update")
	if dw.Code != http.StatusOK {
		t.Fatalf("discard: %d %s", dw.Code, dw.Body)
	}
	if !strings.Contains(dw.Body.String(), `"source_pending_update":null`) {
		t.Errorf("discard response still has pending: %s", dw.Body)
	}
	after, _ := q.GetTask(ctx, task.ID)
	if after.Title != "New" {
		t.Errorf("discard changed the task: %q", after.Title)
	}
	if w := do(http.MethodPost, "/tasks/"+task.ID+"/source-update/apply"); w.Code != http.StatusConflict {
		t.Errorf("apply after discard: %d", w.Code)
	}
}

func TestTasks_DismissSideEffects(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "T", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	do := func(path string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, path, nil))
		return w.Code
	}
	if c := do("/tasks/nope/side-effects"); c != http.StatusNotFound {
		t.Fatalf("unknown task: %d", c)
	}
	if c := do("/tasks/" + task.ID + "/side-effects"); c != http.StatusConflict {
		t.Fatalf("none failed: %d", c)
	}
	if err := q.EnqueueTaskSideEffect(ctx, gen.EnqueueTaskSideEffectParams{ID: uuid.NewString(), TaskID: task.ID, Kind: "create_pr"}); err != nil {
		t.Fatal(err)
	}
	// Pending (not failed) rows are not dismissable.
	if c := do("/tasks/" + task.ID + "/side-effects"); c != http.StatusConflict {
		t.Fatalf("pending only: %d", c)
	}
	rows, _ := q.ListDueTaskSideEffects(ctx, gen.ListDueTaskSideEffectsParams{NextAt: time.Now().Add(time.Hour), Limit: 10})
	msg := "boom"
	if err := q.FailTaskSideEffect(ctx, gen.FailTaskSideEffectParams{ID: rows[0].ID, Attempts: 8, LastError: &msg}); err != nil {
		t.Fatal(err)
	}
	if c := do("/tasks/" + task.ID + "/side-effects"); c != http.StatusNoContent {
		t.Fatalf("dismiss: %d", c)
	}
	if c := do("/tasks/" + task.ID + "/side-effects"); c != http.StatusConflict {
		t.Fatalf("after dismiss: %d", c)
	}
}

// ---------- Archive vs. live runs ----------

// archiveFixtureTask creates a task with a real git worktree and, when
// runStatus is non-empty, an active run in that status
// ("pending"/"running"/"waiting_human").
func archiveFixtureTask(t *testing.T, q *gen.Queries, wfID, repoID, repoDir, runStatus string) (gen.Task, string) {
	t.Helper()
	ctx := context.Background()
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "Archive me", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	wtPath, branch, _, err := agent.ProvisionChatWorktree(ctx, repoDir, task.ID, task.Title)
	if err != nil {
		t.Fatalf("provision worktree: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{Branch: branch, WorktreePath: wtPath, BaseRef: "main", ID: task.ID}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}
	if runStatus != "" {
		runID := uuid.NewString()
		if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
			t.Fatalf("create run: %v", err)
		}
		switch runStatus {
		case "running":
			if _, err := q.SetAgentRunStarted(ctx, runID); err != nil {
				t.Fatalf("start run: %v", err)
			}
		case "waiting_human":
			if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{Status: "waiting_human", ID: runID}); err != nil {
				t.Fatalf("park run: %v", err)
			}
		}
		if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: task.ID}); err != nil {
			t.Fatalf("set active run: %v", err)
		}
	}
	return task, wtPath
}

func archiveRepo(t *testing.T, q *gen.Queries, wfID string) (string, string) {
	t.Helper()
	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{ID: repoID, Name: "git-repo", Path: repoDir, WorkflowID: &wfID}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	return repoID, repoDir
}

func TestTasks_Archive_RunLive_Returns409(t *testing.T) {
	for _, status := range []string{"pending", "running"} {
		r, q, wfID, _ := setupTaskRouter(t)
		ctx := context.Background()
		repoID, repoDir := archiveRepo(t, q, wfID)
		task, wtPath := archiveFixtureTask(t, q, wfID, repoID, repoDir, status)

		req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, map[string]bool{"archived": true}))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusConflict {
			t.Fatalf("%s: expected 409, got %d: %s", status, w.Code, w.Body)
		}
		if !strings.Contains(w.Body.String(), "cancel the run before archiving") {
			t.Errorf("%s: unexpected body %s", status, w.Body)
		}
		got, _ := q.GetTask(ctx, task.ID)
		if got.Archived != 0 || got.WorktreePath != wtPath {
			t.Errorf("%s: task must be untouched, archived=%d worktree=%q", status, got.Archived, got.WorktreePath)
		}
		if _, err := os.Stat(wtPath); err != nil {
			t.Errorf("%s: worktree must survive: %v", status, err)
		}
	}
}

func TestTasks_Archive_WaitingHuman_Allowed(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()
	repoID, repoDir := archiveRepo(t, q, wfID)
	task, wtPath := archiveFixtureTask(t, q, wfID, repoID, repoDir, "waiting_human")

	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+task.ID+"/archive", jsonBody(t, map[string]bool{"archived": true}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(ctx, task.ID)
	if got.Archived != 1 || got.WorktreePath != "" {
		t.Errorf("archived=%d worktree=%q, want archived and reclaimed", got.Archived, got.WorktreePath)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree should be reclaimed, stat err=%v", err)
	}
}

func TestTasks_Bulk_Archive_RunLive_PartialFailure(t *testing.T) {
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()
	repoID, repoDir := archiveRepo(t, q, wfID)
	live, liveWt := archiveFixtureTask(t, q, wfID, repoID, repoDir, "running")
	idle, idleWt := archiveFixtureTask(t, q, wfID, repoID, repoDir, "")

	req := httptest.NewRequest(http.MethodPost, "/tasks/bulk", jsonBody(t, map[string]any{"ids": []string{live.ID, idle.ID}, "action": "archive"}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207, got %d: %s", w.Code, w.Body)
	}
	var resp struct {
		Results []struct {
			ID    string `json:"id"`
			Ok    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("results = %+v", resp.Results)
	}
	if resp.Results[0].ID != live.ID || resp.Results[0].Ok || !strings.Contains(resp.Results[0].Error, "cancel the run before archiving") {
		t.Errorf("live task result = %+v", resp.Results[0])
	}
	if !resp.Results[1].Ok {
		t.Errorf("idle task result = %+v", resp.Results[1])
	}
	if _, err := os.Stat(liveWt); err != nil {
		t.Errorf("live worktree must survive: %v", err)
	}
	if _, err := os.Stat(idleWt); !os.IsNotExist(err) {
		t.Errorf("idle worktree should be reclaimed, stat err=%v", err)
	}
	if got, _ := q.GetTask(ctx, idle.ID); got.Archived != 1 {
		t.Error("idle task should be archived")
	}
	if got, _ := q.GetTask(ctx, live.ID); got.Archived != 0 {
		t.Error("live task must not be archived")
	}
}

// A run the agent has ended but the server is still verifying (completed +
// finalizing_since) keeps the task busy: Stop works, Steer and Rerun refuse.
func TestTasks_FinalizingRunIsLive(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	ctx := context.Background()
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "completed")
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID}); err != nil {
		t.Fatal(err)
	}
	c.found[runID] = true
	post := func(path string, body string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	base := "/tasks/" + taskID + "/runs/" + runID
	if code := post(base+"/cancel", ""); code != http.StatusConflict {
		t.Fatalf("cancel without flag = %d, want 409", code)
	}
	if err := q.SetAgentRunFinalizing(ctx, runID); err == nil {
		// guarded on pending/running, so completed runs are not flagged
		if run, _ := q.GetAgentRun(ctx, runID); run.FinalizingSince != nil {
			t.Fatal("completed run must not be flaggable")
		}
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: "running", ID: runID}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetAgentRunFinalizing(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: "completed", ID: runID}); err != nil {
		t.Fatal(err)
	}
	if code := post(base+"/steer", `{"message":"hi"}`); code != http.StatusConflict {
		t.Errorf("steer = %d, want 409", code)
	}
	if code := post("/tasks/"+taskID+"/rerun", ""); code != http.StatusConflict {
		t.Errorf("rerun = %d, want 409", code)
	}
	if code := post(base+"/cancel", ""); code != http.StatusAccepted {
		t.Errorf("cancel = %d, want 202", code)
	}
}

func postStaleJSON(t *testing.T, r http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, jsonBody(t, body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTasks_Approve_StaleExpectedLabel_409(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	w := postStaleJSON(t, r, "/tasks/"+taskID+"/approve", map[string]string{"expected_label": "review-plan"})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "review-plan") || !strings.Contains(w.Body.String(), "review") {
		t.Errorf("message should name both labels: %s", w.Body)
	}
	got, _ := q.GetTask(context.Background(), taskID)
	if got.Label != "review" {
		t.Errorf("task moved to %q", got.Label)
	}
}

func TestTasks_Approve_DoubleApprovePassesOneGate(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	body := map[string]string{"expected_label": "review"}
	if w := postStaleJSON(t, r, "/tasks/"+taskID+"/approve", body); w.Code != http.StatusOK {
		t.Fatalf("first approve: %d %s", w.Code, w.Body)
	}
	if w := postStaleJSON(t, r, "/tasks/"+taskID+"/approve", body); w.Code != http.StatusConflict {
		t.Fatalf("second approve: expected 409, got %d %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(context.Background(), taskID)
	if got.Label != "done" {
		t.Errorf("expected done, got %q", got.Label)
	}
}

func TestTasks_Reject_StaleExpectedLabel_409(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	w := postStaleJSON(t, r, "/tasks/"+taskID+"/reject", map[string]string{"note": "x", "expected_label": "review-plan"})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(context.Background(), taskID)
	if got.Label != "review" {
		t.Errorf("task moved to %q", got.Label)
	}
}

func TestTasks_Reject_ExpectedLabelMatches_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	taskID := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: taskID, Title: "Review me", WorkflowID: wfID, RepoID: repoID, Label: "review",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	w := postStaleJSON(t, r, "/tasks/"+taskID+"/reject", map[string]string{"note": "x", "expected_label": "review"})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body)
	}
	got, _ := q.GetTask(context.Background(), taskID)
	if got.Label != "work" {
		t.Errorf("expected work, got %q", got.Label)
	}
}

// ---------- GET /tasks view=summary and attention=true ----------

func rawListKeys(t *testing.T, r http.Handler, query string) []map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tasks"+query, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /tasks%s: %d %s", query, w.Code, w.Body)
	}
	var out []map[string]any
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTasks_List_SummaryView(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	ctx := context.Background()
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "T", Description: "the body", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertTaskSourcePending(ctx, gen.UpsertTaskSourcePendingParams{
		TaskID: task.ID, Title: "New", Description: "held body", Type: "bug",
	}); err != nil {
		t.Fatal(err)
	}

	// Default is unchanged: both text keys present with stored values.
	def := rawListKeys(t, r, "")
	if len(def) != 1 {
		t.Fatalf("expected 1 task, got %d", len(def))
	}
	if def[0]["description"] != "the body" {
		t.Errorf("default description = %v", def[0]["description"])
	}
	if _, ok := def[0]["agent_notes"]; !ok {
		t.Errorf("default response lost agent_notes")
	}

	sum := rawListKeys(t, r, "?view=summary")
	if len(sum) != 1 {
		t.Fatalf("expected 1 task, got %d", len(sum))
	}
	for _, k := range []string{"description", "agent_notes"} {
		if _, ok := sum[0][k]; ok {
			t.Errorf("summary still has %q", k)
		}
	}
	for _, k := range []string{"id", "title", "label", "side_effects", "source_pending_update"} {
		if _, ok := sum[0][k]; !ok {
			t.Errorf("summary missing %q", k)
		}
	}
	pend, _ := sum[0]["source_pending_update"].(map[string]any)
	if pend["description"] != "held body" {
		t.Errorf("source_pending_update.description = %v", pend["description"])
	}

	for _, bad := range []string{"?view=bogus", "?attention=maybe"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tasks"+bad, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d", bad, w.Code)
		}
	}
}

func TestTasks_List_AttentionFilter(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), noopPub{})
	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	ctx := context.Background()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	h := handlers.NewTasksHandler(q, engine, t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	r := chi.NewRouter()
	r.Get("/tasks", h.List)

	ids := make([]string, 8)
	for i := range ids {
		ids[i] = uuid.NewString()
		if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
			ID: ids[i], Title: "T", Description: "d", WorkflowID: wfID, RepoID: repoID, Label: "work",
		}); err != nil {
			t.Fatal(err)
		}
	}
	effect := func(id, status string) {
		if _, err := db.SQL().ExecContext(ctx,
			`INSERT INTO task_side_effects (id, task_id, kind, status) VALUES (?, ?, 'terminal', ?)`,
			uuid.NewString(), id, status); err != nil {
			t.Fatal(err)
		}
	}
	pending := func(id string, dismissed int) {
		if err := q.UpsertTaskSourcePending(ctx, gen.UpsertTaskSourcePendingParams{
			TaskID: id, Title: "N", Description: "x", Type: "bug",
		}); err != nil {
			t.Fatal(err)
		}
		if dismissed != 0 {
			if _, err := db.SQL().ExecContext(ctx, `UPDATE task_source_pending SET dismissed = 1 WHERE task_id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	effect(ids[0], "failed")
	pending(ids[2], 0)
	effect(ids[4], "failed")
	pending(ids[4], 0) // both
	effect(ids[5], "pending")
	effect(ids[5], "running")
	pending(ids[6], 1) // dismissed
	effect(ids[7], "failed")
	if _, err := db.SQL().ExecContext(ctx, `UPDATE tasks SET archived = 1 WHERE id = ?`, ids[7]); err != nil {
		t.Fatal(err)
	}

	want := map[string]bool{ids[0]: true, ids[2]: true, ids[4]: true}
	// Expected order: the unfiltered newest-first order restricted to wanted.
	all, _ := listTasksPage(t, r, "?limit=500")
	var order []string
	for _, tk := range all {
		if want[tk.ID] {
			order = append(order, tk.ID)
		}
	}
	if len(order) != 3 {
		t.Fatalf("expected 3 flagged tasks, got %d", len(order))
	}

	for _, lim := range []string{"1", "2", "50"} {
		var got []string
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > 10 {
				t.Fatal("pagination did not terminate")
			}
			qs := "?attention=true&limit=" + lim
			if cursor != "" {
				qs += "&after=" + cursor
			}
			page, next := listTasksPage(t, r, qs)
			for _, tk := range page {
				got = append(got, tk.ID)
			}
			if next == "" {
				break
			}
			cursor = next
		}
		if strings.Join(got, ",") != strings.Join(order, ",") {
			t.Errorf("limit=%s: got %v want %v", lim, got, order)
		}
	}

	// Archived: excluded by default, included with archived=all.
	page, _ := listTasksPage(t, r, "?attention=true&archived=all")
	if len(page) != 4 {
		t.Errorf("archived=all: expected 4, got %d", len(page))
	}

	// Combined with summary.
	sum := rawListKeys(t, r, "?attention=true&view=summary")
	if len(sum) != 3 {
		t.Fatalf("summary+attention: expected 3, got %d", len(sum))
	}
	if _, ok := sum[0]["description"]; ok {
		t.Errorf("summary+attention kept description")
	}
	// attention=false is no filter.
	if page, _ := listTasksPage(t, r, "?attention=false&limit=500"); len(page) != 7 {
		t.Errorf("attention=false: expected 7 non-archived, got %d", len(page))
	}
}
