package handlers_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func (f *approveFixture) patchLabel(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PATCH", "/tasks/"+f.taskID+"/label", strings.NewReader(body))
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *approveFixture) addBackTransition(t *testing.T) {
	t.Helper()
	p := "failure"
	if _, err := f.q.CreateWorkflowTransition(context.Background(), gen.CreateWorkflowTransitionParams{ID: uuid.NewString(), WorkflowID: f.dwfID,
		FromLabel: "review", ToLabel: "draft", TriggerType: "human", Path: &p}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveLabel_DesignGateToApprovedRefused(t *testing.T) {
	f := newApproveFixture(t)
	for _, body := range []string{`{"to_label":"approved"}`, `{"to_label":"approved","force":true}`} {
		w := f.patchLabel(body)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "Approve design") {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		if f.label(t) != "review" || len(f.designTasks(t)) != 0 {
			t.Fatal("changed")
		}
	}
}

func TestMoveLabel_DesignGateToOtherAllowed(t *testing.T) {
	f := newApproveFixture(t)
	f.addBackTransition(t)
	if w := f.patchLabel(`{"to_label":"draft"}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestBulkMove_DesignGateIsPerItemFailure(t *testing.T) {
	f := newApproveFixture(t)
	other := uuid.NewString()
	if _, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{ID: other, Title: "x", WorkflowID: f.dwfID, RepoID: f.repoID, Label: "draft"}); err != nil {
		t.Fatal(err)
	}
	w := f.post("/tasks/bulk", `{"ids":["`+f.taskID+`","`+other+`"],"action":"move","to_label":"review"}`)
	_ = w
	w = f.post("/tasks/bulk", `{"ids":["`+f.taskID+`"],"action":"move","to_label":"approved"}`)
	if w.Code != 207 || !strings.Contains(w.Body.String(), "Approve design") || f.label(t) != "review" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestStrandedDesignRecovery(t *testing.T) {
	f := newApproveFixture(t)
	if _, err := f.sqlDB.Exec(`UPDATE tasks SET label='approved' WHERE id=?`, f.taskID); err != nil {
		t.Fatal(err)
	}
	// Other labels stay locked.
	if w := f.patchLabel(`{"to_label":"draft","force":true}`); w.Code != 409 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := f.patchLabel(`{"to_label":"review"}`); w.Code != 200 || f.label(t) != "review" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := f.approve(`{"revision":1}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if f.label(t) != "approved" || len(f.designTasks(t)) == 0 {
		t.Fatal("not approved properly")
	}
	for _, b := range []string{`{"to_label":"review"}`, `{"to_label":"review","force":true}`} {
		if w := f.patchLabel(b); w.Code != 409 {
			t.Fatalf("%s %d %s", b, w.Code, w.Body)
		}
	}
}
