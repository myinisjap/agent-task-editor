package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Round-trip acceptance across Go and the frontend editor. Run order when the
// seeds or the editor change:
//
//  1. UPDATE_GOLDEN=1 go test ./internal/api/handlers -run TestSeededWorkflows_Golden
//     writes frontend/src/lib/__fixtures__/seeded-workflows.json
//  2. cd frontend && npx vitest run -u src/lib/workflowEdit.roundtrip.test.ts
//     writes __fixtures__/editor-save/<slug>.json (what the editor sends)
//  3. go test ./internal/api/handlers -run TestSeededWorkflows_EditorRoundTrip
//     PUTs those bodies and checks only the changed colour differs.
const fixturesDir = "../../../../frontend/src/lib/__fixtures__"

const roundTripColor = "#123456"

func slugOf(name string) string { return strings.ReplaceAll(strings.ToLower(name), " ", "-") }

// listNormalised returns GET /workflows with ids, timestamps and the design
// target replaced by deterministic values (workflow names).
func listNormalised(t *testing.T, r http.Handler) []map[string]any {
	t.Helper()
	w := doYAML(r, http.MethodGet, "/workflows", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var wfs []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &wfs); err != nil {
		t.Fatal(err)
	}
	// The API does not order workflows (created_at ties) or transitions, so
	// the normal form sorts them.
	sort.Slice(wfs, func(i, j int) bool { return wfs[i]["name"].(string) < wfs[j]["name"].(string) })
	names := map[string]string{}
	for _, wf := range wfs {
		names[wf["id"].(string)] = wf["name"].(string)
	}
	const ts = "2000-01-01T00:00:00Z"
	for _, wf := range wfs {
		name := wf["name"].(string)
		wf["id"] = name
		wf["created_at"], wf["updated_at"] = ts, ts
		delete(wf, "revision") // moves with every save; not part of the golden shape
		if id, ok := wf["design_target_workflow_id"].(string); ok {
			wf["design_target_workflow_id"] = names[id]
		}
		for _, l := range wf["labels"].([]any) {
			lm := l.(map[string]any)
			lm["id"] = name + ":" + lm["name"].(string)
			lm["workflow_id"] = name
		}
		trs := wf["transitions"].([]any)
		key := func(v any) string {
			m := v.(map[string]any)
			return fmt.Sprint(m["from_label"], "|", m["to_label"], "|", m["trigger_type"], "|", m["path"])
		}
		sort.Slice(trs, func(i, j int) bool { return key(trs[i]) < key(trs[j]) })
		for i, tr := range trs {
			tm := tr.(map[string]any)
			tm["id"] = fmt.Sprintf("%s:t%d", name, i)
			tm["workflow_id"] = name
		}
	}
	return wfs
}

func TestSeededWorkflows_Golden(t *testing.T) {
	r, _ := setupSeededWorkflowRouter(t)
	got := listNormalised(t, r)
	path := filepath.Join(fixturesDir, "seeded-workflows.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		data, _ := json.MarshalIndent(got, "", "  ")
		if err := os.MkdirAll(fixturesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden: %v (regenerate with UPDATE_GOLDEN=1 go test ./internal/api/handlers -run TestSeededWorkflows_Golden)", err)
	}
	var want []map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(got)
	var gotAny []map[string]any
	_ = json.Unmarshal(gotJSON, &gotAny)
	if !reflect.DeepEqual(gotAny, want) {
		t.Fatalf("seeded workflows changed; regenerate with UPDATE_GOLDEN=1 go test ./internal/api/handlers -run TestSeededWorkflows_Golden, then cd frontend && npx vitest run -u src/lib/workflowEdit.roundtrip.test.ts")
	}
}

func TestSeededWorkflows_EditorRoundTrip(t *testing.T) {
	r, q := setupSeededWorkflowRouter(t)
	before := listNormalised(t, r)
	if len(before) < 3 {
		t.Fatalf("expected at least 3 seeded workflows, got %d", len(before))
	}
	for _, orig := range before {
		name := orig["name"].(string)
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join(fixturesDir, "editor-save", slugOf(name)+".json"))
			if err != nil {
				t.Fatalf("read editor save: %v (regenerate: cd frontend && npx vitest run -u src/lib/workflowEdit.roundtrip.test.ts)", err)
			}
			real, err := q.GetWorkflowByName(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			if w := doYAML(r, http.MethodPut, "/workflows/"+real.ID+"/yaml", string(body)); w.Code != http.StatusOK {
				t.Fatalf("put: %d %s", w.Code, w.Body)
			}
			var after map[string]any
			for _, wf := range listNormalised(t, r) {
				if wf["name"] == name {
					after = wf
				}
			}
			// expected: the original with the first label's colour changed
			expected := map[string]any{}
			b, _ := json.Marshal(orig)
			_ = json.Unmarshal(b, &expected)
			labels := expected["labels"].([]any)
			first := labels[0].(map[string]any)
			for _, l := range labels {
				if l.(map[string]any)["sort_order"].(float64) < first["sort_order"].(float64) {
					first = l.(map[string]any)
				}
			}
			first["color"] = roundTripColor
			ab, _ := json.Marshal(after)
			var gotAny map[string]any
			_ = json.Unmarshal(ab, &gotAny)
			if !reflect.DeepEqual(gotAny, expected) {
				eb, _ := json.MarshalIndent(expected, "", " ")
				gb, _ := json.MarshalIndent(gotAny, "", " ")
				t.Fatalf("round trip changed more than the colour\nwant: %s\ngot: %s", eb, gb)
			}
		})
	}
}
