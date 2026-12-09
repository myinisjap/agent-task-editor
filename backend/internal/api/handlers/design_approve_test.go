package handlers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

type approveFixture struct {
	r        http.Handler
	q        *gen.Queries
	pub      *eventPub
	dwfID    string // design workflow
	buildWF  string
	buildLbl string
	repoID   string
	taskID   string
	rev      string
	sqlDB    *sql.DB
	h        *handlers.TasksHandler
	sql      *sql.DB
}

type eventPub struct {
	types    []string
	payloads []any
}

func (p *eventPub) Publish(t string, payload any) {
	p.types = append(p.types, t)
	p.payloads = append(p.payloads, payload)
}

func newApproveFixture(t *testing.T) *approveFixture {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()
	wfs, _ := q.ListWorkflows(ctx)
	f := &approveFixture{sqlDB: db.SQL(), q: q, pub: &eventPub{}, buildWF: wfs[0].ID, repoID: uuid.NewString()}
	labels, _ := q.ListWorkflowLabels(ctx, f.buildWF)
	for _, l := range labels {
		if l.IsTerminal == 0 {
			f.buildLbl = l.Name
			break
		}
	}
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: f.repoID, Name: "r", Path: t.TempDir(), RemoteUrl: strp("https://github.com/o/r.git"), WorkflowID: &f.buildWF}); err != nil {
		t.Fatal(err)
	}
	f.dwfID = uuid.NewString()
	if _, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: f.dwfID, Name: "Design X"}); err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"draft", "review", "approved"} {
		l, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{ID: uuid.NewString(), WorkflowID: f.dwfID, Name: n,
			Color: "#000", SortOrder: int64(i), IsTerminal: boolInt64(n == "approved"), AgentIgnore: boolInt64(n == "review")})
		if err != nil {
			t.Fatal(err)
		}
		if n == "review" {
			if err := q.SetWorkflowLabelDesignGate(ctx, gen.SetWorkflowLabelDesignGateParams{DesignGate: 1, ID: l.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := "success"
	for _, tr := range [][2]string{{"draft", "review"}, {"review", "approved"}} {
		trig := "agent"
		var p *string
		if tr[0] == "review" {
			trig, p = "human", &path
		}
		if _, err := q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{ID: uuid.NewString(), WorkflowID: f.dwfID,
			FromLabel: tr[0], ToLabel: tr[1], TriggerType: trig, Path: p}); err != nil {
			t.Fatal(err)
		}
	}
	tl := f.buildLbl
	if _, err := q.UpdateWorkflowDesignSettings(ctx, gen.UpdateWorkflowDesignSettingsParams{Kind: "design",
		DesignTargetWorkflowID: &f.buildWF, DesignTargetLabel: &tl, DesignSavePath: "docs/", ID: f.dwfID}); err != nil {
		t.Fatal(err)
	}
	f.taskID = uuid.NewString()
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: f.taskID, Title: "design", WorkflowID: f.dwfID, RepoID: f.repoID, Label: "review"}); err != nil {
		t.Fatal(err)
	}
	f.rev = addRev(t, q, f.taskID, 1, map[string]string{"spec.md": "# s\n"})
	f.propose(t, f.rev, 1, "T1", `[]`, `["a/**"]`, `[]`)
	f.propose(t, f.rev, 2, "T2", `[1]`, `[]`, `[]`)
	f.propose(t, f.rev, 3, "T3", `[1,2]`, `[]`, `[]`)

	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	h.SetAutonomyDeps(db.SQL(), nil, nil)
	h.SetPublisher(f.pub)
	f.h, f.sql = h, db.SQL()
	r := chi.NewRouter()
	r.Post("/tasks/{id}/design/approve", h.ApproveDesign)
	r.Post("/tasks/{id}/design/save", h.RetryDesignSave)
	r.Get("/tasks/{id}/design", h.GetDesign)
	r.Post("/tasks/{id}/approve", h.Approve)
	r.Get("/tasks/{id}/design/build", h.DesignBuild)
	r.Get("/tasks/{id}", h.Get)
	r.Get("/tasks", h.List)

	r.Post("/tasks", h.Create)
	r.Post("/tasks/bulk", h.Bulk)
	r.Patch("/tasks/{id}/label", h.MoveLabel)
	r.Post("/tasks/{id}/rerun", h.Rerun)
	r.Post("/tasks/{id}/design/follow-up", h.FollowUp)
	r.Get("/tasks/{id}/design/links", h.DesignLinks)
	f.r = r
	return f
}

func boolInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (f *approveFixture) propose(t *testing.T, rev string, ord int64, title, deps, scope, related string) {
	t.Helper()
	if err := f.q.CreateDesignProposedTask(context.Background(), gen.CreateDesignProposedTaskParams{
		ID: uuid.NewString(), RevisionID: rev, Ordinal: ord, Title: title, Type: "feature", Phase: "p",
		RelatedRepoIds: related, DependsOn: deps, FileScope: scope, ArtifactRefs: `[]`}); err != nil {
		t.Fatal(err)
	}
}

func (f *approveFixture) post(path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *approveFixture) approve(body string) *httptest.ResponseRecorder {
	return f.post("/tasks/"+f.taskID+"/design/approve", body)
}

func (f *approveFixture) designTasks(t *testing.T) []gen.Task {
	t.Helper()
	ts, err := f.q.ListTasksByDesignTask(context.Background(), &f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func (f *approveFixture) label(t *testing.T) string {
	task, err := f.q.GetTask(context.Background(), f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	return task.Label
}

func TestApproveDesign_Happy(t *testing.T) {
	f := newApproveFixture(t)
	w := f.approve(`{"revision":1,"note":"lgtm"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var ap struct {
		ID             string   `json:"id"`
		CreatedTaskIDs []string `json:"created_task_ids"`
		TargetLabel    string   `json:"target_label"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ap)
	if len(ap.CreatedTaskIDs) != 3 || ap.TargetLabel != f.buildLbl {
		t.Fatalf("%+v", ap)
	}
	ctx := context.Background()
	for i, id := range ap.CreatedTaskIDs {
		task, err := f.q.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Label != f.buildLbl || task.WorkflowID != f.buildWF || task.Title != []string{"T1", "T2", "T3"}[i] ||
			task.DesignTaskID == nil || *task.DesignTaskID != f.taskID || *task.DesignRevisionID != f.rev {
			t.Fatalf("task %d: %+v", i, task)
		}
	}
	if fo, err := f.q.GetTaskFanout(ctx, ap.CreatedTaskIDs[0]); err != nil || fo.FileScope != "a/**" {
		t.Fatalf("scope %+v %v", fo, err)
	}
	// edges: T2 <- T1, T3 <- T1,T2
	if b, _ := f.q.ListTaskBlockers(ctx, ap.CreatedTaskIDs[1]); len(b) != 1 || b[0].TaskID != ap.CreatedTaskIDs[0] {
		t.Fatalf("T2 blockers %+v", b)
	}
	if b, _ := f.q.ListTaskBlockers(ctx, ap.CreatedTaskIDs[2]); len(b) != 2 {
		t.Fatalf("T3 blockers %+v", b)
	}
	if f.label(t) != "approved" {
		t.Fatalf("label %s", f.label(t))
	}
	hist, _ := f.q.ListTaskLabelHistory(ctx, f.taskID)
	if len(hist) != 1 || hist[0].Trigger != "human" || hist[0].Note == nil || *hist[0].Note != "lgtm" {
		t.Fatalf("history %+v", hist)
	}
	found := false
	for i, ty := range f.pub.types {
		if ty == "task.design_approved" {
			found = true
			p := f.pub.payloads[i]
			b, _ := json.Marshal(p)
			if !strings.Contains(string(b), ap.CreatedTaskIDs[2]) || !strings.Contains(string(b), ap.ID) {
				t.Fatalf("payload %s", b)
			}
		}
	}
	if !found {
		t.Fatalf("events %v", f.pub.types)
	}
}

func TestApproveDesign_IdempotentAndStale(t *testing.T) {
	f := newApproveFixture(t)
	w1 := f.approve(`{"revision":1}`)
	w2 := f.approve(`{"revision":1}`)
	if w1.Code != 201 || w2.Code != 200 {
		t.Fatalf("%d %d", w1.Code, w2.Code)
	}
	var a, b struct{ ID string }
	_ = json.Unmarshal(w1.Body.Bytes(), &a)
	_ = json.Unmarshal(w2.Body.Bytes(), &b)
	if a.ID != b.ID || len(f.designTasks(t)) != 3 {
		t.Fatalf("ids %s %s tasks %d", a.ID, b.ID, len(f.designTasks(t)))
	}
}

func TestApproveDesign_409s(t *testing.T) {
	f := newApproveFixture(t)
	addRev(t, f.q, f.taskID, 2, map[string]string{"spec.md": "# 2\n"})
	if w := f.approve(`{"revision":1}`); w.Code != 409 || !strings.Contains(w.Body.String(), "not the latest") {
		t.Fatalf("stale: %d %s", w.Code, w.Body)
	}
	if _, err := f.q.UpdateTaskLabel(context.Background(), gen.UpdateTaskLabelParams{Label: "draft", ID: f.taskID}); err != nil {
		t.Fatal(err)
	}
	if w := f.approve(`{"revision":2}`); w.Code != 409 || !strings.Contains(w.Body.String(), "not on the design gate") {
		t.Fatalf("gate: %d %s", w.Code, w.Body)
	}
	if len(f.designTasks(t)) != 0 {
		t.Fatal("tasks created")
	}
}

func TestApproveDesign_ExcludeRules(t *testing.T) {
	f := newApproveFixture(t)
	w := f.approve(`{"revision":1,"tasks":[{"ordinal":1,"include":false}]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "T2 depends on T1, which is excluded") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(f.designTasks(t)) != 0 || f.label(t) != "review" {
		t.Fatal("not rolled back / mutated")
	}
	w = f.approve(`{"revision":1,"tasks":[{"ordinal":1,"include":false},{"ordinal":2,"depends_on":[]},{"ordinal":3,"depends_on":[2]}]}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ts := f.designTasks(t)
	if len(ts) != 2 {
		t.Fatalf("%d tasks", len(ts))
	}
	for _, task := range ts {
		if task.Title == "T2" {
			if b, _ := f.q.ListTaskBlockers(context.Background(), task.ID); len(b) != 0 {
				t.Fatalf("T2 blockers %+v", b)
			}
		}
	}
}

func TestApproveDesign_BadRequests(t *testing.T) {
	f := newApproveFixture(t)
	cases := map[string]string{
		"cycle":         `{"revision":1,"tasks":[{"ordinal":1,"depends_on":[3]}]}`,
		"unknown ord":   `{"revision":1,"tasks":[{"ordinal":9}]}`,
		"save first":    `{"revision":1,"save":{"enabled":true,"mode":"first_task"}}`,
		"save bad mode": `{"revision":1,"save":{"enabled":true,"mode":"zzz"}}`,
		"save bad path": `{"revision":1,"save":{"enabled":true,"path":"../x"}}`,
		"foreign repo":  `{"revision":1,"tasks":[{"ordinal":1,"repo_id":"nope"}]}`,
		"design tgt":    `{"revision":1,"target_workflow_id":"` + f.dwfID + `","target_label":"draft"}`,
		"terminal tgt":  `{"revision":1,"target_label":"` + terminalLabel(t, f) + `"}`,
		"bad label":     `{"revision":1,"target_label":"zzz"}`,
		"no revision":   `{}`,
		"bad json":      `{`,
	}
	for name, body := range cases {
		if w := f.approve(body); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(f.designTasks(t)) != 0 || f.label(t) != "review" {
		t.Fatal("mutated on failure")
	}
	if w := f.approve(`{"revision":7}`); w.Code != 404 {
		t.Fatalf("unknown revision: %d", w.Code)
	}
	if w := f.post("/tasks/nope/design/approve", `{"revision":1}`); w.Code != 404 {
		t.Fatalf("unknown task: %d", w.Code)
	}
}

func terminalLabel(t *testing.T, f *approveFixture) string {
	ls, _ := f.q.ListWorkflowLabels(context.Background(), f.buildWF)
	for _, l := range ls {
		if l.IsTerminal != 0 {
			return l.Name
		}
	}
	t.Fatal("no terminal label")
	return ""
}

func TestApproveDesign_NonDesignWorkflow(t *testing.T) {
	f := newApproveFixture(t)
	id := uuid.NewString()
	if _, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{ID: id, Title: "b", WorkflowID: f.buildWF, RepoID: f.repoID, Label: f.buildLbl}); err != nil {
		t.Fatal(err)
	}
	if w := f.post("/tasks/"+id+"/design/approve", `{"revision":1}`); w.Code != 400 || !strings.Contains(w.Body.String(), "not in a design workflow") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestApproveDesign_RelatedReposAndDocsOnly(t *testing.T) {
	f := newApproveFixture(t)
	ctx := context.Background()
	other := uuid.NewString()
	if _, err := f.q.CreateRepo(ctx, gen.CreateRepoParams{ID: other, Name: "o", Path: t.TempDir(), WorkflowID: &f.buildWF}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.AddTaskRelatedRepo(ctx, gen.AddTaskRelatedRepoParams{TaskID: f.taskID, RepoID: other}); err != nil {
		t.Fatal(err)
	}
	rev2 := addRev(t, f.q, f.taskID, 2, map[string]string{"spec.md": "# 2\n"})
	f.propose(t, rev2, 1, "multi", `[]`, `[]`, `["`+other+`"]`)
	w := f.approve(`{"revision":2}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ts := f.designTasks(t)
	if len(ts) != 1 {
		t.Fatalf("%d", len(ts))
	}
	if rr, _ := f.q.ListTaskRelatedRepos(ctx, ts[0].ID); len(rr) != 1 || rr[0] != other {
		t.Fatalf("related %v", rr)
	}
}

func TestApproveDesign_DocsOnly(t *testing.T) {
	f := newApproveFixture(t)
	addRev(t, f.q, f.taskID, 2, map[string]string{"spec.md": "# 2\n"})

	w := f.approve(`{"revision":2}`)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"created_task_ids":[]`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if f.label(t) != "approved" {
		t.Fatal(f.label(t))
	}
}

func TestApprove_DesignGateRejected(t *testing.T) {
	f := newApproveFixture(t)
	w := f.post("/tasks/"+f.taskID+"/approve", `{}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "/design/approve") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if f.label(t) != "review" {
		t.Fatal("moved")
	}
}
