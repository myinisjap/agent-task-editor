package providers

import (
	"bufio"
	"fmt"
	"os"
	"strings"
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
	if usage == nil || usage.InputTokens != 1300 || usage.OutputTokens != 200 || usage.CachedInputTokens != 300 {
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
	if ev.Usage == nil || ev.Usage.InputTokens != 7 || ev.Usage.CachedInputTokens != 2 {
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

func TestClassifyAgyNestedResult(t *testing.T) {
	ev := classifyAgyJSON(`{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"done\nOUTCOME: success","duration_seconds":3,"num_turns":2,"usage":{"input_tokens":100,"output_tokens":20,"thinking_tokens":5,"cache_read_tokens":40,"total_tokens":165},"finished_reason":"stop"}}`)
	if !ev.IsResult || ev.SessionID != "c1" || ev.Status != "SUCCESS" || ev.Outcome != "success" {
		t.Fatalf("got %+v", ev)
	}
	if ev.Usage == nil || ev.Usage.InputTokens != 140 || ev.Usage.OutputTokens != 20 || ev.Usage.CachedInputTokens != 40 {
		t.Fatalf("usage = %+v", ev.Usage)
	}
}

func TestClassifyAgyNestedResultError(t *testing.T) {
	ev := classifyAgyJSON(`{"event":"result","result":{"status":"ERROR","error":"boom","finished_reason":"error"}}`)
	if ev.Status != "ERROR" {
		t.Fatalf("got %+v", ev)
	}
	ev = classifyAgyJSON(`{"event":"result","result":{"status":"ERROR","error":{"message":"x"}}}`)
	if ev.Status != "ERROR" {
		t.Fatalf("got %+v", ev)
	}
}

func TestClassifyAgyNestedStepUpdate(t *testing.T) {
	ev := classifyAgyJSON(`{"event":"step_update","step_update":{"step_type":"run_command","status":"DONE","step_index":3}}`)
	if !ev.ToolStep || ev.StepKey != "3" {
		t.Fatalf("got %+v", ev)
	}
	ev = classifyAgyJSON(`{"event":"step_update","step_update":{"step_type":"planner_response","status":"DONE","text":"ok OUTCOME: success"}}`)
	if ev.ToolStep || ev.Outcome != "success" {
		t.Fatalf("got %+v", ev)
	}
}

func TestClassifyAgyFlatResultStringKey(t *testing.T) {
	ev := classifyAgyJSON(`{"type":"result","result":"hello OUTCOME: failure","status":"SUCCESS"}`)
	if !ev.IsResult || ev.Status != "SUCCESS" {
		t.Fatalf("got %+v", ev)
	}
}

func TestClassifyAgyJSON_LiveCapture(t *testing.T) {
	f, err := os.Open("testdata/agy_live.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var (
		sid, outcome string
		steps        int
		seen         = map[string]bool{}
		stepUsage    agyStepUsage
		result       agyEvent
	)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ev := classifyAgyJSON(sc.Text())
		if ev.SessionID != "" {
			sid = ev.SessionID
		}
		if ev.ToolStep && !seen[ev.StepKey] {
			seen[ev.StepKey] = true
			steps++
		}
		if ev.StepUsage != nil {
			stepUsage.add(ev.StepUsage)
		}
		if ev.Outcome != "" {
			outcome = ev.Outcome
		}
		if ev.IsResult {
			result = ev
		}
	}
	if sid != "4517886c-2b2a-4a75-ae55-1dfc7a689bb9" || outcome != "success" {
		t.Errorf("sid=%q outcome=%q", sid, outcome)
	}
	// Only the DONE tool step counts: not user_input, agent_response,
	// system_message, nor the ACTIVE tool update.
	if steps != 1 {
		t.Errorf("steps = %d, want 1", steps)
	}
	// Per-step usage: cache_read is added to input; thinking is already in output.
	if !stepUsage.seen || stepUsage.sum.InputTokens != 20159 || stepUsage.sum.OutputTokens != 269 || stepUsage.sum.CachedInputTokens != 7934 {
		t.Errorf("stepUsage = %+v", stepUsage)
	}
	if result.Status != "SUCCESS" || result.Usage == nil || result.Usage.OutputTokens != 269 || result.Usage.InputTokens != 20159 || result.Usage.CachedInputTokens != 7934 || *result.Usage != stepUsage.sum {
		t.Errorf("result = %+v", result)
	}
}

func TestParseAntigravityModels_Live(t *testing.T) {
	data := `{"conversation_id":"","status":"SUCCESS","response":"a\tA\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0},"command":{"name":"models","data":{"models":[{"id":"gemini-4-hydrogen-high","label":"Gemini 4 Hydrogen (High)"},{"id":"gemini-4-hydrogen-xhigh","label":"Gemini 4 Hydrogen (XHigh)"},{"id":"gemini-4-hydrogen-medium","label":"M"},{"id":"gemini-4-hydrogen-low","label":"L"}]}}}`
	models, def, err := parseAntigravityModels([]byte(data))
	if err != nil || len(models) != 4 || def != "gemini-4-hydrogen-high" || models[3] != "gemini-4-hydrogen-low" {
		t.Errorf("models=%v def=%q err=%v", models, def, err)
	}
}

func TestAgyUsage_MockGeminiCounts(t *testing.T) {
	ev := classifyAgyJSON(`{"event":"result","result":{"status":"SUCCESS","usage":{"input_tokens":600,"cache_read_tokens":400,"output_tokens":15,"thinking_tokens":5,"total_tokens":615}}}`)
	if ev.Usage == nil || ev.Usage.InputTokens != 1000 || ev.Usage.CachedInputTokens != 400 || ev.Usage.OutputTokens != 15 {
		t.Fatalf("usage = %+v", ev.Usage)
	}
}

func TestClassifyAgyJSON_ErrorMessageStep(t *testing.T) {
	base := `{"event":"step_update","step_update":{"conversation_id":"74677849-abcd","step_index":23,"state":"DONE","step_type":"error_message","duration_seconds":0%s}}`
	ev := classifyAgyJSON(fmt.Sprintf(base, ""))
	if ev.ToolStep || ev.StepKey != "" || ev.Entry.Type != agent.LogSystem || ev.SessionID != "74677849-abcd" || ev.Class != agent.ClassNone {
		t.Errorf("ev = %+v", ev)
	}
	if ev.Entry.Content != "agy reported an error and continued (step 23, no detail given)" {
		t.Errorf("content = %q", ev.Entry.Content)
	}
	ev = classifyAgyJSON(fmt.Sprintf(base, `,"message":"You have exhausted your quota on this model."`))
	if ev.ToolStep || !strings.Contains(ev.Entry.Content, "You have exhausted your quota") || strings.Contains(ev.Entry.Content, "no detail given") || ev.Class != agent.ClassRateLimit {
		t.Errorf("ev = %+v", ev)
	}
}
