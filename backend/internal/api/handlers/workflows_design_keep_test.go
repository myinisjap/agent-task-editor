package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// designNoSettingsYAML is the seeded Design workflow's stages with none of the
// design settings: what an older editor sent.
const designNoSettingsYAML = `name: Design
labels:
  - {name: idea, color: "#6B7280", sort_order: 0, agent_ignore: true}
  - {name: design, color: "#8B5CF6", sort_order: 1}
  - {name: design-critique, color: "#6366F1", sort_order: 2}
  - {name: design-review, color: "#EC4899", sort_order: 3, agent_ignore: true}
  - {name: approved, color: "#10B981", sort_order: 4, is_terminal: true}
transitions:
  - {from: idea, to: design, trigger: human}
  - {from: design, to: design-critique, trigger: agent, path: success}
  - {from: design-critique, to: design-review, trigger: agent, path: success}
  - {from: design-critique, to: design, trigger: agent, path: failure}
  - {from: design-review, to: approved, trigger: human, path: success}
  - {from: design-review, to: design, trigger: human, path: failure}
`

// setupSeededWorkflowRouter is setupWorkflowRouter with the PR review and
// Design workflows seeded as well.
func setupSeededWorkflowRouter(t *testing.T) (http.Handler, *gen.Queries) {
	t.Helper()
	db := openTestDB(t)
	ctx := context.Background()
	if err := storage.SeedPRReviewWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := storage.SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	q := gen.New(db.SQL())
	h := handlers.NewWorkflowsHandler(q, db.SQL())
	r := chi.NewRouter()
	r.Get("/workflows", h.List)
	r.Get("/workflows/{id}", h.Get)
	r.Put("/workflows/{id}/yaml", h.UpdateWorkflowYAML)
	return r, q
}

type wfResp struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	TargetID    *string `json:"design_target_workflow_id"`
	TargetLabel *string `json:"design_target_label"`
	SavePath    string  `json:"design_save_path"`
	Labels      []struct {
		Name       string `json:"name"`
		DesignGate int    `json:"design_gate"`
	} `json:"labels"`
	Transitions []struct {
		AgentConfigID *string `json:"agent_config_id"`
	} `json:"transitions"`
}

func getWF(t *testing.T, r http.Handler, id string) wfResp {
	t.Helper()
	w := doYAML(r, http.MethodGet, "/workflows/"+id, "")
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	var out wfResp
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func gateOf(wf wfResp) string {
	for _, l := range wf.Labels {
		if l.DesignGate == 1 {
			return l.Name
		}
	}
	return ""
}

func TestWorkflowYAML_UpdateKeepsDesignSettingsWhenOmitted(t *testing.T) {
	r, q := setupSeededWorkflowRouter(t)
	d, err := q.GetWorkflowByName(t.Context(), "Design")
	if err != nil {
		t.Fatal(err)
	}
	before := getWF(t, r, d.ID)
	if before.Kind != "design" || before.TargetID == nil || gateOf(before) != "design-review" {
		t.Fatalf("seed not as expected: %+v", before)
	}
	if w := doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", designNoSettingsYAML); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	after := getWF(t, r, d.ID)
	if after.Kind != "design" || *after.TargetID != *before.TargetID || *after.TargetLabel != *before.TargetLabel ||
		after.SavePath != before.SavePath || gateOf(after) != "design-review" {
		t.Fatalf("settings lost: before %+v after %+v", before, after)
	}
}

func TestWorkflowYAML_UpdateExplicitRemoval(t *testing.T) {
	r, q := setupSeededWorkflowRouter(t)
	d, _ := q.GetWorkflowByName(t.Context(), "Design")
	put := func(body string) int {
		return doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", body).Code
	}
	// design_gate: false on the only gate is invalid
	ungated := strings.Replace(designNoSettingsYAML, "{name: design-review,", "{name: design-review, design_gate: false,", 1)
	if c := put(ungated); c != http.StatusBadRequest {
		t.Fatalf("ungate: want 400 got %d", c)
	}
	// target null clears it, which is invalid for a design workflow
	if c := put("design_target_workflow: null\n" + designNoSettingsYAML); c != http.StatusBadRequest {
		t.Fatalf("null target: want 400 got %d", c)
	}
	// kind: build turns design off
	if c := put("kind: build\n" + designNoSettingsYAML); c != http.StatusOK {
		t.Fatalf("kind build: want 200 got %d", c)
	}
	got := getWF(t, r, d.ID)
	if got.Kind != "build" || got.TargetID != nil || gateOf(got) != "" {
		t.Fatalf("not cleared: %+v", got)
	}
}

func TestWorkflowYAML_UpdateRenamedGate(t *testing.T) {
	r, q := setupSeededWorkflowRouter(t)
	d, _ := q.GetWorkflowByName(t.Context(), "Design")
	renamed := strings.ReplaceAll(designNoSettingsYAML, "design-review", "sign-off")
	w := doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", renamed)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "renamed or removed") {
		t.Fatalf("want 400 renamed message, got %d %s", w.Code, w.Body)
	}
	moved := strings.Replace(renamed, "{name: sign-off,", "{name: sign-off, design_gate: true,", 1)
	if w := doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", moved); w.Code != http.StatusOK {
		t.Fatalf("moved gate: %d %s", w.Code, w.Body)
	}
	if g := gateOf(getWF(t, r, d.ID)); g != "sign-off" {
		t.Fatalf("gate = %q", g)
	}
}

func TestWorkflowYAML_UpdatePersistsAgentConfig(t *testing.T) {
	r, q := setupSeededWorkflowRouter(t)
	d, _ := q.GetWorkflowByName(t.Context(), "Design")
	pc, err := q.CreateProviderConfig(t.Context(), gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "p", Provider: "claude", Model: "sonnet", Env: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := q.CreateAgentConfig(t.Context(), gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "worker", ProviderConfigID: pc.ID,
		Labels: "[]", MaxTokens: 8192, TimeoutSecs: 600, MaxTurns: 50,
		EnabledPlugins: "[]", EnabledMcpServers: "[]", CommandAllowlist: "[]", CommandDenylist: "[]",
		MaxRetries: 3, RetryBackoffSecs: 30, ResumeSessions: 1, SubtasksEnabled: 0, MaxSubtasks: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(designNoSettingsYAML, "{from: idea, to: design, trigger: human}", "{from: idea, to: design, trigger: agent, agent_config: "+cfg.ID+"}", 1)
	if w := doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", body); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	found := false
	for _, tr := range getWF(t, r, d.ID).Transitions {
		if tr.AgentConfigID != nil && *tr.AgentConfigID == cfg.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("agent_config not persisted")
	}
	bad := strings.Replace(designNoSettingsYAML, "{from: idea, to: design, trigger: human}", "{from: idea, to: design, trigger: agent, agent_config: nope}", 1)
	if w := doYAML(r, http.MethodPut, "/workflows/"+d.ID+"/yaml", bad); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown agent_config: want 400 got %d", w.Code)
	}
}
