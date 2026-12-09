package boardtools

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestGetDesign_NoApproval(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/tasks/t1/design": `{"revision":{"number":2},"approval":null}`,
	})
	text, isErr := c.Call(Select(ReadOnlyRemoteTools), "get_design", json.RawMessage(`{"task_id":"t1"}`))
	if isErr || !strings.Contains(text, `"build":null`) || !strings.Contains(text, `"number":2`) {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
	if len(*calls) != 1 {
		t.Errorf("calls = %d", len(*calls))
	}
}

func TestGetDesign_WithApprovalAndRevision(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/tasks/t1/design/revisions/3": `{"approval":{"id":"a1"}}`,
		"GET /api/v1/tasks/t1/design/build":       `{"total":2,"done":1}`,
	})
	text, isErr := c.Call(Select(ReadOnlyRemoteTools), "get_design", json.RawMessage(`{"task_id":"t1","revision":3}`))
	if isErr || !strings.Contains(text, `"build":{"total":2,"done":1}`) {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
	if len(*calls) != 2 || (*calls)[0].path != "/api/v1/tasks/t1/design/revisions/3" {
		t.Errorf("calls = %+v", *calls)
	}
}

func TestGetDesign_Errors(t *testing.T) {
	c, _ := stubAPI(t, map[string]string{})
	tools := Select(ReadOnlyRemoteTools)
	if _, isErr := c.Call(tools, "get_design", json.RawMessage(`{}`)); !isErr {
		t.Error("missing task_id should error")
	}
	text, isErr := c.Call(tools, "get_design", json.RawMessage(`{"task_id":"t1"}`))
	if !isErr || !strings.HasPrefix(text, "get_design failed:") {
		t.Errorf("got %q", text)
	}
}

func TestApproveDesign(t *testing.T) {
	var gotBody map[string]any
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &gotBody)
		if r.URL.Path != "/api/v1/tasks/t1/design/approve" {
			w.WriteHeader(404)
			return
		}
		if gotBody["revision"].(float64) == 9 {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"revision 9 is not the latest"}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"id":"ap1","target_workflow_id":"w","target_label":"todo","created_task_ids":["x","y"]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	tools := Select(RemoteTools)

	text, isErr := c.Call(tools, "approve_design", json.RawMessage(`{"task_id":"t1","revision":2,"note":"ok"}`))
	if isErr || !strings.Contains(text, `created 2 tasks on label "todo" in workflow w: x, y`) {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
	if len(gotBody) != 2 || gotBody["note"] != "ok" || gotBody["save"] != nil {
		t.Errorf("body = %v", gotBody)
	}
	_, _ = c.Call(tools, "approve_design", json.RawMessage(`{"task_id":"t1","revision":2,"target_label":"l","tasks":[{"ordinal":1,"include":false}]}`))
	if gotBody["target_label"] != "l" || len(gotBody["tasks"].([]any)) != 1 {
		t.Errorf("body = %v", gotBody)
	}
	status = http.StatusOK
	if text, _ = c.Call(tools, "approve_design", json.RawMessage(`{"task_id":"t1","revision":2}`)); !strings.Contains(text, "already approved") {
		t.Errorf("replay: %q", text)
	}
	text, isErr = c.Call(tools, "approve_design", json.RawMessage(`{"task_id":"t1","revision":9}`))
	if !isErr || !strings.Contains(text, "(409)") || !strings.Contains(text, "revision 9 is not the latest") {
		t.Errorf("error text: %q", text)
	}
	if _, isErr = c.Call(tools, "approve_design", json.RawMessage(`{"task_id":"t1"}`)); !isErr {
		t.Error("revision should be required")
	}
}

func TestDesignToolProfiles(t *testing.T) {
	if !slices.Contains(ReadOnlyRemoteTools, "get_design") || slices.Contains(ReadOnlyRemoteTools, "approve_design") {
		t.Error("readonly profile wrong")
	}
	if !slices.Contains(RemoteTools, "approve_design") || !slices.Contains(AdminRemoteTools, "approve_design") {
		t.Error("approve_design missing from full/admin")
	}
	if registry["approve_design"].ReadOnly || !registry["get_design"].ReadOnly {
		t.Error("ReadOnly flags wrong")
	}
}
