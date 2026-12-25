package providers

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// agyEvent is one parsed line of `agy -p --output-format stream-json`.
//
// The result event shape (nested under "result") was seen in agy 1.5.22 pre-auth
// runs; step_update nesting is inferred from the binary, so both flat and
// nested forms are accepted. Shapes come from the agy CHANGELOG: NDJSON with a
// typed `init`, `step_update` with a closed-vocabulary `step_type`, and a
// terminal `result` with `status` (SUCCESS|ERROR), `finished_reason` and a
// usage object. The parser probes several spellings and never fails: unknown
// event types, fields, bad JSON and non-JSON lines are kept as stdout entries.
type agyEvent struct {
	Entry agent.LogEntry
	// IsJSON is true when the line parsed as a JSON object (any type).
	IsJSON bool
	// SessionID is the conversation id carried by init (top-level conversation_id, verified on agy 1.6.3), result (nested) and, as a fallback, step_update.conversation_id.
	SessionID string
	// Model is the model the CLI reports using, when it says so (agy 1.6.3 reports init.model; 1.5.21 had none).
	Model string
	// ToolStep marks a step_update that counts toward the max_turns cap.
	// Rule (the vocabulary is unverified): any step_update whose step_type is
	// not a known non-tool type (see agyNonToolSteps) counts once it is
	// complete; a step with no status field is treated as complete.
	// error_message steps are handled separately: logged as system, never a turn.
	ToolStep bool
	// StepKey identifies the step (step id/index) so repeated updates of the
	// same step are counted once; "" when the event carries none.
	StepKey string
	// Usage is non-nil on the terminal result event when it carries tokens.
	Usage *runUsage
	// StepUsage is the per-step usage of a DONE agent_response step. result.usage is
	// cumulative across a resumed conversation, so the runner prefers the sum of
	// step usages seen in this process and falls back to result.usage.
	StepUsage *runUsage
	// UsageKey identifies the agent_response step carrying StepUsage so a
	// repeated DONE update for the same step is not counted twice. Separate
	// from StepKey, which counts tool turns.
	UsageKey string
	// Outcome is "success"/"failure" parsed from OUTCOME text in agent prose.
	Outcome string
	// Class is a failure classification of an error-bearing event.
	Class agent.Classification
	// IsResult marks the terminal result event.
	IsResult       bool
	Status         string // result.status, upper-cased
	FinishedReason string // result.finished_reason, lower-cased
}

// agyNonToolSteps are step_type values (lower-cased) known to be model prose
// or bookkeeping rather than a tool action. Everything else counts as a tool
// step. Tool steps are step_type "tool" with state ACTIVE/DONE/ERROR (verified on agy 1.6.3); this map is defensive.
var agyNonToolSteps = map[string]bool{
	"planner_response":     true,
	"agent_response":       true,
	"system_message":       true,
	"user_input":           true,
	"thinking":             true,
	"thought":              true,
	"text":                 true,
	"assistant_message":    true,
	"model_response":       true,
	"checkpoint":           true,
	"ephemeral_message":    true,
	"conversation_history": true,
}

var agySessionKeys = []string{"conversation_id", "conversationId", "session_id", "sessionId", "id"}
var agyTextKeys = []string{"text_delta", "text", "content", "message", "response", "output", "summary"}

func agyString(m map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

func agyInt(raw json.RawMessage) int64 {
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return int64(n)
	}
	return 0
}

// agyPayload returns the inner object when m[typ] (or, for step_update, a
// "step"/"stepUpdate" fallback) is a JSON object; otherwise the flat map m.
func agyPayload(m map[string]json.RawMessage, typ string) map[string]json.RawMessage {
	keys := []string{typ}
	if typ == "step_update" {
		keys = append(keys, "stepUpdate", "step")
	}
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var inner map[string]json.RawMessage
		if json.Unmarshal(raw, &inner) == nil && inner != nil {
			return inner
		}
	}
	return m
}

func agyUsage(m map[string]json.RawMessage) *runUsage {
	var um map[string]json.RawMessage
	for _, k := range []string{"usage", "token_usage", "tokenUsage"} {
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &um) == nil && um != nil {
			break
		}
	}
	if um == nil {
		return nil
	}
	pick := func(keys ...string) int64 {
		for _, k := range keys {
			if raw, ok := um[k]; ok {
				if n := agyInt(raw); n != 0 {
					return n
				}
			}
		}
		return 0
	}
	in := pick("input_tokens", "inputTokens", "prompt_tokens")
	out := pick("output_tokens", "outputTokens", "completion_tokens")
	cached := pick("cache_read_tokens", "cacheReadTokens", "cached_tokens")
	// Verified (docs/spikes/agy-live-output.md; agy 1.5.22/1.6.3 against a mock
	// Gemini endpoint): agy reports cache_read_tokens separately from, not inside,
	// input_tokens, so add them to satisfy the "cached is a subset of input"
	// contract of estimateCachedCostUSD. output_tokens already includes
	// thinking_tokens, so thinking is not added again.
	u := &runUsage{InputTokens: in + cached, OutputTokens: out, CachedInputTokens: cached}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedInputTokens == 0 {
		return nil
	}
	return u
}

// classifyAgyJSON parses one stdout line. It never fails.
func agyErrorText(m map[string]json.RawMessage) string {
	raw, ok := m["error"]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func classifyAgyJSON(line string) agyEvent {
	now := time.Now()
	raw := agyEvent{Entry: agent.LogEntry{Type: agent.LogStdout, Content: line, At: now}}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &m); err != nil || m == nil {
		return raw // non-JSON noise (e.g. an AGY_ERROR line): caller sniffs it
	}
	raw.IsJSON = true

	typ := strings.ToLower(agyString(m, "type", "event"))
	outer := m
	if typ != "error" {
		m = agyPayload(m, typ)
	}
	switch typ {
	case "init":
		raw.Entry.Type = agent.LogSystem
		// agy 1.6.3 puts conversation_id at the top level, next to the nested
		// init object; flat shapes carry it in the payload itself.
		raw.SessionID = agyString(outer, "conversation_id", "conversationId", "session_id", "sessionId")
		if raw.SessionID == "" {
			raw.SessionID = agyString(m, agySessionKeys...)
		}
		raw.Model = agyString(m, "model", "model_name")
		if raw.Model == "" {
			raw.Model = agyString(outer, "model", "model_name")
		}
	case "step_update":
		// Fallback id source; never a bare "id" (that is the step id).
		raw.SessionID = agyString(outer, "conversation_id", "conversationId")
		if raw.SessionID == "" {
			raw.SessionID = agyString(m, "conversation_id", "conversationId")
		}
		stepType := strings.ToLower(agyString(m, "step_type", "stepType"))
		status := strings.ToUpper(agyString(m, "state", "status", "step_status"))
		done := true
		if status != "" {
			switch {
			case strings.Contains(status, "DONE"), strings.Contains(status, "COMPLETE"),
				strings.Contains(status, "SUCCESS"), strings.Contains(status, "FINISH"),
				strings.Contains(status, "ERROR"), strings.Contains(status, "FAIL"):
			default:
				done = false
			}
		}
		text := agyString(m, agyTextKeys...)
		if done && stepType == "agent_response" {
			raw.StepUsage = agyUsage(m)
			raw.UsageKey = agyStepKey(m)
		}
		if stepType == "error_message" {
			// agy reporting an error it recovered from: a readable system
			// entry, never a turn (whatever the state).
			detail := agyString(m, "text", "message", "content", "error")
			if detail == "" {
				detail = strings.TrimSpace(agyErrorText(m))
			}
			raw.Entry.Type = agent.LogSystem
			raw.Entry.Content = agyErrorStepMessage(agyStepKey(m), detail)
			if detail != "" {
				raw.Class = agent.ClassifyLine(detail)
			}
			return raw
		}
		if stepType == "" || agyNonToolSteps[stepType] {
			if text != "" {
				raw.Entry.Content = text
			}
			if done {
				raw.Outcome = extractOutcome(text)
			}
			return raw
		}
		raw.Entry.Type = agent.LogToolCall
		if done {
			raw.Entry.Type = agent.LogToolResult
			raw.ToolStep = true
			raw.StepKey = agyStepKey(m)
		}
		if strings.Contains(status, "ERROR") || strings.Contains(status, "FAIL") {
			raw.Class = agent.ClassifyLine(text)
		}
	case "result":
		raw.IsResult = true
		raw.Entry.Type = agent.LogSystem
		raw.Status = strings.ToUpper(agyString(m, "status"))
		raw.FinishedReason = strings.ToLower(agyString(m, "finished_reason", "finishedReason"))
		raw.SessionID = agyString(m, "conversation_id", "conversationId", "session_id", "sessionId")
		if raw.SessionID == "" {
			raw.SessionID = agyString(outer, "conversation_id", "conversationId", "session_id", "sessionId")
		}
		raw.Model = agyString(m, "model", "model_name")
		raw.Usage = agyUsage(m)
		raw.Outcome = extractOutcome(agyString(m, agyTextKeys...))
		if raw.Status == "ERROR" || (raw.FinishedReason != "" && raw.FinishedReason != "stop" && raw.FinishedReason != "completed") {
			raw.Class = agent.ClassifyLine(agyString(m, agyTextKeys...) + " " + agyErrorText(m))
		}
	case "error":
		raw.Entry.Type = agent.LogSystem
		raw.Class = agent.ClassifyLine(agyString(m, agyTextKeys...) + " " + agyString(m, "error"))
	default:
		// Unknown event type: keep verbatim as stdout, never fatal.
	}
	return raw
}

// agyStepUsage accumulates per-step usage for one process run.
type agyStepUsage struct {
	seen bool
	sum  runUsage
}

func (a *agyStepUsage) add(u *runUsage) {
	a.seen = true
	a.sum.InputTokens += u.InputTokens
	a.sum.OutputTokens += u.OutputTokens
	a.sum.CachedInputTokens += u.CachedInputTokens
}

// agyErrorStepMessage renders an error_message step as plain words.
func agyErrorStepMessage(step, detail string) string {
	msg := "agy reported an error and continued"
	if step != "" {
		if detail == "" {
			return msg + " (step " + step + ", no detail given)"
		}
		return msg + " (step " + step + "): " + detail
	}
	if detail == "" {
		return msg + " (no detail given)"
	}
	return msg + ": " + detail
}

// agyStepKey returns the step id/index of a step_update payload, or "".
func agyStepKey(m map[string]json.RawMessage) string {
	k := agyString(m, "step_id", "stepId", "step_index", "id")
	if k == "" {
		if r, ok := m["step_index"]; ok {
			k = string(r)
		}
	}
	return k
}
