package providers

import (
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// TestClassifyStreamJSON_ResultUsage verifies that a "result" message
// containing both a usage object and total_cost_usd is parsed into a
// runUsage with the expected fields, and that the outcome is still parsed
// correctly from the accompanying OUTCOME marker.
func TestClassifyStreamJSON_ResultUsage(t *testing.T) {
	line := `{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":123,"output_tokens":456,"cache_creation_input_tokens":0,"cache_read_input_tokens":0},"total_cost_usd":0.0789,"duration_ms":1500}`

	ev := classifyStreamJSON(line)

	if ev.Entry.Type != agent.LogSystem {
		t.Errorf("want LogSystem entry, got %v", ev.Entry.Type)
	}
	if ev.Outcome != "success" {
		t.Errorf("want outcome=success, got %q", ev.Outcome)
	}
	if ev.Usage == nil {
		t.Fatalf("want non-nil usage, got nil")
	}
	if ev.Usage.InputTokens != 123 {
		t.Errorf("want InputTokens=123, got %d", ev.Usage.InputTokens)
	}
	if ev.Usage.OutputTokens != 456 {
		t.Errorf("want OutputTokens=456, got %d", ev.Usage.OutputTokens)
	}
	if ev.Usage.CostUSD != 0.0789 {
		t.Errorf("want CostUSD=0.0789, got %v", ev.Usage.CostUSD)
	}
}

// TestClassifyStreamJSON_ResultUsage_CacheTokensParsed verifies the claude/
// qwen stream-json "result" envelope's cache_creation_input_tokens/
// cache_read_input_tokens are parsed into runUsage's own
// CacheCreationInputTokens/CacheReadInputTokens fields (see
// extractResultUsage) rather than silently dropped. This used to be a
// documented gap (#251 §3 / "CacheTokensNotYetParsed") — see applyUsage,
// which now folds these into the persisted/displayed InputTokens count so
// the recorded token breakdown reflects everything the run actually
// consumed, even though CostUSD here is still always the CLI's own
// authoritative total_cost_usd (never re-estimated from these fields).
func TestClassifyStreamJSON_ResultUsage_CacheTokensParsed(t *testing.T) {
	// Real capture shape (see TestClassifyStreamJSON_ResultUsage's line):
	// cache_creation_input_tokens/cache_read_input_tokens sit alongside
	// input_tokens/output_tokens in the usage object.
	line := `{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":123,"output_tokens":456,"cache_creation_input_tokens":789,"cache_read_input_tokens":1011},"total_cost_usd":0.0789,"duration_ms":1500}`

	ev := classifyStreamJSON(line)

	if ev.Usage == nil {
		t.Fatalf("want non-nil usage, got nil")
	}
	if ev.Usage.InputTokens != 123 || ev.Usage.OutputTokens != 456 || ev.Usage.CostUSD != 0.0789 {
		t.Errorf("unexpected parsed usage: %+v", ev.Usage)
	}
	if ev.Usage.CacheCreationInputTokens != 789 {
		t.Errorf("want CacheCreationInputTokens=789, got %d", ev.Usage.CacheCreationInputTokens)
	}
	if ev.Usage.CacheReadInputTokens != 1011 {
		t.Errorf("want CacheReadInputTokens=1011, got %d", ev.Usage.CacheReadInputTokens)
	}
}

// TestClassifyStreamJSON_ResultNoUsage verifies a "result" message with no
// usage/total_cost_usd fields (e.g. an older CLI version) returns a nil
// usage rather than a zero-valued struct, so callers don't overwrite a
// previously-seen usage with zeros.
func TestClassifyStreamJSON_ResultNoUsage(t *testing.T) {
	line := `{"type":"result","subtype":"success","result":"OUTCOME: success"}`

	ev := classifyStreamJSON(line)

	if ev.Outcome != "success" {
		t.Errorf("want outcome=success, got %q", ev.Outcome)
	}
	if ev.Usage != nil {
		t.Errorf("want nil usage, got %+v", ev.Usage)
	}
}

// TestClassifyStreamJSON_NonResultMessagesReturnNilUsage verifies that
// message types other than "result"/"assistant" never populate usage, and
// that an "assistant" message with no usage block also stays nil (see
// TestClassifyStreamJSON_AssistantUsage for the case where it does carry one).
func TestClassifyStreamJSON_NonResultMessagesReturnNilUsage(t *testing.T) {
	for _, line := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"tool_use"}`,
		`{"type":"tool_result"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result"}]}}`,
	} {
		ev := classifyStreamJSON(line)
		if ev.Usage != nil {
			t.Errorf("line %q: want nil usage, got %+v", line, ev.Usage)
		}
	}
}

// TestClassifyStreamJSON_AssistantUsage verifies an "assistant" message
// carrying a usage block is parsed into a per-turn (not cumulative) runUsage,
// with cache read/creation tokens kept in their own fields rather than
// folded into InputTokens (see extractAssistantUsage's doc comment — they're
// priced at their own, much lower/higher, rates by the cost watchdog) and
// IsResult left false so callers know to sum rather than replace their
// running total. Unlike a "result" message, CostUSD is always zero here — the
// CLI never reports cost per-message.
func TestClassifyStreamJSON_AssistantUsage(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","usage":{"input_tokens":100,"output_tokens":50,"cache_creation_input_tokens":20,"cache_read_input_tokens":30},"content":[{"type":"text","text":"working"}]}}`

	ev := classifyStreamJSON(line)

	if ev.Usage == nil {
		t.Fatalf("want non-nil usage, got nil")
	}
	if ev.IsResult {
		t.Error("want IsResult=false for an assistant message")
	}
	if ev.Usage.InputTokens != 100 {
		t.Errorf("want InputTokens=100 (cache tokens kept separate), got %d", ev.Usage.InputTokens)
	}
	if ev.Usage.OutputTokens != 50 {
		t.Errorf("want OutputTokens=50, got %d", ev.Usage.OutputTokens)
	}
	if ev.Usage.CacheCreationInputTokens != 20 {
		t.Errorf("want CacheCreationInputTokens=20, got %d", ev.Usage.CacheCreationInputTokens)
	}
	if ev.Usage.CacheReadInputTokens != 30 {
		t.Errorf("want CacheReadInputTokens=30, got %d", ev.Usage.CacheReadInputTokens)
	}
	if ev.Usage.CostUSD != 0 {
		t.Errorf("want CostUSD=0 (assistant messages never carry cost), got %v", ev.Usage.CostUSD)
	}
}

// TestClassifyStreamJSON_ResultUsage_IsResultTrue verifies IsResult is set
// for "result" messages, distinguishing the authoritative-final-total meaning
// of Usage from an assistant message's per-turn-incremental meaning.
func TestClassifyStreamJSON_ResultUsage_IsResultTrue(t *testing.T) {
	line := `{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":123,"output_tokens":456},"total_cost_usd":0.05}`

	ev := classifyStreamJSON(line)

	if !ev.IsResult {
		t.Error("want IsResult=true for a result message")
	}
}

// TestClassifyStreamJSON_AssistantToolUse verifies that an assistant message
// carrying a tool_use block is classified as LogToolCall with the *raw* line
// preserved as Content, so the frontend can recover the tool name/input. Shape
// is the real Claude/qwen stream-json envelope from captured agent dumps.
func TestClassifyStreamJSON_AssistantToolUse(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01","name":"Read","input":{"file_path":"/repo/foo.tsx","offset":378,"limit":50}}]},"session_id":"s-1"}`

	ev := classifyStreamJSON(line)

	if ev.Entry.Type != agent.LogToolCall {
		t.Errorf("want LogToolCall entry, got %v", ev.Entry.Type)
	}
	if ev.Entry.Content != line {
		t.Errorf("want raw line preserved as Content, got %q", ev.Entry.Content)
	}
	if ev.SessionID != "s-1" {
		t.Errorf("want session s-1, got %q", ev.SessionID)
	}
}

// TestClassifyStreamJSON_AssistantText verifies a text-only assistant message is
// classified as LogStdout with the *raw* line preserved — display shaping
// (extracting the text) is the frontend's job, so the backend no longer
// flattens it.
func TestClassifyStreamJSON_AssistantText(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working on it"}]}}`

	ev := classifyStreamJSON(line)

	if ev.Entry.Type != agent.LogStdout {
		t.Errorf("want LogStdout entry, got %v", ev.Entry.Type)
	}
	if ev.Entry.Content != line {
		t.Errorf("want raw line preserved as Content, got %q", ev.Entry.Content)
	}
}

// TestClassifyStreamJSON_SessionID verifies the session id is extracted from
// any stream-json envelope carrying one, and is empty otherwise.
func TestClassifyStreamJSON_SessionID(t *testing.T) {
	cases := map[string]string{
		`{"type":"system","subtype":"init","session_id":"abc-123"}`:        "abc-123",
		`{"type":"result","subtype":"success","session_id":"abc-123"}`:     "abc-123",
		`{"type":"assistant","message":{"content":[]},"session_id":"xyz"}`: "xyz",
		`{"type":"assistant","message":{"content":[]}}`:                    "",
		`not json at all`: "",
	}
	for line, want := range cases {
		ev := classifyStreamJSON(line)
		if ev.SessionID != want {
			t.Errorf("line %q: want session %q, got %q", line, want, ev.SessionID)
		}
	}
}

// TestIs429AndTransientWrappers verifies the thin bool wrappers the CLI
// providers use stay consistent with agent.ClassifyLine.
func TestIs429AndTransientWrappers(t *testing.T) {
	if !is429Line("HTTP 429 rate limit") {
		t.Error("is429Line should be true for a 429 line")
	}
	if is429Line("connection reset by peer") {
		t.Error("is429Line should be false for a transient line")
	}
	if !isTransientLine("connection reset by peer") {
		t.Error("isTransientLine should be true for a transient line")
	}
	if isTransientLine("HTTP 429 rate limit") {
		t.Error("isTransientLine should be false for a rate-limit line")
	}
	// An auth line is neither a 429 nor a transient signal at the provider
	// level — the pool escalates it separately via hasLoginError.
	if is429Line("Not logged in") || isTransientLine("Not logged in") {
		t.Error("auth line must not be classified as 429 or transient")
	}
}

// TestClassifyResultMessage verifies the structured stream-json "result"
// classification preferred by the claude/qwen providers.
func TestClassifyResultMessage(t *testing.T) {
	cases := []struct {
		name string
		line string
		want agent.Classification
	}{
		{
			name: "clean success",
			line: `{"type":"result","subtype":"success","result":"OUTCOME: success"}`,
			want: agent.ClassNone,
		},
		{
			name: "error_max_turns escalates to waiting_human, not a genuine failure",
			line: `{"type":"result","subtype":"error_max_turns","is_error":true,"result":"reached max turns"}`,
			want: agent.ClassMaxTurns,
		},
		{
			// A result that hit the turn cap but ALSO carries a 429 must still
			// classify as rate limit — back off and retry against the retry
			// budget, don't escalate. The api_error_status check must be
			// evaluated before the error_max_turns subtype check.
			name: "error_max_turns with api_error_status 429 is still rate limit",
			line: `{"type":"result","subtype":"error_max_turns","is_error":true,"api_error_status":429,"result":"reached max turns"}`,
			want: agent.ClassRateLimit,
		},
		{
			name: "error with rate-limit text",
			line: `{"type":"result","subtype":"error","is_error":true,"result":"API error: 429 rate limit"}`,
			want: agent.ClassRateLimit,
		},
		{
			name: "error with transient text",
			line: `{"type":"result","subtype":"error","is_error":true,"result":"connection reset by peer"}`,
			want: agent.ClassTransient,
		},
		{
			name: "is_error flag without error subtype",
			line: `{"type":"result","subtype":"","is_error":true,"result":"upstream 503 service unavailable"}`,
			want: agent.ClassTransient,
		},
		{
			// The exact sample from the task: Claude's session-limit message
			// contains no "429"/"rate limit" substring in the text itself —
			// only the structured api_error_status field carries the 429.
			// classifyResultMessage must treat that field as authoritative.
			name: "session limit result with api_error_status 429",
			line: `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your session limit · resets 6pm (America/Chicago)"}`,
			want: agent.ClassRateLimit,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyStreamJSON(tc.line).Class
			if got != tc.want {
				t.Errorf("classifyStreamJSON(%q) classification = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

// TestClassifyStreamJSON_ErrorMaxTurnsOutcome verifies that error_max_turns
// no longer maps to outcome:"failure". That mapping used to make a max-turns
// result look like a normal completed+failure run (firing the workflow's
// failure edge and getting re-dispatched with a fresh turn budget) — it must
// now be signalled purely via Class (ClassMaxTurns) so the pool can escalate
// to waiting_human instead.
func TestClassifyStreamJSON_ErrorMaxTurnsOutcome(t *testing.T) {
	line := `{"type":"result","subtype":"error_max_turns","is_error":true,"result":"reached max turns"}`
	ev := classifyStreamJSON(line)
	if ev.Outcome != "" {
		t.Errorf("want empty outcome for error_max_turns, got %q", ev.Outcome)
	}
	if ev.Class != agent.ClassMaxTurns {
		t.Errorf("want Class=ClassMaxTurns, got %q", ev.Class)
	}
}

// TestClassifyStreamJSON_NonResultNoClassification verifies non-result message
// types never carry a failure classification (only the typed terminal result
// event does).
func TestClassifyStreamJSON_NonResultNoClassification(t *testing.T) {
	for _, line := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"connection reset"}]}}`,
		`{"type":"tool_use"}`,
		`{"type":"tool_result"}`,
		`not json at all`,
	} {
		if class := classifyStreamJSON(line).Class; class != agent.ClassNone {
			t.Errorf("line %q: want ClassNone, got %q", line, class)
		}
	}
}

// TestClassifyStreamJSON_Parsed verifies streamEvent.Parsed is true for every
// event type (including a "result" and an unrecognized type, both of which
// parsed successfully as JSON) and false only when the line isn't JSON at
// all. Callers (claude.go/qwen.go) use Parsed to scope agent.ClassifyLine's
// raw-line sniffing to lines that failed to parse — see issue #335.
func TestClassifyStreamJSON_Parsed(t *testing.T) {
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"assistant", `{"type":"assistant","message":{"content":[{"type":"text","text":"hello"}]}}`, true},
		{"tool_use", `{"type":"tool_use"}`, true},
		{"tool_result", `{"type":"tool_result"}`, true},
		{"user", `{"type":"user","message":{"role":"user","content":[]}}`, true},
		{"result success", `{"type":"result","subtype":"success","result":"OUTCOME: success"}`, true},
		{"result error", `{"type":"result","subtype":"error","is_error":true,"result":"boom"}`, true},
		{"unknown type", `{"type":"some_future_event"}`, true},
		{"not json at all", `not json at all`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyStreamJSON(tc.line).Parsed; got != tc.want {
				t.Errorf("classifyStreamJSON(%q).Parsed = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

// TestClassifyStreamJSON_ResultNumTurns verifies that num_turns on the
// terminal "result" envelope reaches runUsage.Turns, that a result carrying
// only num_turns (no usage/total_cost_usd) still yields a non-nil usage, and
// that a result with no num_turns leaves Turns at 0 ("not reported") rather
// than inventing a count.
func TestClassifyStreamJSON_ResultNumTurns(t *testing.T) {
	tests := []struct {
		name string
		line string
		want int64
	}{
		{
			name: "alongside usage and cost",
			line: `{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":123,"output_tokens":456},"total_cost_usd":0.0789,"num_turns":37}`,
			want: 37,
		},
		{
			name: "num_turns only",
			line: `{"type":"result","subtype":"success","result":"OUTCOME: success","num_turns":4}`,
			want: 4,
		},
		{
			name: "absent leaves zero",
			line: `{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":1,"output_tokens":2}}`,
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := classifyStreamJSON(tc.line)
			if ev.Usage == nil {
				t.Fatalf("want non-nil usage, got nil")
			}
			if ev.Usage.Turns != tc.want {
				t.Errorf("want Turns=%d, got %d", tc.want, ev.Usage.Turns)
			}
			// The turn count must reach the Result the pool persists.
			var res agent.Result
			applyUsage(&res, ev.Usage)
			if res.TurnsUsed != tc.want {
				t.Errorf("want Result.TurnsUsed=%d, got %d", tc.want, res.TurnsUsed)
			}
		})
	}
}

func TestClassifyStreamJSON_SubtypeSuccessIsNotOutcome(t *testing.T) {
	ev := classifyStreamJSON(`{"type":"result","subtype":"success","result":"Two tests still fail; I could not finish."}`)
	if ev.Outcome != "" || ev.ResultText == "" {
		t.Errorf("Outcome=%q ResultText=%q", ev.Outcome, ev.ResultText)
	}
	if ev := classifyStreamJSON(`{"type":"result","subtype":"error","result":"x"}`); ev.Outcome != "failure" {
		t.Errorf("subtype error Outcome=%q", ev.Outcome)
	}
}
