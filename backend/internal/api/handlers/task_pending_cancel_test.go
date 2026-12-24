package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestTasks_CancelRun_PendingRun(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "pending")
	c.found[runID] = true

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil))
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for a pending run, got %d (%s)", w.Code, w.Body.String())
	}
	if len(c.called) != 1 || c.called[0] != runID {
		t.Errorf("Cancel calls = %v, want [%s]", c.called, runID)
	}
}

func TestTasks_CancelRun_PendingRunNotInPool(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "pending")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for a stale pending run, got %d", w.Code)
	}
}

func TestTasks_CancelRun_CompletedStill409(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "completed")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tasks/"+taskID+"/runs/"+runID+"/cancel", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "not pending or running") {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

// Pausing a task whose run is still pending asks the pool to stop that run.
func TestTasks_SetPaused_CancelsUnstartedRun(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "pending")
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/pause", strings.NewReader(`{"paused":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if len(c.notStarted) != 1 || c.notStarted[0] != runID {
		t.Errorf("CancelIfNotStarted calls = %v, want [%s]", c.notStarted, runID)
	}
	task, _ := q.GetTask(context.Background(), taskID)
	if task.Paused != 1 {
		t.Error("task should be paused")
	}
}

func TestTasks_SetPaused_Resume_DoesNotCancel(t *testing.T) {
	c := &fakeCanceller{found: map[string]bool{}}
	r, q, wfID, repoID := setupCancelRouter(t, c)
	taskID, runID := seedRunningRun(t, q, wfID, repoID, "pending")
	_ = q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID})
	req := httptest.NewRequest(http.MethodPatch, "/tasks/"+taskID+"/pause", strings.NewReader(`{"paused":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), req)
	if len(c.notStarted) != 0 {
		t.Errorf("unexpected CancelIfNotStarted: %v", c.notStarted)
	}
}
