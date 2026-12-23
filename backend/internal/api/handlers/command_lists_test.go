package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

var badCommandLists = []string{`["curl *",]`, "curl *", `"x"`, `{}`, `[1]`, `[""]`, `null`}

func TestAgents_CommandListsRejectedOnCreateAndUpdate(t *testing.T) {
	r, q := setupAgentsRouter(t)
	pc := mkProviderConfig(t, q)
	id := createAgentV(t, r, pc)
	for _, field := range []string{"command_denylist", "command_allowlist"} {
		for _, bad := range badCommandLists {
			w := postJSON(t, r, "/agents", agentBody(pc, "n", "p", map[string]any{field: bad}))
			if w.Code != 400 || !strings.Contains(w.Body.String(), field) {
				t.Errorf("create %s=%q: %d %s", field, bad, w.Code, w.Body)
			}
			w = putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p1", map[string]any{field: bad}))
			if w.Code != 400 || !strings.Contains(w.Body.String(), field) {
				t.Errorf("update %s=%q: %d %s", field, bad, w.Code, w.Body)
			}
		}
	}
}

func TestAgents_CommandListClearKeepAndBroken(t *testing.T) {
	r, q := setupAgentsRouter(t)
	pc := mkProviderConfig(t, q)
	id := createAgentV(t, r, pc)
	get := func() agentConfigResponse {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/agents/"+id, nil))
		var c agentConfigResponse
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		return c
	}
	list := `["curl *","say \"hi\", ok","a\\b"]`
	if w := putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p1", map[string]any{"command_denylist": list})); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if got := get().CommandDenylist; got != list {
		t.Fatalf("stored %q want %q", got, list)
	}
	// Omitted keeps.
	putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p2", nil))
	if got := get().CommandDenylist; got != list {
		t.Fatalf("omitted should keep, got %q", got)
	}
	// "" and [] clear.
	for _, clear := range []string{"", "[]"} {
		putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p2", map[string]any{"command_denylist": list}))
		putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p2", map[string]any{"command_denylist": clear}))
		if got := get().CommandDenylist; got != "[]" {
			t.Fatalf("clear with %q: got %q", clear, got)
		}
	}
	// A stored broken value survives an update that omits the field.
	if _, err := q.UpdateAgentConfig(context.Background(), brokenUpdate(t, q, id, `["x",]`)); err != nil {
		t.Fatal(err)
	}
	if w := putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p3", nil)); w.Code != 200 {
		t.Fatalf("update broken agent: %d %s", w.Code, w.Body)
	}
	if got := get().CommandDenylist; got != `["x",]` {
		t.Fatalf("broken raw value should be kept, got %q", got)
	}
}

func brokenUpdate(t *testing.T, q *gen.Queries, id, deny string) gen.UpdateAgentConfigParams {
	t.Helper()
	c, err := q.GetAgentConfig(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return gen.UpdateAgentConfigParams{
		Name: c.Name, ProviderConfigID: c.ProviderConfigID, SystemPrompt: c.SystemPrompt, Labels: c.Labels,
		MaxTokens: c.MaxTokens, TimeoutSecs: c.TimeoutSecs, MaxTurns: c.MaxTurns, Enabled: c.Enabled,
		EnabledPlugins: c.EnabledPlugins, EnabledMcpServers: c.EnabledMcpServers,
		CommandAllowlist: c.CommandAllowlist, CommandDenylist: deny,
		MaxRetries: c.MaxRetries, RetryBackoffSecs: c.RetryBackoffSecs, ResumeSessions: c.ResumeSessions,
		SubtasksEnabled: c.SubtasksEnabled, MaxSubtasks: c.MaxSubtasks, MaxCostUsd: c.MaxCostUsd,
		Priority: c.Priority, Effort: c.Effort, PermissionMode: c.PermissionMode,
		FallbackProviderConfigIds: c.FallbackProviderConfigIds, EscalationLadder: c.EscalationLadder,
		CrossRepoSubtasksEnabled: c.CrossRepoSubtasksEnabled, ReviewFanoutEnabled: c.ReviewFanoutEnabled,
		ReviewFanoutMinLines: c.ReviewFanoutMinLines, ReviewFanoutMinFiles: c.ReviewFanoutMinFiles,
		ID: c.ID,
	}
}

func TestAgents_CommandListsRejectedOnRestoreAndExperiment(t *testing.T) {
	r, q := setupAgentsRouter(t)
	pc := mkProviderConfig(t, q)
	id := createAgentV(t, r, pc)
	putJSON(t, r, "/agents/"+id, agentBody(pc, "a", "p2", nil)) // v2
	for _, bad := range []string{`"curl *"`, `[1]`, `[""]`, `{}`} {
		snap := `{"system_prompt":"old","provider_config_id":"` + pc + `","command_denylist":` + bad + `}`
		v, err := q.CreateAgentConfigVersion(context.Background(), gen.CreateAgentConfigVersionParams{
			ID: uuid.NewString(), AgentConfigID: id, Snapshot: snap,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := postJSON(t, r, "/agents/"+id+"/versions/"+itoa(int(v.Version))+"/restore", map[string]any{})
		if w.Code != 400 || !strings.Contains(w.Body.String(), "command_denylist") {
			t.Errorf("restore %s: %d %s", bad, w.Code, w.Body)
		}
	}
	for _, bad := range []any{"curl *", []any{1}, []any{""}} {
		body := candidateBody(pc, "p9", 50)
		body["candidate"].(map[string]any)["command_allowlist"] = bad
		w := postJSON(t, r, "/agents/"+id+"/experiments", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "command_allowlist") {
			t.Errorf("experiment %v: %d %s", bad, w.Code, w.Body)
		}
	}
}
