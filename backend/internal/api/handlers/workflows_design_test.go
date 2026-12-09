package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

const designYAML = `name: Design A
kind: design
design_target_workflow: Default
design_target_label: todo
design_save_path: docs/x/{slug}/
labels:
  - name: draft
    color: "#aaa"
    sort_order: 0
  - name: review
    color: "#bbb"
    sort_order: 1
    design_gate: true
  - name: approved
    color: "#ccc"
    sort_order: 2
    is_terminal: true
transitions:
  - from: draft
    to: review
    trigger: agent
  - from: review
    to: approved
    trigger: human
`

func doYAML(r http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/yaml")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestWorkflowYAML_DesignRoundTrip(t *testing.T) {
	r, q := setupWorkflowRouter(t)
	// Default seeded workflow has a "todo"-like first label; find a non-terminal one.
	def, err := q.GetWorkflowByName(t.Context(), "Default")
	if err != nil {
		t.Fatal(err)
	}
	labels, _ := q.ListWorkflowLabels(t.Context(), def.ID)
	first := ""
	for _, l := range labels {
		if l.IsTerminal == 0 {
			first = l.Name
			break
		}
	}
	body := strings.Replace(designYAML, "design_target_label: todo", "design_target_label: "+first, 1)

	w := doYAML(r, http.MethodPost, "/workflows/import", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	var created struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Path   string `json:"design_save_path"`
		Labels []struct {
			Name       string `json:"name"`
			DesignGate int    `json:"design_gate"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Kind != "design" || created.Path != "docs/x/{slug}/" {
		t.Fatalf("bad response %+v", created)
	}

	req := httptest.NewRequest(http.MethodGet, "/workflows/"+created.ID+"/export.yaml", nil)
	ew := httptest.NewRecorder()
	r.ServeHTTP(ew, req)
	out := ew.Body.String()
	for _, want := range []string{"kind: design", "design_target_workflow: Default", "design_target_label: " + first, "design_save_path: docs/x/{slug}/", "design_gate: true"} {
		if !strings.Contains(out, want) {
			t.Errorf("export missing %q:\n%s", want, out)
		}
	}

	again := strings.Replace(out, "name: Design A", "name: Design B", 1)
	if w := doYAML(r, http.MethodPost, "/workflows/import", again); w.Code != http.StatusCreated {
		t.Fatalf("re-import: %d %s", w.Code, w.Body)
	}

	// Build export has no kind key.
	req = httptest.NewRequest(http.MethodGet, "/workflows/"+def.ID+"/export.yaml", nil)
	bw := httptest.NewRecorder()
	r.ServeHTTP(bw, req)
	if strings.Contains(bw.Body.String(), "kind:") || strings.Contains(bw.Body.String(), "design_gate") {
		t.Errorf("build export should not contain design keys:\n%s", bw.Body)
	}
}

func TestWorkflowYAML_DesignInvalidRejected(t *testing.T) {
	r, q := setupWorkflowRouter(t)
	before, _ := q.ListWorkflows(t.Context())
	body := strings.Replace(designYAML, "  - name: approved", "  - name: approved\n    design_gate: true", 1)
	body = strings.Replace(body, "design_target_workflow: Default\n", "", 1)
	body = strings.Replace(body, "design_target_label: todo\n", "", 1)
	if w := doYAML(r, http.MethodPost, "/workflows/import", body); w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d %s", w.Code, w.Body)
	}
	after, _ := q.ListWorkflows(t.Context())
	if len(after) != len(before) {
		t.Fatal("invalid design import must create nothing")
	}
}

func TestWorkflows_Update_DesignInvalidTarget(t *testing.T) {
	r, q := setupWorkflowRouter(t)
	def, _ := q.GetWorkflowByName(t.Context(), "Default")
	body := `{"kind":"design","labels":[{"name":"a","color":"#fff","design_gate":true},{"name":"z","color":"#fff","is_terminal":true}],` +
		`"transitions":[{"from_label":"a","to_label":"z","trigger_type":"human"}],"design_target_workflow_id":"nope"}`
	req := httptest.NewRequest(http.MethodPut, "/workflows/"+def.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.(chi.Router).ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d %s", w.Code, w.Body)
	}
	// Without the bad target the same body is accepted.
	body = strings.Replace(body, `,"design_target_workflow_id":"nope"`, "", 1)
	req = httptest.NewRequest(http.MethodPut, "/workflows/"+def.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d %s", w.Code, w.Body)
	}
}

func TestWorkflowYAML_DesignGateAutonomyRejected(t *testing.T) {
	for _, mode := range []string{"auto", "on_flags"} {
		r, q := setupWorkflowRouter(t)
		before, _ := q.ListWorkflows(t.Context())
		body := strings.Replace(designYAML, "    design_gate: true\n", "    design_gate: true\n    autonomy:\n      mode: "+mode+"\n", 1)
		w := doYAML(r, http.MethodPost, "/workflows/import", body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "design gates are always ask") {
			t.Fatalf("%s: %d %s", mode, w.Code, w.Body)
		}
		after, _ := q.ListWorkflows(t.Context())
		if len(after) != len(before) {
			t.Fatal("nothing should be created")
		}
	}
}
