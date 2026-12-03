package providers

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// classifyCodexJSON parses one JSONL event from `codex exec --json`. Codex's
// event schema (confirmed against codex-rs/exec/src/exec_events.rs upstream
// and a live invocation) is:
//
//	{"type":"thread.started","thread_id":"..."}
//	{"type":"turn.started"}
//	{"type":"turn.completed","usage":{"input_tokens":...,"cached_input_tokens":...,"output_tokens":...,"reasoning_output_tokens":...}}
//	{"type":"turn.failed","error":{"message":"..."}}
//	{"type":"item.started","item":{"id":"...","type":"agent_message"|"reasoning"|"command_execution"|"file_change"|"mcp_tool_call"|"web_search"|"todo_list"|"error",...}}
//	{"type":"item.updated","item":{...}}
//	{"type":"item.completed","item":{...}}
//	{"type":"error","message":"..."}
//
// This is a completely different vendor/schema from claude/qwen's
// stream formats, so it is parsed independently.
//
// Returns the log entry, an optional outcome ("success"/"failure") parsed
// from an OUTCOME marker in the final agent_message item's text (Codex's
// JSON has no separate free-text summary field, so the terminal
// agent_message item.completed is scanned the same way claude/qwen scan
// their "result" message text), token usage (non-nil only for
// "turn.completed", which carries input/output token counts but no
// total-cost figure — CodexRunner.Run prices these tokens via
// applyUsageWithCost against the pricing table (DB-backed with a hardcoded
// fallback, see providers/pricing.go), setting CostUSD to an estimate and
// CostUnknown when the configured model isn't in the table), a failure
// Classification derived from "turn.failed"/"error" events, the
// session/thread_id carried on "thread.started", and parsedJSON — true when
// the line was valid JSON matching the codex envelope (any type, including
// unrecognized), false only when json.Unmarshal failed. Callers use
// parsedJSON the same way providers/parse_streamjson.go's streamEvent.Parsed
// is used: to scope agent.ClassifyLine's raw-line sniffing to lines that
// never parsed as JSON, since a parsed event's Content is the agent's own
// prose/tool output and has already been classified (or deliberately left
// ClassNone) by this typed path — see issue #335.
func classifyCodexJSON(line string) (agent.LogEntry, string, *runUsage, agent.Classification, string, bool) {
	var envelope struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
		Usage    struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
			OutputTokens      int64 `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string             `json:"message"`
		Item    *codexItemEnvelope `json:"item"`
	}
	if err := json.Unmarshal([]byte(line), &envelope); err != nil {
		// Codex interleaves plain-text diagnostic lines (e.g. Rust `tracing`
		// ERROR logs) with the JSONL event stream on stdout; these aren't
		// events, just raw log noise worth keeping for debuggability.
		return agent.LogEntry{Type: agent.LogStdout, Content: line, At: time.Now()}, "", nil, agent.ClassNone, "", false
	}

	switch envelope.Type {
	case "thread.started":
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", nil, agent.ClassNone, envelope.ThreadID, true
	case "turn.started":
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", nil, agent.ClassNone, "", true
	case "turn.completed":
		usage := &runUsage{InputTokens: envelope.Usage.InputTokens, CachedInputTokens: envelope.Usage.CachedInputTokens, OutputTokens: envelope.Usage.OutputTokens}
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", usage, agent.ClassNone, "", true
	case "turn.failed":
		msg := ""
		if envelope.Error != nil {
			msg = envelope.Error.Message
		}
		class := agent.ClassifyLine(msg)
		if class == agent.ClassNone {
			class = agent.ClassGenuine
		}
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "failure", nil, class, "", true
	case "item.started", "item.updated":
		entry, outcome, usage, class, sid := classifyCodexItem(envelope.Item, line, false)
		return entry, outcome, usage, class, sid, true
	case "item.completed":
		entry, outcome, usage, class, sid := classifyCodexItem(envelope.Item, line, true)
		return entry, outcome, usage, class, sid, true
	case "error":
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", nil, agent.ClassifyLine(envelope.Message), "", true
	default:
		return agent.LogEntry{Type: agent.LogStdout, Content: line, At: time.Now()}, "", nil, agent.ClassNone, "", true
	}
}

// codexItemEnvelope is the shape of the "item" field on item.started/
// item.updated/item.completed events (see ThreadItem/ThreadItemDetails in
// codex-rs/exec/src/exec_events.rs).
type codexItemEnvelope struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// AgentMessage / Reasoning
	Text string `json:"text"`
	// Error items (codex >=0.173 emits "message"; older builds used "text")
	Message string `json:"message"`
	// CommandExecution
	Command          string `json:"command"`
	AggregatedOutput string `json:"aggregated_output"`
	Status           string `json:"status"`
	// McpToolCall
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// classifyCodexItem renders a single thread item (agent_message, reasoning,
// command_execution, mcp_tool_call, file_change, web_search, todo_list,
// error) as a LogEntry, mapping tool-shaped items (command_execution,
// mcp_tool_call) to LogToolCall/LogToolResult and everything else to
// LogStdout/LogSystem. completed indicates this is a terminal item.completed
// event (vs. item.started/item.updated, which are progress notifications).
func classifyCodexItem(item *codexItemEnvelope, line string, completed bool) (agent.LogEntry, string, *runUsage, agent.Classification, string) {
	if item == nil {
		return agent.LogEntry{Type: agent.LogStdout, Content: line, At: time.Now()}, "", nil, agent.ClassNone, ""
	}

	switch item.Type {
	case "agent_message":
		outcome := ""
		if completed {
			outcome = extractOutcome(item.Text)
		}
		return agent.LogEntry{Type: agent.LogStdout, Content: item.Text, At: time.Now()}, outcome, nil, agent.ClassNone, ""
	case "reasoning":
		return agent.LogEntry{Type: agent.LogStdout, Content: item.Text, At: time.Now()}, "", nil, agent.ClassNone, ""
	case "command_execution":
		if !completed {
			return agent.LogEntry{Type: agent.LogToolCall, Content: line, At: time.Now()}, "", nil, agent.ClassNone, ""
		}
		class := agent.ClassNone
		if item.Status == "failed" {
			class = agent.ClassifyLine(item.AggregatedOutput)
		}
		return agent.LogEntry{Type: agent.LogToolResult, Content: line, At: time.Now()}, "", nil, class, ""
	case "mcp_tool_call":
		if !completed {
			return agent.LogEntry{Type: agent.LogToolCall, Content: line, At: time.Now()}, "", nil, agent.ClassNone, ""
		}
		class := agent.ClassNone
		if item.Status == "failed" && item.Error != nil {
			class = agent.ClassifyLine(item.Error.Message)
		}
		return agent.LogEntry{Type: agent.LogToolResult, Content: line, At: time.Now()}, "", nil, class, ""
	case "file_change", "web_search", "todo_list":
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", nil, agent.ClassNone, ""
	case "error":
		msg := item.Message
		if msg == "" {
			msg = item.Text
		}
		return agent.LogEntry{Type: agent.LogSystem, Content: line, At: time.Now()}, "", nil, agent.ClassifyLine(msg), ""
	default:
		return agent.LogEntry{Type: agent.LogStdout, Content: line, At: time.Now()}, "", nil, agent.ClassNone, ""
	}
}

// codexCompletedToolStep reports whether line is the completion of one agent
// tool step (a shell command, file edit, MCP tool call or web search). Codex
// has no turn-cap flag, so CodexRunner counts these to enforce max_turns and
// report turns_used: one completed tool step is the closest codex equivalent
// of a claude/qwen agent turn.
func codexCompletedToolStep(line string) bool {
	if !strings.Contains(line, `"item.completed"`) {
		return false
	}
	var ev struct {
		Type string `json:"type"`
		Item *struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil || ev.Type != "item.completed" || ev.Item == nil {
		return false
	}
	switch ev.Item.Type {
	case "command_execution", "file_change", "mcp_tool_call", "web_search":
		return true
	}
	return false
}
