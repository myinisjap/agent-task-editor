package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func (f *approveFixture) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *approveFixture) approved(t *testing.T) *approveFixture {
	t.Helper()
	if w := f.approve(`{"revision":1}`); w.Code != 201 {
		t.Fatalf("approve %d %s", w.Code, w.Body)
	}
	return f
}

func TestDesignLock_MoveRerunBulk(t *testing.T) {
	f := newApproveFixture(t).approved(t)
	for _, body := range []string{`{"to_label":"draft"}`, `{"to_label":"draft","force":true}`} {
		w := f.do("PATCH", "/tasks/"+f.taskID+"/label", body)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "approved designs can't be reopened") {
			t.Fatalf("move %s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := f.do("POST", "/tasks/"+f.taskID+"/rerun", ``); w.Code != 409 {
		t.Fatalf("rerun %d", w.Code)
	}
	w := f.do("POST", "/tasks/bulk", `{"ids":["`+f.taskID+`"],"action":"move","to_label":"draft"}`)
	if !strings.Contains(w.Body.String(), "approved designs can't be reopened") {
		t.Fatalf("bulk %d %s", w.Code, w.Body)
	}
	if f.label(t) != "approved" {
		t.Fatalf("label %s", f.label(t))
	}
}

func TestDesignLock_NonDesignTerminalStillMovable(t *testing.T) {
	f := newApproveFixture(t)
	ctx := context.Background()
	labels, _ := f.q.ListWorkflowLabels(ctx, f.buildWF)
	var term string
	for _, l := range labels {
		if l.IsTerminal != 0 {
			term = l.Name
		}
	}
	id := uuid.NewString()
	if _, err := f.q.CreateTask(ctx, gen.CreateTaskParams{ID: id, Title: "b", WorkflowID: f.buildWF, RepoID: f.repoID, Label: term}); err != nil {
		t.Fatal(err)
	}
	w := f.do("PATCH", "/tasks/"+id+"/label", `{"to_label":"`+f.buildLbl+`","force":true}`)
	if w.Code == 409 {
		t.Fatalf("build task must not be locked: %s", w.Body)
	}
}

func TestFollowUp(t *testing.T) {
	f := newApproveFixture(t)
	if w := f.do("POST", "/tasks/"+f.taskID+"/design/follow-up", `{}`); w.Code != 409 {
		t.Fatalf("unapproved: %d", w.Code)
	}
	f.approved(t)
	w := f.do("POST", "/tasks/"+f.taskID+"/design/follow-up", `{"description":"more"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var task struct {
		ID, Title, Label string
		WorkflowID       string `json:"workflow_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if task.Title != "Follow-up: design" || task.WorkflowID != f.dwfID {
		t.Fatalf("%+v", task)
	}
	refs, _ := f.q.ListDesignReferences(context.Background(), task.ID)
	if len(refs) != 1 || refs[0].ReferencedTaskID != f.taskID || refs[0].RevisionID != f.rev {
		t.Fatalf("%+v", refs)
	}
	// links both ways
	lw := f.do("GET", "/tasks/"+task.ID+"/design/links", "")
	if lw.Code != 200 || !strings.Contains(lw.Body.String(), `"based_on":[{"task_id":"`+f.taskID) {
		t.Fatalf("links %d %s", lw.Code, lw.Body)
	}
	lw = f.do("GET", "/tasks/"+f.taskID+"/design/links", "")
	if !strings.Contains(lw.Body.String(), `"follow_ups":[{"task_id":"`+task.ID) {
		t.Fatalf("links %s", lw.Body)
	}
	// extra unapproved reference -> 400; the new follow-up is not approved
	w = f.do("POST", "/tasks/"+f.taskID+"/design/follow-up", `{"reference_task_ids":["`+task.ID+`"]}`)
	if w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// duplicates deduped
	w = f.do("POST", "/tasks/"+f.taskID+"/design/follow-up", `{"reference_task_ids":["`+f.taskID+`"]}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestCreateTask_ReferenceDesignTaskIDs(t *testing.T) {
	f := newApproveFixture(t)
	body := func(wf, ref string) string {
		return `{"title":"x","repo_id":"` + f.repoID + `","workflow_id":"` + wf + `","reference_design_task_ids":["` + ref + `"]}`
	}
	if w := f.do("POST", "/tasks", body(f.dwfID, f.taskID)); w.Code != 400 {
		t.Fatalf("unapproved ref: %d %s", w.Code, w.Body)
	}
	f.approved(t)
	w := f.do("POST", "/tasks", body(f.dwfID, f.taskID))
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var task struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if refs, _ := f.q.ListDesignReferences(context.Background(), task.ID); len(refs) != 1 {
		t.Fatalf("%+v", refs)
	}
	if w := f.do("POST", "/tasks", body(f.buildWF, f.taskID)); w.Code != 400 {
		t.Fatalf("build workflow: %d %s", w.Code, w.Body)
	}
}
