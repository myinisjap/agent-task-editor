package handlers_test

import (
	"context"
	"errors"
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

// A workflow with every shape the hand-written client parser used to refuse:
// an Ask on flags gate (nested autonomy list), an Auto gate, a multi-line
// verify command (block scalar), and comments.
const roundTripDoc = `# my workflow
name: round-trip # trailing comment
labels:
  - name: not_ready
    color: '#111111'
    sort_order: 0
    agent_ignore: true
  - name: build
    color: '#222222'
    sort_order: 1
    verify_mode: custom
    verify_command: |
      make lint
      make test
  - name: flags-gate
    color: '#333333'
    sort_order: 2
    autonomy:
      mode: on_flags
      ask_on:
        - migration
        - dependencies
  - name: auto-gate
    color: '#444444'
    sort_order: 3
    autonomy:
      mode: auto
  - name: done
    color: '#555555'
    sort_order: 4
    is_terminal: true
transitions:
  - from: not_ready
    to: build
    trigger: human
  - from: build
    to: flags-gate
    trigger: agent
    path: success
  - from: flags-gate
    to: auto-gate
    trigger: human
    path: success
  - from: flags-gate
    to: build
    trigger: human
    path: failure
  - from: auto-gate
    to: done
    trigger: human
    path: success
`

func putYAML(t *testing.T, r http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/yaml")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func importYAML(t *testing.T, r http.Handler, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/workflows/import", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/yaml")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	return w.Code, created.ID
}

func exportYAML(t *testing.T, r http.Handler, id string) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workflows/"+id+"/export.yaml", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// Anything the server exports must save again unchanged, and a document with
// comments must save and then export stably.
func TestWorkflows_YAML_ExportSaveRoundTrip(t *testing.T) {
	r, _ := setupWorkflowRouter(t)
	_, id := importYAML(t, r, roundTripDoc)

	first := exportYAML(t, r, id)
	for _, want := range []string{"mode: on_flags", "- migration", "- dependencies", "mode: auto", "verify_command: |", "make lint"} {
		if !strings.Contains(first, want) {
			t.Fatalf("export missing %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "# my workflow") {
		t.Fatalf("comments are not kept by export:\n%s", first)
	}

	if w := putYAML(t, r, "/workflows/"+id+"/yaml", first); w.Code != http.StatusOK {
		t.Fatalf("saving the export: %d %s", w.Code, w.Body)
	}
	if second := exportYAML(t, r, id); second != first {
		t.Fatalf("export changed after saving it:\n--- first\n%s\n--- second\n%s", first, second)
	}

	// The commented original saves too; comments are dropped, later exports stay stable.
	if w := putYAML(t, r, "/workflows/"+id+"/yaml", roundTripDoc); w.Code != http.StatusOK {
		t.Fatalf("saving the commented document: %d %s", w.Code, w.Body)
	}
	if third := exportYAML(t, r, id); third != first {
		t.Fatalf("export differs after saving the commented document:\n%s", third)
	}
}

func TestWorkflows_YAML_RefusesNoLabels(t *testing.T) {
	r, _ := setupWorkflowRouter(t)
	_, id := importYAML(t, r, roundTripDoc)
	before := exportYAML(t, r, id)

	for _, body := range []string{"name: round-trip\n", "name: round-trip\nlabels: []\ntransitions: []\n"} {
		w := putYAML(t, r, "/workflows/"+id+"/yaml", body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "at least one label") {
			t.Fatalf("update: expected 400 naming labels, got %d %s", w.Code, w.Body)
		}
		req := httptest.NewRequest(http.MethodPost, "/workflows/import", strings.NewReader(strings.Replace(body, "round-trip", "other", 1)))
		req.Header.Set("Content-Type", "application/yaml")
		iw := httptest.NewRecorder()
		r.ServeHTTP(iw, req)
		if iw.Code != http.StatusBadRequest || !strings.Contains(iw.Body.String(), "at least one label") {
			t.Fatalf("import: expected 400 naming labels, got %d %s", iw.Code, iw.Body)
		}
	}
	if after := exportYAML(t, r, id); after != before {
		t.Fatalf("a refused update changed the workflow:\n%s", after)
	}
}

func TestWorkflows_JSONUpdate_RefusesNoLabels(t *testing.T) {
	r, _ := setupWorkflowRouter(t)
	_, id := importYAML(t, r, roundTripDoc)
	for _, body := range []string{`{"name":"round-trip"}`, `{"name":"round-trip","labels":[]}`} {
		req := httptest.NewRequest(http.MethodPut, "/workflows/"+id, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "at least one label") {
			t.Fatalf("expected 400, got %d %s", w.Code, w.Body)
		}
	}
	if !strings.Contains(exportYAML(t, r, id), "name: build") {
		t.Fatal("labels were wiped")
	}
}

func TestWorkflows_YAML_BadYAMLReportsLine(t *testing.T) {
	r, _ := setupWorkflowRouter(t)
	_, id := importYAML(t, r, roundTripDoc)
	w := putYAML(t, r, "/workflows/"+id+"/yaml", "name: x\nlabels:\n  - name: a\n   bad: [\n")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "line ") {
		t.Fatalf("expected 400 with a line number, got %d %s", w.Code, w.Body)
	}
}

type rtNopPub struct{}

func (rtNopPub) Publish(string, any) {}

// A gate saved with human + path success can be approved; the same gate with a
// null-path human exit (what the editor used to write) cannot.
func TestWorkflows_YAML_GateApprovable(t *testing.T) {
	const gateDoc = `name: gate-%s
labels:
  - name: review
    color: '#111111'
    sort_order: 0
    agent_ignore: true
  - name: done
    color: '#222222'
    sort_order: 1
    is_terminal: true
transitions:
  - from: review
    to: done
    trigger: human
`
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewWorkflowsHandler(q, db.SQL())
	r := chi.NewRouter()
	r.Post("/workflows/import", h.ImportWorkflowYAML)
	r.Put("/workflows/{id}/yaml", h.UpdateWorkflowYAML)
	r.Get("/workflows/{id}/export.yaml", h.ExportWorkflowYAML)
	engine := workflow.New(db.SQL(), rtNopPub{})
	ctx := context.Background()

	approve := func(name, path string) (string, error) {
		body := strings.Replace(gateDoc, "%s", name, 1)
		if path != "" {
			body += "    path: " + path + "\n"
		}
		_, id := importYAML(t, r, body)
		repoID := uuid.NewString()
		if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r-" + name, Path: "/tmp/r-" + repoID, WorkflowID: &id}); err != nil {
			t.Fatal(err)
		}
		task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: id, RepoID: repoID, Label: "review"})
		if err != nil {
			t.Fatal(err)
		}
		return engine.Approve(ctx, task.ID, workflow.ApproveOptions{})
	}
	if to, err := approve("ok", "success"); err != nil || to != "done" {
		t.Fatalf("gate with a success path: %q %v", to, err)
	}
	if _, err := approve("broken", ""); !errors.Is(err, workflow.ErrNoHumanPath) {
		t.Fatalf("gate without an approve route should give ErrNoHumanPath: %v", err)
	}
}
