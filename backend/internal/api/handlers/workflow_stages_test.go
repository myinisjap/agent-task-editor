package handlers_test

import (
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
)

type stageEnv struct {
	r    http.Handler
	q    *gen.Queries
	db   *sql.DB
	wfID string
	repo string
}

const stageFlowYAML = `name: Flow
description: original
labels:
  - {name: backlog, color: "#6B7280", sort_order: 0, agent_ignore: true}
  - {name: ship, color: "#3B82F6", sort_order: 1}
  - {name: review, color: "#EC4899", sort_order: 2, agent_ignore: true}
  - {name: done, color: "#10B981", sort_order: 3, is_terminal: true}
transitions:
  - {from: backlog, to: ship, trigger: human}
  - {from: ship, to: review, trigger: agent, path: success}
  - {from: review, to: done, trigger: human, path: success}
`

// stageFlowWith renames the ship stage to build, using the given label line.
func stageFlowWith(shipLine string) string {
	y := strings.Replace(stageFlowYAML, `  - {name: ship, color: "#3B82F6", sort_order: 1}`, shipLine, 1)
	y = strings.ReplaceAll(y, "{from: ship,", "{from: build,")
	return strings.ReplaceAll(y, "to: ship,", "to: build,")
}

func setupStageEnv(t *testing.T) *stageEnv {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewWorkflowsHandler(q, db.SQL())
	r := chi.NewRouter()
	r.Get("/workflows/{id}", h.Get)
	r.Put("/workflows/{id}", h.Update)
	r.Get("/workflows/{id}/export.yaml", h.ExportWorkflowYAML)
	r.Put("/workflows/{id}/yaml", h.UpdateWorkflowYAML)
	r.Post("/workflows/import", h.ImportWorkflowYAML)
	e := &stageEnv{r: r, q: q, db: db.SQL()}
	w := doYAML(r, http.MethodPost, "/workflows/import", stageFlowYAML)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	var wf struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &wf)
	e.wfID = wf.ID
	e.repo = uuid.NewString()
	if _, err := q.CreateRepo(t.Context(), gen.CreateRepoParams{ID: e.repo, Name: "repo1", Path: t.TempDir(), WorkflowID: &e.wfID}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *stageEnv) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (e *stageEnv) task(t *testing.T, wfID, label, title string, archived int) string {
	t.Helper()
	id := uuid.NewString()
	e.exec(t, `INSERT INTO tasks (id, title, repo_id, workflow_id, label, archived) VALUES (?,?,?,?,?,?)`, id, title, e.repo, wfID, label, archived)
	return id
}

func (e *stageEnv) agent(t *testing.T, name, labels string, enabled int) string {
	t.Helper()
	pc := uuid.NewString()
	e.exec(t, `INSERT INTO provider_configs (id, name, provider, model, env) VALUES (?,?,?,?,?)`, pc, name+"-pc", "claude", "m", "{}")
	id := uuid.NewString()
	e.exec(t, `INSERT INTO agent_configs (id, name, provider_config_id, labels, enabled) VALUES (?,?,?,?,?)`, id, name, pc, labels, enabled)
	return id
}

func (e *stageEnv) labelOf(t *testing.T, taskID string) string {
	t.Helper()
	var l string
	if err := e.db.QueryRow(`SELECT label FROM tasks WHERE id = ?`, taskID).Scan(&l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *stageEnv) agentLabels(t *testing.T, id string) string {
	t.Helper()
	var l string
	if err := e.db.QueryRow(`SELECT labels FROM agent_configs WHERE id = ?`, id).Scan(&l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *stageEnv) putYAML(body, query string) *httptest.ResponseRecorder {
	return doYAML(e.r, http.MethodPut, "/workflows/"+e.wfID+"/yaml"+query, body)
}

const renamedShip = `  - {name: build, renamed_from: ship, color: "#3B82F6", sort_order: 1}`

func TestStageRename_YAML_MovesEverything(t *testing.T) {
	e := setupStageEnv(t)
	live := e.task(t, e.wfID, "ship", "live task", 0)
	arch := e.task(t, e.wfID, "ship", "archived task", 1)
	other := e.task(t, e.wfID, "review", "stays", 0)
	ag := e.agent(t, "worker", `["ship"]`, 1)
	rule := uuid.NewString()
	wf := e.wfID
	lbl := "ship"
	if _, err := e.q.CreateAskRule(t.Context(), gen.CreateAskRuleParams{ID: rule, WorkflowID: wf, Label: &lbl, PathGlobs: "[]"}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE repos SET pr_review_target_label = 'ship', issue_sync_gone_label = 'ship' WHERE id = ?`, e.repo)
	tpl := uuid.NewString()
	e.exec(t, `INSERT INTO task_templates (id, name, title, description, type, workflow_id) VALUES (?, 't', 't', '', 'feature', ?)`, tpl, e.wfID)
	sched := uuid.NewString()
	e.exec(t, `INSERT INTO task_schedules (id, template_id, repo_id, cron_expr, target_label) VALUES (?,?,?,?,?)`, sched, tpl, e.repo, "0 * * * *", "ship")

	w := e.putYAML(stageFlowWith(renamedShip), "")
	if w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	for _, id := range []string{live, arch} {
		if got := e.labelOf(t, id); got != "build" {
			t.Errorf("task label = %q, want build", got)
		}
	}
	if got := e.labelOf(t, other); got != "review" {
		t.Errorf("unrelated task moved: %q", got)
	}
	if got := e.agentLabels(t, ag); got != `["build"]` {
		t.Errorf("agent labels = %s", got)
	}
	rules, _ := e.q.ListAskRules(t.Context(), gen.ListAskRulesParams{Column1: wf, Column2: "build", Column3: ""})
	if len(rules) != 1 {
		t.Errorf("ask rule did not follow the rename: %d", len(rules))
	}
	var pr, gone, st string
	_ = e.db.QueryRow(`SELECT pr_review_target_label, issue_sync_gone_label FROM repos WHERE id = ?`, e.repo).Scan(&pr, &gone)
	// pr_review resolves to the "PR review" workflow (not seeded here), so it is not this workflow's.
	if gone != "build" {
		t.Errorf("gone label = %q", gone)
	}
	_ = pr
	_ = e.db.QueryRow(`SELECT target_label FROM task_schedules WHERE id = ?`, sched).Scan(&st)
	if st != "build" {
		t.Errorf("schedule target = %q", st)
	}
}

func TestStageRename_JSON(t *testing.T) {
	e := setupStageEnv(t)
	id := e.task(t, e.wfID, "ship", "t", 0)
	body := `{"name":"Flow","labels":[
	 {"name":"backlog","color":"#6B7280","sort_order":0,"agent_ignore":true},
	 {"name":"build","renamed_from":"ship","color":"#3B82F6","sort_order":1},
	 {"name":"review","color":"#EC4899","sort_order":2,"agent_ignore":true},
	 {"name":"done","color":"#10B981","sort_order":3,"is_terminal":true}],
	 "transitions":[{"from_label":"backlog","to_label":"build","trigger_type":"human"},
	 {"from_label":"build","to_label":"review","trigger_type":"agent","path":"success"},
	 {"from_label":"review","to_label":"done","trigger_type":"human","path":"success"}]}`
	req := httptest.NewRequest(http.MethodPut, "/workflows/"+e.wfID, strings.NewReader(body))
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.labelOf(t, id); got != "build" {
		t.Errorf("label = %q", got)
	}
}

func TestStageRename_SharedAgentLabel(t *testing.T) {
	e := setupStageEnv(t)
	// "ship" exists in the default workflow? ensure another workflow has the name.
	other := uuid.NewString()
	e.exec(t, `INSERT INTO workflows (id, name) VALUES (?, 'Other')`, other)
	e.exec(t, `INSERT INTO workflow_labels (id, workflow_id, name, color, sort_order) VALUES (?,?,?,?,?)`, uuid.NewString(), other, "ship", "#000000", 0)
	ag := e.agent(t, "shared", `["ship"]`, 1)
	if w := e.putYAML(stageFlowWith(renamedShip), ""); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.agentLabels(t, ag); got != `["ship","build"]` {
		t.Errorf("shared agent labels = %s", got)
	}
}

func TestStageRename_AgentLabelConflict(t *testing.T) {
	e := setupStageEnv(t)
	a1 := e.agent(t, "a1", `["ship"]`, 1)
	a2 := e.agent(t, "a2", `["build"]`, 1)
	e.task(t, e.wfID, "ship", "t", 0)
	w := e.putYAML(strings.Replace(stageFlowWith(renamedShip), "description: original", "description: changed", 1), "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "agent_label_conflict") {
		t.Fatalf("want 409 agent_label_conflict, got %d %s", w.Code, w.Body)
	}
	if e.agentLabels(t, a1) != `["ship"]` || e.agentLabels(t, a2) != `["build"]` {
		t.Error("agent labels changed on a refused save")
	}
	wf, _ := e.q.GetWorkflow(t.Context(), e.wfID)
	if wf.Description != "original" {
		t.Errorf("description changed on a refused save: %q", wf.Description)
	}
}

func TestStageRemove_WithTasksRefused(t *testing.T) {
	e := setupStageEnv(t)
	e.task(t, e.wfID, "ship", "alpha", 0)
	e.task(t, e.wfID, "ship", "beta", 1)
	noWork := `name: Flow2
labels:
  - {name: backlog, color: "#6B7280", sort_order: 0, agent_ignore: true}
  - {name: review, color: "#EC4899", sort_order: 2, agent_ignore: true}
  - {name: done, color: "#10B981", sort_order: 3, is_terminal: true}
transitions:
  - {from: backlog, to: review, trigger: human}
  - {from: review, to: done, trigger: human, path: success}
`
	w := e.putYAML(noWork, "?confirm_remove=true")
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body)
	}
	var body struct {
		Code   string
		Error  string
		Stages []struct {
			Stage         string
			Tasks         int64
			ArchivedTasks int64 `json:"archived_tasks"`
		}
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.Code != "stage_has_tasks" || len(body.Stages) != 1 || body.Stages[0].Tasks != 1 || body.Stages[0].ArchivedTasks != 1 {
		t.Errorf("bad body: %s", w.Body)
	}
	if !strings.Contains(body.Error, "alpha") || !strings.Contains(body.Error, "renamed_from") {
		t.Errorf("message lacks titles/hint: %s", body.Error)
	}
	wf, _ := e.q.GetWorkflow(t.Context(), e.wfID)
	if wf.Name != "Flow" {
		t.Errorf("name changed on refused save: %q", wf.Name)
	}
}

func TestStageRemove_ArchivedOnlyRefused(t *testing.T) {
	e := setupStageEnv(t)
	e.task(t, e.wfID, "ship", "old", 1)
	w := e.putYAML(removeWorkYAML, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "stage_has_tasks") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

const removeWorkYAML = `name: Flow
labels:
  - {name: backlog, color: "#6B7280", sort_order: 0, agent_ignore: true}
  - {name: review, color: "#EC4899", sort_order: 2, agent_ignore: true}
  - {name: done, color: "#10B981", sort_order: 3, is_terminal: true}
transitions:
  - {from: backlog, to: review, trigger: human}
  - {from: review, to: done, trigger: human, path: success}
`

func TestStageRemove_ReferencesNeedConfirm(t *testing.T) {
	e := setupStageEnv(t)
	ag := e.agent(t, "worker", `["ship"]`, 1)
	w := e.putYAML(removeWorkYAML, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "stage_has_references") || !strings.Contains(w.Body.String(), "worker") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	w = e.putYAML(removeWorkYAML, "?confirm_remove=true")
	if w.Code != http.StatusOK {
		t.Fatalf("confirmed: %d %s", w.Code, w.Body)
	}
	if e.agentLabels(t, ag) != `["ship"]` {
		t.Error("confirmed removal should leave agent labels alone")
	}
}

func TestStageRename_LiveRunRefused(t *testing.T) {
	e := setupStageEnv(t)
	id := e.task(t, e.wfID, "ship", "running one", 0)
	ag := e.agent(t, "worker", `["ship"]`, 1)
	run := uuid.NewString()
	e.exec(t, `INSERT INTO agent_runs (id, task_id, agent_config_id, status) VALUES (?,?,?, 'running')`, run, id, ag)
	e.exec(t, `UPDATE tasks SET active_agent_run_id = ? WHERE id = ?`, run, id)
	w := e.putYAML(stageFlowWith(renamedShip), "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "stage_has_live_run") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if e.labelOf(t, id) != "ship" {
		t.Error("task moved under a live run")
	}
}

func TestStageRename_InvalidRenamedFrom(t *testing.T) {
	e := setupStageEnv(t)
	cases := map[string]string{
		"unknown": `  - {name: build, renamed_from: nope, color: "#3B82F6", sort_order: 1}`,
		"still present": `  - {name: build, renamed_from: backlog, color: "#3B82F6", sort_order: 1}
  - {name: ship, color: "#3B82F6", sort_order: 5}`,
	}
	for name, line := range cases {
		y := strings.Replace(stageFlowYAML, `  - {name: ship, color: "#3B82F6", sort_order: 1}`, line, 1)
		if w := e.putYAML(y, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body)
		}
	}
	dup := strings.Replace(stageFlowYAML, `  - {name: ship, color: "#3B82F6", sort_order: 1}`,
		`  - {name: build, renamed_from: ship, color: "#3B82F6", sort_order: 1}
  - {name: build2, renamed_from: ship, color: "#3B82F6", sort_order: 4}`, 1)
	if w := e.putYAML(dup, ""); w.Code != http.StatusBadRequest {
		t.Errorf("duplicate: got %d %s", w.Code, w.Body)
	}
}

func TestStageRename_ImportRejectsRenamedFrom(t *testing.T) {
	e := setupStageEnv(t)
	y := strings.Replace(stageFlowWith(renamedShip), "name: Flow", "name: Fresh", 1)
	if w := doYAML(e.r, http.MethodPost, "/workflows/import", y); w.Code != http.StatusBadRequest {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

func TestStageRename_ExportHasNoRenamedFrom(t *testing.T) {
	e := setupStageEnv(t)
	if w := e.putYAML(stageFlowWith(renamedShip), ""); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	w := doYAML(e.r, http.MethodGet, "/workflows/"+e.wfID+"/export.yaml", "")
	if strings.Contains(w.Body.String(), "renamed_from") {
		t.Errorf("export leaks renamed_from:\n%s", w.Body)
	}
}

func TestStageRename_DesignTargetFollows(t *testing.T) {
	e := setupStageEnv(t)
	design := uuid.NewString()
	e.exec(t, `INSERT INTO workflows (id, name, kind, design_target_workflow_id, design_target_label) VALUES (?, 'Des', 'design', ?, 'ship')`, design, e.wfID)
	if w := e.putYAML(stageFlowWith(renamedShip), ""); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	var l string
	_ = e.db.QueryRow(`SELECT design_target_label FROM workflows WHERE id = ?`, design).Scan(&l)
	if l != "build" {
		t.Errorf("design target label = %q", l)
	}
}
