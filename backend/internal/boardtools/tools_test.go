package boardtools

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type seen struct {
	method, path string
	body         map[string]any
}

// stubAPI records each request and answers from routes (keyed "METHOD path").
func stubAPI(t *testing.T, routes map[string]string) (*Client, *[]seen) {
	t.Helper()
	var calls []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := seen{method: r.Method, path: r.URL.RequestURI()}
		if data, _ := io.ReadAll(r.Body); len(data) > 0 {
			_ = json.Unmarshal(data, &s.body)
		}
		calls = append(calls, s)
		resp, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
			return
		}
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, HTTP: srv.Client()}, &calls
}

func TestReplyToRun_DefaultsToActiveRun(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/tasks/t1":                `{"active_agent_run_id":"r9"}`,
		"POST /api/v1/tasks/t1/runs/r9/reply": `{"run_id":"r10"}`,
	})
	text, isErr := c.Call(Select(RemoteTools), "reply_to_run", json.RawMessage(`{"task_id":"t1","message":"use postgres"}`))
	if isErr || !strings.Contains(text, "r10") {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
	last := (*calls)[len(*calls)-1]
	if last.body["message"] != "use postgres" {
		t.Errorf("reply body = %v", last.body)
	}
}

func TestTransitions(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"POST /api/v1/tasks/t1/approve": `{"label":"done"}`,
		"POST /api/v1/tasks/t1/reject":  `{"label":"work"}`,
		"PATCH /api/v1/tasks/t1/label":  `{"label":"not_ready"}`,
	})
	tools := Select(RemoteTools)
	for _, tc := range []struct {
		tool, args, wantLabel, wantPath string
	}{
		{"approve_task", `{"task_id":"t1","note":"lgtm"}`, "done", "/api/v1/tasks/t1/approve"},
		{"reject_task", `{"task_id":"t1","note":"add tests","to_label":"work"}`, "work", "/api/v1/tasks/t1/reject"},
		{"move_task", `{"task_id":"t1","to_label":"not_ready"}`, "not_ready", "/api/v1/tasks/t1/label"},
	} {
		text, isErr := c.Call(tools, tc.tool, json.RawMessage(tc.args))
		if isErr || !strings.Contains(text, tc.wantLabel) {
			t.Errorf("%s: got %q (err=%v)", tc.tool, text, isErr)
		}
		if last := (*calls)[len(*calls)-1]; last.path != tc.wantPath {
			t.Errorf("%s: hit %s", tc.tool, last.path)
		}
	}
	if (*calls)[1].body["to_label"] != "work" || (*calls)[0].body["note"] != "lgtm" {
		t.Errorf("bodies: %+v", *calls)
	}
}

func TestArchiveTask(t *testing.T) {
	tools := Select(RemoteTools)
	for _, tc := range []struct {
		args, resp, want string
		wantArchived     bool
	}{
		{`{"task_id":"t1"}`, `{"archived":true}`, "archived", true},
		{`{"task_id":"t1","archived":false}`, `{"archived":false}`, "unarchived", false},
	} {
		c, calls := stubAPI(t, map[string]string{"PATCH /api/v1/tasks/t1/archive": tc.resp})
		text, isErr := c.Call(tools, "archive_task", json.RawMessage(tc.args))
		if isErr || !strings.HasSuffix(text, "is "+tc.want+".") {
			t.Errorf("%s: got %q (err=%v)", tc.args, text, isErr)
		}
		if got := (*calls)[0].body["archived"]; got != tc.wantArchived {
			t.Errorf("%s: body archived = %v", tc.args, got)
		}
	}
}

func TestListTasks_PassesFilters(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{"GET /api/v1/tasks": `[{"id":"t1","title":"x","label":"review","description":"long"}]`})
	text, isErr := c.Call(Select(RemoteTools), "list_tasks", json.RawMessage(`{"label":"review","limit":999}`))
	if isErr || strings.Contains(text, "description") {
		t.Fatalf("got %q", text)
	}
	if p := (*calls)[0].path; !strings.Contains(p, "label=review") || !strings.Contains(p, "limit=200") {
		t.Errorf("query = %s", p)
	}
}

func TestStdioToolsExcludeRemoteOnly(t *testing.T) {
	c := &Client{}
	if text, isErr := c.Call(Select(StdioTools), "approve_task", nil); !isErr || !strings.Contains(text, "unknown tool") {
		t.Errorf("stdio set exposed approve_task: %q", text)
	}
}

func TestBackendErrorSurfaces(t *testing.T) {
	c, _ := stubAPI(t, map[string]string{})
	text, isErr := c.Call(Select(RemoteTools), "move_task", json.RawMessage(`{"task_id":"t1","to_label":"x"}`))
	if !isErr || !strings.Contains(text, "404") || !strings.Contains(text, "not found") {
		t.Errorf("got %q", text)
	}
}

func TestReadTools(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/repos":                 `[{"id":"r1","name":"acme","workflow_id":"w1","clone_status":"ready"}]`,
		"GET /api/v1/workflows":             `[{"id":"w1","name":"Default","labels":[{"name":"work"},{"name":"review"}]}]`,
		"GET /api/v1/tasks/t1":              `{"id":"t1","current_agent_run_id":"r2"}`,
		"GET /api/v1/tasks/t1/runs":         `[{"id":"r2","status":"waiting_human"}]`,
		"GET /api/v1/tasks/t1/runs/r2/logs": `[{"timestamp":"2026-01-01T00:00:00Z","type":"text","content":"hello"}]`,
		"GET /api/v1/tasks/t1/diff":         `{"branch":"ate/t1","diff":"+added"}`,
		"GET /api/v1/tasks/t2/diff":         `{"branch":"","diff":""}`,
		"POST /api/v1/tasks":                `{"id":"t9","label":"not_ready"}`,
	})
	tools := Select(RemoteTools)
	for _, tc := range []struct{ tool, args, want string }{
		{"list_repos", `{}`, `"name":"acme"`},
		{"list_workflows", `{}`, `"labels":["work","review"]`},
		{"get_task", `{"task_id":"t1"}`, `"current_agent_run_id":"r2"`},
		{"list_runs", `{"task_id":"t1"}`, "waiting_human"},
		{"get_run_logs", `{"task_id":"t1"}`, "hello"},
		{"get_diff", `{"task_id":"t1"}`, "+added"},
		{"get_diff", `{"task_id":"t2"}`, "No changes yet"},
		{"create_task", `{"title":"x","repo_id":"r1","label":"not_ready"}`, "t9"},
	} {
		text, isErr := c.Call(tools, tc.tool, json.RawMessage(tc.args))
		if isErr || !strings.Contains(text, tc.want) {
			t.Errorf("%s: got %q (err=%v)", tc.tool, text, isErr)
		}
	}
	if last := (*calls)[len(*calls)-1]; last.body["label"] != "not_ready" || last.body["workflow_id"] != nil {
		t.Errorf("create_task body = %v", last.body)
	}
	for _, tool := range []string{"get_task", "list_runs", "get_run_logs", "get_diff", "reply_to_run", "approve_task", "move_task", "archive_task", "cancel_run", "rerun_task"} {
		if _, isErr := c.Call(tools, tool, nil); !isErr {
			t.Errorf("%s accepted missing task_id", tool)
		}
	}
}

func TestDefsAndTruncate(t *testing.T) {
	defs := Defs(Select(RemoteTools))
	if len(defs) != len(RemoteTools) {
		t.Fatalf("got %d defs", len(defs))
	}
	ann := defs[0]["annotations"].(map[string]any)
	if ann["readOnlyHint"] != true {
		t.Errorf("list_repos should be read-only: %v", ann)
	}
	long := strings.Repeat("x", maxResultBytes+10)
	if got := truncate(long); len(got) >= len(long)+50 || !strings.Contains(got, "truncated") {
		t.Errorf("truncate: len %d", len(got))
	}
}

func TestReadOnlyRemoteToolsDoNotMutate(t *testing.T) {
	mutating := map[string]bool{"create_task": true, "reply_to_run": true, "approve_task": true, "reject_task": true, "move_task": true, "archive_task": true, "cancel_run": true, "rerun_task": true, "add_dependency": true, "remove_dependency": true}
	admin := map[string]bool{"create_workflow": true, "update_workflow": true, "add_repo": true, "update_repo": true, "suggest_verify_command": true, "create_agent": true, "update_agent": true, "create_template": true, "update_template": true, "create_schedule": true, "update_schedule": true, "list_recipes": true, "install_recipe": true, "try_verify_command": true}
	for _, tl := range Select(ReadOnlyRemoteTools) {
		if mutating[tl.Name] || admin[tl.Name] || !tl.ReadOnly {
			t.Errorf("read-only profile exposes mutating tool %q", tl.Name)
		}
	}
	for _, tl := range Select(RemoteTools) {
		if admin[tl.Name] {
			t.Errorf("full profile exposes admin tool %q", tl.Name)
		}
	}
	// Admin is full plus the configuration tools, and nothing else.
	if want := len(RemoteTools) + len(admin); len(AdminRemoteTools) != want {
		t.Errorf("AdminRemoteTools has %d tools, want %d", len(AdminRemoteTools), want)
	}
	for _, n := range AdminRemoteTools[len(RemoteTools):] {
		if !admin[n] {
			t.Errorf("unexpected admin tool %q", n)
		}
	}
	// Every read-only tool is also part of the full profile.
	full := map[string]bool{}
	for _, n := range RemoteTools {
		full[n] = true
	}
	for _, n := range ReadOnlyRemoteTools {
		if !full[n] {
			t.Errorf("%q is read-only but missing from RemoteTools", n)
		}
	}
}

func TestNeedsMeCancelRerun(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"GET /api/v1/needs-me":                 `{"items":[{"task_id":"t1","task_title":"Fix","label":"review","reason":"review","since":"x"}]}`,
		"GET /api/v1/tasks/t1":                 `{"active_agent_run_id":"r9"}`,
		"POST /api/v1/tasks/t1/runs/r9/cancel": `{"status":"cancelling"}`,
		"POST /api/v1/tasks/t1/rerun":          ``,
	})
	tools := Select(RemoteTools)
	text, isErr := c.Call(Select(ReadOnlyRemoteTools), "list_needs_me", nil)
	if isErr || !strings.Contains(text, `"title":"Fix"`) {
		t.Fatalf("list_needs_me: %q (err=%v)", text, isErr)
	}
	text, isErr = c.Call(tools, "cancel_run", json.RawMessage(`{"task_id":"t1"}`))
	if isErr || !strings.Contains(text, "r9") {
		t.Fatalf("cancel_run: %q (err=%v)", text, isErr)
	}
	text, isErr = c.Call(tools, "rerun_task", json.RawMessage(`{"task_id":"t1"}`))
	if isErr {
		t.Fatalf("rerun_task: %q", text)
	}
	if last := (*calls)[len(*calls)-1]; last.method != "POST" || last.path != "/api/v1/tasks/t1/rerun" {
		t.Errorf("last call = %v", last)
	}
}

func TestCreateTask_MultiRepoFields(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{
		"POST /api/v1/tasks": `{"id":"t9","label":"work","related_repo_ids":["r2"],"children":[{"id":"c1","repo_id":"r2","repo_name":"api","title":"API half","label":"not_ready"}]}`,
	})
	args := `{"title":"x","repo_id":"r1","related_repo_ids":["r2"],"children":[{"repo_id":"r2","title":"API half"}]}`
	text, isErr := c.Call(Select(RemoteTools), "create_task", json.RawMessage(args))
	if isErr {
		t.Fatalf("err: %q", text)
	}
	for _, want := range []string{"t9", "Also touches repos: r2", "Children:", "c1 (api): API half", `"not_ready"`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	body := (*calls)[len(*calls)-1].body
	if body["related_repo_ids"] == nil || body["children"] == nil || body["label"] != "work" {
		t.Errorf("payload = %v", body)
	}

	// Back-compat: no fields -> neither key is sent and the text is unchanged.
	c2, calls2 := stubAPI(t, map[string]string{"POST /api/v1/tasks": `{"id":"t1","label":"work"}`})
	text, _ = c2.Call(Select(RemoteTools), "create_task", json.RawMessage(`{"title":"x","repo_id":"r1"}`))
	if text != `Created task t1 on label "work".` {
		t.Errorf("text = %q", text)
	}
	b := (*calls2)[0].body
	if _, ok := b["related_repo_ids"]; ok {
		t.Errorf("related_repo_ids sent: %v", b)
	}
	if _, ok := b["children"]; ok {
		t.Errorf("children sent: %v", b)
	}
}

func TestCreateTask_SchemaExposedInProfiles(t *testing.T) {
	for name, profile := range map[string][]string{"stdio": StdioTools, "full": RemoteTools, "admin": AdminRemoteTools, "readonly": ReadOnlyRemoteTools} {
		found := false
		for _, d := range Defs(Select(profile)) {
			if d["name"] != "create_task" {
				continue
			}
			found = true
			props := d["inputSchema"].(map[string]any)["properties"].(map[string]any)
			if props["related_repo_ids"] == nil || props["children"] == nil {
				t.Errorf("%s: create_task lacks multi-repo properties", name)
			}
		}
		if found == (name == "readonly") {
			t.Errorf("%s: create_task present=%v", name, found)
		}
	}
}

func TestCreateTask_ReferenceDesignTaskIDsForwarded(t *testing.T) {
	c, calls := stubAPI(t, map[string]string{"POST /api/v1/tasks": `{"id":"t1","label":"idea"}`})
	_, isErr := c.Call(Select(RemoteTools), "create_task", json.RawMessage(`{"title":"x","repo_id":"r1","label":"idea","reference_design_task_ids":["d1","d2"]}`))
	if isErr {
		t.Fatal("unexpected error")
	}
	ids, _ := (*calls)[0].body["reference_design_task_ids"].([]any)
	if len(ids) != 2 || ids[0] != "d1" {
		t.Errorf("payload = %v", (*calls)[0].body)
	}
	c2, calls2 := stubAPI(t, map[string]string{"POST /api/v1/tasks": `{"id":"t1","label":"work"}`})
	_, _ = c2.Call(Select(RemoteTools), "create_task", json.RawMessage(`{"title":"x","repo_id":"r1"}`))
	if _, ok := (*calls2)[0].body["reference_design_task_ids"]; ok {
		t.Error("sent when unset")
	}
}

func TestRerunTask_ConflictMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"task has a run in progress; cancel it first"}`))
	}))
	t.Cleanup(srv.Close)
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	text, isErr := c.Call(Select(RemoteTools), "rerun_task", json.RawMessage(`{"task_id":"t1"}`))
	if !isErr || !strings.Contains(text, "task has a run in progress; cancel it first") || !strings.Contains(text, "cancel_run") {
		t.Fatalf("got %q (err=%v)", text, isErr)
	}
}
