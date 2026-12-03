package providers

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// TestClassifyOpencodeJSON_SessionIDFromErrorEvent verifies that the
// top-level "sessionID" field is extracted from an "error" event, matching
// the shape observed live against opencode-ai v1.18.6 (see issue #281/#283):
//
//	{"type":"error","timestamp":...,"sessionID":"ses_...","error":{...}}
//
// "error" isn't one of the explicitly-handled types in classifyOpencodeJSON,
// so it falls through to the default branch; the session id must still be
// extracted there since the CLI stamps it on every event regardless of type.
func TestClassifyOpencodeJSON_SessionIDFromErrorEvent(t *testing.T) {
	line := `{"type":"error","timestamp":1234567890,"sessionID":"ses_05b608ca5ffeHrFbuP1WD9i4zS","error":{"name":"UnknownError"}}`

	entry, outcome, usage, sid, _, oe := classifyOpencodeJSON(line)

	if usage != nil {
		t.Errorf("want nil usage for error event, got %+v", usage)
	}
	if sid != "ses_05b608ca5ffeHrFbuP1WD9i4zS" {
		t.Errorf("want sessionID extracted, got %q", sid)
	}
	if outcome != "" {
		t.Errorf("want empty outcome for error event, got %q", outcome)
	}
	if entry.Type != agent.LogSystem {
		t.Errorf("want LogSystem entry for error event, got %v", entry.Type)
	}
	if oe == nil || oe.Class != agent.ClassGenuine {
		t.Errorf("want genuine opencodeError, got %+v", oe)
	}
}

// TestClassifyOpencodeJSON_TextEventCarriesSessionAndOutcome verifies a
// "text" event both extracts an OUTCOME marker (existing behavior) and the
// sessionID stamped on the same event.
func TestClassifyOpencodeJSON_TextEventCarriesSessionAndOutcome(t *testing.T) {
	line := `{"type":"text","sessionID":"ses_abc123","part":{"type":"text","text":"OUTCOME: success"}}`

	entry, outcome, usage, sid, _, _ := classifyOpencodeJSON(line)

	if outcome != "success" {
		t.Errorf("want outcome=success, got %q", outcome)
	}
	if usage != nil {
		t.Errorf("want nil usage for text event, got %+v", usage)
	}
	if sid != "ses_abc123" {
		t.Errorf("want sessionID=ses_abc123, got %q", sid)
	}
	if entry.Type != agent.LogStdout {
		t.Errorf("want LogStdout entry, got %v", entry.Type)
	}
	if entry.Content != "OUTCOME: success" {
		t.Errorf("want entry content to be part.text, got %q", entry.Content)
	}
}

// TestClassifyOpencodeJSON_StepFinishCarriesSessionID verifies session id
// extraction on a step_finish event, which drives an important system log
// line but not the outcome. This event carries neither cost nor tokens, so
// usage must stay nil (see extractOpencodeUsage's guard).
func TestClassifyOpencodeJSON_StepFinishCarriesSessionID(t *testing.T) {
	line := `{"type":"step_finish","sessionID":"ses_xyz789","part":{"reason":"stop"}}`

	entry, outcome, usage, sid, _, _ := classifyOpencodeJSON(line)

	if sid != "ses_xyz789" {
		t.Errorf("want sessionID=ses_xyz789, got %q", sid)
	}
	if outcome != "" {
		t.Errorf("want empty outcome for step_finish, got %q", outcome)
	}
	if usage != nil {
		t.Errorf("want nil usage when neither cost nor tokens present, got %+v", usage)
	}
	if entry.Type != agent.LogSystem {
		t.Errorf("want LogSystem entry, got %v", entry.Type)
	}
}

// TestClassifyOpencodeJSON_StepFinishCarriesUsage verifies that a
// step_finish event carrying "cost" and "tokens" (as opencode-ai v1.19.1
// emits) is parsed into a non-nil *runUsage with the expected fields.
func TestClassifyOpencodeJSON_StepFinishCarriesUsage(t *testing.T) {
	line := `{"type":"step_finish","sessionID":"ses_xyz789","part":{"reason":"stop","cost":0.042,"tokens":{"input":123,"output":456,"reasoning":0,"cache":{"read":0,"write":0}}}}`

	_, _, usage, _, _, _ := classifyOpencodeJSON(line)

	if usage == nil {
		t.Fatalf("want non-nil usage, got nil")
	}
	if usage.InputTokens != 123 {
		t.Errorf("InputTokens = %d, want 123", usage.InputTokens)
	}
	if usage.OutputTokens != 456 {
		t.Errorf("OutputTokens = %d, want 456", usage.OutputTokens)
	}
	if usage.CostUSD != 0.042 {
		t.Errorf("CostUSD = %v, want 0.042", usage.CostUSD)
	}
}

// TestClassifyOpencodeJSON_StepFinishCountsCacheTokensAsInput verifies that
// cache.read/cache.write on the "tokens" object are folded into
// InputTokens, so prompt-cache usage isn't silently dropped from the input
// token total (see extractOpencodeUsage).
func TestClassifyOpencodeJSON_StepFinishCountsCacheTokensAsInput(t *testing.T) {
	line := `{"type":"step_finish","sessionID":"ses_xyz789","part":{"reason":"stop","cost":0.01,"tokens":{"input":100,"output":50,"reasoning":0,"cache":{"read":30,"write":20}}}}`

	_, _, usage, _, _, _ := classifyOpencodeJSON(line)

	if usage == nil {
		t.Fatalf("want non-nil usage, got nil")
	}
	if usage.InputTokens != 150 {
		t.Errorf("InputTokens = %d, want 150 (100 input + 30 cache.read + 20 cache.write)", usage.InputTokens)
	}
	if usage.OutputTokens != 50 {
		t.Errorf("OutputTokens = %d, want 50", usage.OutputTokens)
	}
	if usage.CachedInputTokens != 30 {
		t.Errorf("CachedInputTokens = %d, want 30", usage.CachedInputTokens)
	}
}

// TestClassifyOpencodeJSON_StepFinishNoUsageFields verifies the nil-guard:
// a step_finish part lacking both "cost" and "tokens" must return nil usage
// rather than a spurious zero-valued *runUsage, matching
// extractResultUsage's equivalent guard in parse_streamjson.go.
func TestClassifyOpencodeJSON_StepFinishNoUsageFields(t *testing.T) {
	line := `{"type":"step_finish","sessionID":"ses_xyz789","part":{"reason":"tool_calls"}}`

	_, _, usage, _, _, _ := classifyOpencodeJSON(line)

	if usage != nil {
		t.Errorf("want nil usage when neither cost nor tokens present, got %+v", usage)
	}
}

// TestSumRunUsage verifies the accumulation helper used to sum opencode's
// per-step step_finish usage across a run: nil + b returns a copy of b (not
// a shared pointer), and a + b adds every field.
func TestSumRunUsage(t *testing.T) {
	b := &runUsage{InputTokens: 10, OutputTokens: 20, CachedInputTokens: 1, CostUSD: 0.01, Turns: 1}

	got := sumRunUsage(nil, b)
	if got == b {
		t.Errorf("want a copy of b, got the same pointer")
	}
	if *got != *b {
		t.Errorf("sumRunUsage(nil, b) = %+v, want a copy of %+v", got, b)
	}

	a := &runUsage{InputTokens: 100, OutputTokens: 200, CachedInputTokens: 5, CostUSD: 0.05, Turns: 2}
	sum := sumRunUsage(a, b)
	if sum.InputTokens != 110 || sum.OutputTokens != 220 || sum.CachedInputTokens != 6 || sum.Turns != 3 {
		t.Errorf("sumRunUsage(a, b) = %+v, want InputTokens=110 OutputTokens=220 CachedInputTokens=6 Turns=3", sum)
	}
	if diff := sum.CostUSD - 0.06; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("sumRunUsage(a, b).CostUSD = %v, want ~0.06", sum.CostUSD)
	}
}

// TestClassifyOpencodeJSON_NoSessionIDField verifies that a line lacking a
// sessionID field (or malformed JSON) degrades gracefully to an empty id
// rather than panicking or erroring.
func TestClassifyOpencodeJSON_NoSessionIDField(t *testing.T) {
	entry, outcome, usage, sid, parsedJSON, _ := classifyOpencodeJSON(`{"type":"tool_use"}`)
	if sid != "" {
		t.Errorf("want empty sessionID, got %q", sid)
	}
	if outcome != "" {
		t.Errorf("want empty outcome, got %q", outcome)
	}
	if usage != nil {
		t.Errorf("want nil usage, got %+v", usage)
	}
	if entry.Type != agent.LogToolCall {
		t.Errorf("want LogToolCall entry, got %v", entry.Type)
	}
	if !parsedJSON {
		t.Errorf("want parsedJSON=true for valid JSON, got false")
	}

	entry2, _, usage2, sid2, parsedJSON2, _ := classifyOpencodeJSON("not json")
	if sid2 != "" {
		t.Errorf("want empty sessionID for malformed json, got %q", sid2)
	}
	if usage2 != nil {
		t.Errorf("want nil usage for malformed json, got %+v", usage2)
	}
	if entry2.Type != agent.LogStdout {
		t.Errorf("want LogStdout fallback entry, got %v", entry2.Type)
	}
	if parsedJSON2 {
		t.Errorf("want parsedJSON=false for malformed json, got true")
	}
}

func opencodeErrLine(body string) string {
	return `{"type":"error","sessionID":"s","error":` + body + `}`
}

func TestClassifyOpencodeJSON_ErrorClasses(t *testing.T) {
	cases := []struct {
		name string
		body string
		want agent.Classification
	}{
		{"429", `{"name":"APIError","data":{"message":"slow down","statusCode":429,"responseHeaders":{"retry-after":"30"}}}`, agent.ClassRateLimit},
		{"401", `{"name":"APIError","data":{"message":"nope","statusCode":401}}`, agent.ClassAuth},
		{"provider auth", `{"name":"ProviderAuthError","data":{"providerID":"openai","message":"bad"}}`, agent.ClassAuth},
		{"503", `{"name":"APIError","data":{"message":"down","statusCode":503,"isRetryable":true}}`, agent.ClassTransient},
		{"400", `{"name":"APIError","data":{"message":"bad request","statusCode":400}}`, agent.ClassGenuine},
		{"overflow", `{"name":"ContextOverflowError","data":{"message":"too big"}}`, agent.ClassGenuine},
		{"flat 429", `{"name":"APIError","message":"x","statusCode":429}`, agent.ClassRateLimit},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			entry, _, _, _, parsed, oe := classifyOpencodeJSON(opencodeErrLine(c.body))
			if !parsed || oe == nil || oe.Class != c.want {
				t.Fatalf("oe = %+v, want class %v", oe, c.want)
			}
			if entry.Type != agent.LogSystem {
				t.Errorf("entry type = %v, want LogSystem", entry.Type)
			}
			if c.want == agent.ClassAuth && agent.ClassifyLine(entry.Content) != agent.ClassAuth {
				t.Errorf("auth log line %q does not classify as ClassAuth", entry.Content)
			}
		})
	}
}

func TestClassifyOpencodeJSON_Error429ResetAt(t *testing.T) {
	_, _, _, _, _, oe := classifyOpencodeJSON(opencodeErrLine(`{"name":"APIError","data":{"message":"x","statusCode":429,"responseHeaders":{"Retry-After":"30"}}}`))
	if d := time.Until(oe.ResetAt); d < 25*time.Second || d > 31*time.Second {
		t.Errorf("ResetAt in %v, want ~30s", d)
	}
	_, _, _, _, _, oe = classifyOpencodeJSON(opencodeErrLine(`{"name":"APIError","data":{"message":"x","statusCode":429}}`))
	if !oe.ResetAt.IsZero() {
		t.Errorf("ResetAt = %v, want zero", oe.ResetAt)
	}
}

func TestParseOpencodeResetAt(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		h    map[string]string
		want time.Time
	}{
		{"retry-after-ms", map[string]string{"retry-after-ms": "1500"}, now.Add(1500 * time.Millisecond)},
		{"retry-after secs case-insens", map[string]string{"Retry-After": "30"}, now.Add(30 * time.Second)},
		{"retry-after http-date", map[string]string{"retry-after": now.Add(time.Minute).Format(http.TimeFormat)}, now.Add(time.Minute)},
		{"anthropic rfc3339", map[string]string{"anthropic-ratelimit-requests-reset": "2030-01-01T00:05:00Z"}, now.Add(5 * time.Minute)},
		{"openai duration", map[string]string{"x-ratelimit-reset-requests": "6m0s"}, now.Add(6 * time.Minute)},
		{"epoch", map[string]string{"x-ratelimit-reset": "1893456060"}, time.Unix(1893456060, 0)},
		{"past ignored", map[string]string{"anthropic-ratelimit-requests-reset": "2020-01-01T00:00:00Z"}, time.Time{}},
		{"garbage", map[string]string{"retry-after": "soon"}, time.Time{}},
		{"none", nil, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseOpencodeResetAt(c.h, now); !got.Equal(c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestClassifyOpencodeJSON_ToolUseError(t *testing.T) {
	entry, _, _, _, _, _ := classifyOpencodeJSON(`{"type":"tool_use","part":{"tool":"bash","state":{"status":"error","error":"boom"}}}`)
	if entry.Type != agent.LogToolResult || !strings.Contains(entry.Content, "tool error: bash: boom") {
		t.Errorf("got %v %q", entry.Type, entry.Content)
	}
	entry, _, _, _, _, _ = classifyOpencodeJSON(`{"type":"tool_use","part":{"tool":"bash","state":{"status":"completed"}}}`)
	if entry.Type != agent.LogToolCall {
		t.Errorf("completed tool_use type = %v, want LogToolCall", entry.Type)
	}
}
