package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type buildResp struct {
	Total int `json:"total"`
	Done  int `json:"done"`
	Tasks []struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		Done         bool   `json:"done"`
		Archived     bool   `json:"archived"`
		VerifyStatus string `json:"verify_status"`
		BlockedBy    []struct {
			TaskID string `json:"task_id"`
			Title  string `json:"title"`
		} `json:"blocked_by"`
	} `json:"tasks"`
	Docs struct {
		Enabled bool   `json:"enabled"`
		Status  string `json:"status"`
	} `json:"docs"`
}

func (f *approveFixture) build(t *testing.T) buildResp {
	t.Helper()
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/"+f.taskID+"/design/build", nil))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var b buildResp
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDesignBuild_NotApproved(t *testing.T) {
	f := newApproveFixture(t)
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/"+f.taskID+"/design/build", nil))
	if w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
	w = httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/nope/design/build", nil))
	if w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
}

func TestDesignBuild_ProgressBlockersVerify(t *testing.T) {
	f := newApproveFixture(t)
	if w := f.approve(`{"revision":1}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ctx := context.Background()
	b := f.build(t)
	if b.Total != 3 || b.Done != 0 || b.Tasks[0].Title != "T1" || b.Tasks[2].Title != "T3" {
		t.Fatalf("%+v", b)
	}
	if len(b.Tasks[0].BlockedBy) != 0 || len(b.Tasks[1].BlockedBy) != 1 || len(b.Tasks[2].BlockedBy) != 2 {
		t.Fatalf("blockers %+v", b.Tasks)
	}
	if b.Docs.Enabled {
		t.Fatalf("docs %+v", b.Docs)
	}
	// Move T1 to its terminal label: it is done and stops blocking.
	labels, _ := f.q.ListWorkflowLabels(ctx, f.buildWF)
	term := ""
	for _, l := range labels {
		if l.IsTerminal != 0 {
			term = l.Name
		}
	}
	t1, t2 := b.Tasks[0].ID, b.Tasks[1].ID
	if _, err := f.sqlDB.ExecContext(ctx, "UPDATE tasks SET label = ? WHERE id = ?", term, t1); err != nil {
		t.Fatal(err)
	}
	b = f.build(t)
	if b.Done != 1 || !b.Tasks[0].Done || len(b.Tasks[1].BlockedBy) != 0 || len(b.Tasks[2].BlockedBy) != 1 {
		t.Fatalf("%+v", b)
	}
	// Archiving counts as done.
	if _, err := f.sqlDB.ExecContext(ctx, "UPDATE tasks SET archived = 1 WHERE id = ?", t2); err != nil {
		t.Fatal(err)
	}
	if b = f.build(t); b.Done != 2 || !b.Tasks[1].Archived {
		t.Fatalf("%+v", b)
	}
	// Verify status.
	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: t1}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.UpsertRunVerification(ctx, gen.UpsertRunVerificationParams{RunID: runID, TaskID: t1, Command: "x", Status: "pass"}); err != nil {
		t.Fatal(err)
	}
	if b = f.build(t); b.Tasks[0].VerifyStatus != "pass" || b.Tasks[1].VerifyStatus != "" {
		t.Fatalf("%+v", b.Tasks)
	}
}

func TestTaskResponse_DesignTitle(t *testing.T) {
	f := newApproveFixture(t)
	if w := f.approve(`{"revision":1}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	id := f.build(t).Tasks[0].ID
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/"+id, nil))
	var one struct {
		DesignTitle string `json:"design_title"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &one)
	if one.DesignTitle != "design" {
		t.Fatalf("get: %s", w.Body)
	}
	w = httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("GET", "/tasks", nil))
	var list []struct {
		ID          string `json:"id"`
		DesignTitle string `json:"design_title"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	found := false
	for _, x := range list {
		if x.ID == id {
			found = x.DesignTitle == "design"
		}
	}
	if !found {
		t.Fatalf("list: %s", w.Body)
	}
}
