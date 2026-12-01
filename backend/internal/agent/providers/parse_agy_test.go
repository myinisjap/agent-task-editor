package providers

import (
	"bufio"
	"os"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func TestClassifyAgyJSON_Fixture(t *testing.T) {
	f, err := os.Open("testdata/agy_stream.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var (
		sid, outcome string
		steps        int
		seen         = map[string]bool{}
		usage        *runUsage
		result       agyEvent
	)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ev := classifyAgyJSON(sc.Text())
		if !ev.IsJSON {
			t.Errorf("fixture line not JSON: %s", sc.Text())
		}
		if ev.SessionID != "" {
			sid = ev.SessionID
		}
		if ev.ToolStep && !seen[ev.StepKey] {
			seen[ev.StepKey] = true
			steps++
		}
		if ev.Outcome != "" {
			outcome = ev.Outcome
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
		if ev.IsResult {
			result = ev
		}
	}
	if sid != "conv-123" || outcome != "success" || steps != 2 {
		t.Errorf("sid=%q outcome=%q steps=%d", sid, outcome, steps)
	}
	if usage == nil || usage.InputTokens != 1000 || usage.OutputTokens != 200 || usage.CachedInputTokens != 300 {
		t.Errorf("usage = %+v", usage)
	}
	if result.Status != "SUCCESS" {
		t.Errorf("status = %q", result.Status)
	}
}

func TestClassifyAgyJSON_Defensive(t *testing.T) {
	for _, line := range []string{"garbage", "{bad", `{"type":"brand_new"}`, `[1,2]`, `null`, `{"type":5}`} {
		ev := classifyAgyJSON(line)
		if ev.Entry.Type != agent.LogStdout || ev.Entry.Content != line || ev.ToolStep || ev.IsResult {
			t.Errorf("line %q: unexpected %+v", line, ev)
		}
	}
	if classifyAgyJSON("AGY_ERROR: boom").IsJSON {
		t.Error("non-JSON flagged as JSON")
	}
}

func TestClassifyAgyJSON_ErrorResultAndCamelCase(t *testing.T) {
	ev := classifyAgyJSON(`{"type":"result","status":"ERROR","finished_reason":"error","message":"You have exhausted your quota on this model.","usage":{"inputTokens":5,"outputTokens":6,"cacheReadTokens":2}}`)
	if !ev.IsResult || ev.Status != "ERROR" || ev.Class != agent.ClassRateLimit {
		t.Errorf("ev = %+v", ev)
	}
	if ev.Usage == nil || ev.Usage.InputTokens != 5 || ev.Usage.CachedInputTokens != 2 {
		t.Errorf("usage = %+v", ev.Usage)
	}
}

func TestClassifyAgyJSON_StepRules(t *testing.T) {
	if ev := classifyAgyJSON(`{"type":"step_update","step_type":"mcp_tool","status":"RUNNING"}`); ev.ToolStep || ev.Entry.Type != agent.LogToolCall {
		t.Errorf("in-progress step counted: %+v", ev)
	}
	if ev := classifyAgyJSON(`{"type":"step_update","step_type":"view_file"}`); !ev.ToolStep {
		t.Errorf("status-less unknown step should count: %+v", ev)
	}
	if ev := classifyAgyJSON(`{"type":"step_update","step_type":"thinking","status":"DONE"}`); ev.ToolStep {
		t.Errorf("thinking counted: %+v", ev)
	}
}
