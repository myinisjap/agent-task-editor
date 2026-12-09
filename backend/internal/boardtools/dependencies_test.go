package boardtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestListDependencies(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/tasks/t1/dependencies": `{"blocked_by":[{"task_id":"t2","satisfied":false}],"blocking":[],"blocked_by_count":1,"blocking_count":0}`,
	})
	text, isErr := c.Call(Select(ReadOnlyRemoteTools), "list_dependencies", json.RawMessage(`{"task_id":"t1"}`))
	if isErr || !strings.Contains(text, `"task_id":"t2"`) {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
	if (*calls)[0].method != "GET" {
		t.Errorf("method = %s", (*calls)[0].method)
	}
	if text, isErr := c.Call(Select(ReadOnlyRemoteTools), "list_dependencies", json.RawMessage(`{}`)); !isErr {
		t.Errorf("missing task_id: %q", text)
	}
}

func TestAddRemoveDependency(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"POST /api/v1/tasks/t1/dependencies":      ``,
		"DELETE /api/v1/tasks/t1/dependencies/t2": ``,
		"DELETE /api/v1/tasks/a/b/dependencies/c": ``,
	})
	tools := Select(RemoteTools)
	text, isErr := c.Call(tools, "add_dependency", json.RawMessage(`{"task_id":"t1","depends_on_task_id":"t2"}`))
	if isErr || !strings.Contains(text, "t1 now depends on t2") {
		t.Fatalf("add: %q (err=%v)", text, isErr)
	}
	got := (*calls)[0]
	if got.method != "POST" || got.path != "/api/v1/tasks/t1/dependencies" || got.body["depends_on_task_id"] != "t2" {
		t.Errorf("add request = %+v", got)
	}
	text, isErr = c.Call(tools, "remove_dependency", json.RawMessage(`{"task_id":"t1","dependency_id":"t2"}`))
	if isErr || !strings.Contains(text, "no longer depends on t2") {
		t.Fatalf("remove: %q (err=%v)", text, isErr)
	}
	if g := (*calls)[1]; g.method != "DELETE" || g.path != "/api/v1/tasks/t1/dependencies/t2" {
		t.Errorf("remove request = %+v", g)
	}
	if _, isErr = c.Call(tools, "remove_dependency", json.RawMessage(`{"task_id":"a/b","dependency_id":"c"}`)); isErr {
		t.Error("escaped remove failed")
	}
	n := len(*calls)
	for _, args := range []string{`{"task_id":"t1"}`, `{"depends_on_task_id":"t2"}`, `{"task_id":" ","depends_on_task_id":"t2"}`} {
		if _, isErr := c.Call(tools, "add_dependency", json.RawMessage(args)); !isErr {
			t.Errorf("add %s should error", args)
		}
	}
	if _, isErr := c.Call(tools, "remove_dependency", json.RawMessage(`{"task_id":"t1"}`)); !isErr {
		t.Error("remove without dependency_id should error")
	}
	if len(*calls) != n {
		t.Error("invalid args must not hit the API")
	}
}

func TestAddDependencyServerErrorsVerbatim(t *testing.T) {
	for status, msg := range map[int]string{
		409: "dependency would create a cycle: a → b → a",
		400: "dependencies must be within the same workflow",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		}))
		c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
		text, isErr := c.Call(Select(RemoteTools), "add_dependency", json.RawMessage(`{"task_id":"a","depends_on_task_id":"b"}`))
		srv.Close()
		if !isErr || !strings.Contains(text, msg) {
			t.Errorf("status %d: got %q (err=%v)", status, text, isErr)
		}
	}
}

func TestDependencyToolProfiles(t *testing.T) {
	if !slices.Contains(ReadOnlyRemoteTools, "list_dependencies") {
		t.Error("list_dependencies missing from readonly")
	}
	for _, n := range []string{"add_dependency", "remove_dependency"} {
		if slices.Contains(ReadOnlyRemoteTools, n) || !slices.Contains(RemoteTools, n) || !slices.Contains(AdminRemoteTools, n) || slices.Contains(StdioTools, n) {
			t.Errorf("%s profile gating wrong", n)
		}
	}
	for _, tl := range Select([]string{"list_dependencies"}) {
		if !tl.ReadOnly {
			t.Error("list_dependencies must be ReadOnly")
		}
	}
	c := &Client{BaseURL: "http://127.0.0.1:1"}
	if text, isErr := c.Call(Select(ReadOnlyRemoteTools), "add_dependency", json.RawMessage(`{}`)); !isErr || !strings.Contains(text, "unknown tool") {
		t.Errorf("readonly add_dependency: %q", text)
	}
	for profile, want := range map[string]bool{"readonly": false, "full": true, "admin": true} {
		names, _, err := Profile(profile)
		if err != nil || slices.Contains(names, "add_dependency") != want || !slices.Contains(names, "list_dependencies") {
			t.Errorf("profile %s wrong (err=%v)", profile, err)
		}
	}
}

func TestGetTaskPassesDependencyCounts(t *testing.T) {
	c, _ := stubAPI(t, map[string]string{
		"GET /api/v1/tasks/t1": `{"id":"t1","blocked_by_count":2,"blocking_count":1}`,
	})
	text, isErr := c.Call(Select(ReadOnlyRemoteTools), "get_task", json.RawMessage(`{"task_id":"t1"}`))
	if isErr || !strings.Contains(text, `"blocked_by_count":2`) || !strings.Contains(text, `"blocking_count":1`) {
		t.Errorf("got %q", text)
	}
}
