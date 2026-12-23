package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

type taskEventsEnv struct {
	r      http.Handler
	q      *gen.Queries
	pub    *eventPub
	wfID   string
	repoID string
}

func newTaskEventsEnv(t *testing.T) *taskEventsEnv {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wfs, _ := q.ListWorkflows(context.Background())
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	pub := &eventPub{}
	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	h.SetPublisher(pub)
	r := chi.NewRouter()
	r.Post("/tasks", h.Create)
	r.Post("/tasks/bulk", h.Bulk)
	r.Patch("/tasks/{id}", h.Update)
	r.Delete("/tasks/{id}", h.Delete)
	r.Patch("/tasks/{id}/pause", h.SetPaused)
	r.Patch("/tasks/{id}/archive", h.SetArchived)
	r.Patch("/tasks/{id}/always-ask", h.SetAlwaysAsk)
	r.Patch("/tasks/{id}/git-state", h.UpdateGitState)
	r.Patch("/tasks/{id}/notes", h.UpdateNotes)
	r.Post("/tasks/{id}/rerun", h.Rerun)
	return &taskEventsEnv{r: r, q: q, pub: pub, wfID: wfID, repoID: repoID}
}

func (e *taskEventsEnv) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *taskEventsEnv) task(t *testing.T) gen.Task {
	t.Helper()
	return mkTask(t, e.q, e.wfID, e.repoID, "t", "work")
}

// ids returns the id carried by each recorded event of the given type.
func (e *taskEventsEnv) ids(typ string) []string {
	var out []string
	for i, tp := range e.pub.types {
		if tp != typ {
			continue
		}
		switch p := e.pub.payloads[i].(type) {
		case wsevent.TaskUpdated:
			out = append(out, p.ID)
		case wsevent.TaskCreated:
			out = append(out, p.ID)
		case wsevent.TaskDeleted:
			out = append(out, p.ID)
		}
	}
	return out
}

func TestTaskEvents_SingleHandlers(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		path    string // {id} replaced by the seeded task id (or "missing")
		body    string
		code    int
		typ     string // expected event type ("" = none)
		missing bool
	}{
		{"update", "PATCH", "/tasks/{id}", `{"title":"new"}`, 200, wsevent.TypeTaskUpdated, false},
		{"update empty title", "PATCH", "/tasks/{id}", `{"title":""}`, 400, "", false},
		{"update unknown", "PATCH", "/tasks/{id}", `{"title":"x"}`, 404, "", true},
		{"notes replace", "PATCH", "/tasks/{id}/notes", `{"notes":"n"}`, 200, wsevent.TypeTaskUpdated, false},
		{"notes append", "PATCH", "/tasks/{id}/notes", `{"notes":"n","append":true}`, 200, wsevent.TypeTaskUpdated, false},
		{"notes bad body", "PATCH", "/tasks/{id}/notes", `{`, 400, "", false},
		{"delete", "DELETE", "/tasks/{id}", ``, 204, wsevent.TypeTaskDeleted, false},
		{"delete unknown", "DELETE", "/tasks/{id}", ``, 204, "", true},
		{"pause", "PATCH", "/tasks/{id}/pause", `{"paused":true}`, 200, wsevent.TypeTaskUpdated, false},
		{"pause unknown", "PATCH", "/tasks/{id}/pause", `{"paused":true}`, 404, "", true},
		{"archive", "PATCH", "/tasks/{id}/archive", `{"archived":true}`, 200, wsevent.TypeTaskUpdated, false},
		{"archive unknown", "PATCH", "/tasks/{id}/archive", `{"archived":true}`, 404, "", true},
		{"always ask", "PATCH", "/tasks/{id}/always-ask", `{"always_ask":true}`, 200, wsevent.TypeTaskUpdated, false},
		{"git state", "PATCH", "/tasks/{id}/git-state", `{"git_state":"pushed"}`, 200, wsevent.TypeTaskUpdated, false},
		{"git state invalid", "PATCH", "/tasks/{id}/git-state", `{"git_state":"bogus"}`, 400, "", false},
		{"rerun", "POST", "/tasks/{id}/rerun", ``, 204, wsevent.TypeTaskUpdated, false},
		{"rerun unknown", "POST", "/tasks/{id}/rerun", ``, 404, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newTaskEventsEnv(t)
			id := "missing"
			if !c.missing {
				id = e.task(t).ID
			}
			w := e.do(c.method, strings.Replace(c.path, "{id}", id, 1), c.body)
			if w.Code != c.code {
				t.Fatalf("status %d, want %d: %s", w.Code, c.code, w.Body)
			}
			if c.typ == "" {
				if len(e.pub.types) != 0 {
					t.Fatalf("expected no events, got %v", e.pub.types)
				}
				return
			}
			if got := e.ids(c.typ); len(got) != 1 || got[0] != id || len(e.pub.types) != 1 {
				t.Fatalf("want exactly one %s for %s, got %v (all %v)", c.typ, id, got, e.pub.types)
			}
		})
	}
}

func TestTaskEvents_LiveRunRefusalsPublishNothing(t *testing.T) {
	for _, c := range []struct{ name, method, path, body string }{
		{"delete", "DELETE", "/tasks/{id}", ""},
		{"archive", "PATCH", "/tasks/{id}/archive", `{"archived":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTaskEventsEnv(t)
			task := e.task(t)
			runID := uuid.NewString()
			ctx := context.Background()
			if _, err := e.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.q.SetAgentRunStarted(ctx, runID); err != nil {
				t.Fatal(err)
			}
			if err := e.q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: task.ID}); err != nil {
				t.Fatal(err)
			}
			w := e.do(c.method, strings.Replace(c.path, "{id}", task.ID, 1), c.body)
			if w.Code != 409 {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if len(e.pub.types) != 0 {
				t.Fatalf("expected no events, got %v", e.pub.types)
			}
		})
	}
}

func TestTaskEvents_Create(t *testing.T) {
	e := newTaskEventsEnv(t)
	w := e.do("POST", "/tasks", `{"title":"hello","repo_id":"`+e.repoID+`"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.ids(wsevent.TypeTaskCreated); len(got) != 1 || len(e.pub.types) != 1 {
		t.Fatalf("want one task.created, got %v", e.pub.types)
	}
	e2 := newTaskEventsEnv(t)
	if w := e2.do("POST", "/tasks", `{"repo_id":"`+e2.repoID+`"}`); w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(e2.pub.types) != 0 {
		t.Fatalf("expected no events, got %v", e2.pub.types)
	}
}

func TestTaskEvents_BulkOnlyChanged(t *testing.T) {
	for _, c := range []struct{ name, action, setup string }{
		{"pause", "pause", "paused"},
		{"archive", "archive", "archived"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTaskEventsEnv(t)
			fresh, already := e.task(t), e.task(t)
			if c.setup == "paused" {
				if _, err := e.q.SetTaskPaused(context.Background(), gen.SetTaskPausedParams{Paused: 1, ID: already.ID}); err != nil {
					t.Fatal(err)
				}
			} else if _, err := e.q.SetTaskArchived(context.Background(), gen.SetTaskArchivedParams{Archived: 1, ID: already.ID}); err != nil {
				t.Fatal(err)
			}
			w := e.do("POST", "/tasks/bulk", `{"action":"`+c.action+`","ids":["`+fresh.ID+`","`+already.ID+`","missing"]}`)
			if w.Code != 207 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if got := e.ids(wsevent.TypeTaskUpdated); len(got) != 1 || got[0] != fresh.ID || len(e.pub.types) != 1 {
				t.Fatalf("want one task.updated for %s, got %v", fresh.ID, e.pub.types)
			}
		})
	}
}

func TestTaskEvents_FollowUpPublishesCreated(t *testing.T) {
	f := newApproveFixture(t)
	f.approved(t)
	before := len(f.pub.types)
	w := f.do("POST", "/tasks/"+f.taskID+"/design/follow-up", `{"description":"more"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	n := 0
	for _, tp := range f.pub.types[before:] {
		if tp == wsevent.TypeTaskCreated {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one task.created, got %v", f.pub.types[before:])
	}
}
