package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// classifyOpencodeJSON parses one NDJSON line from opencode run --format json.
//
// Usage/cost: the "step_finish" event's part carries both a "cost" (float,
// USD) and a "tokens" object ({input,output,reasoning,cache:{read,write}})
// (verified against opencode-ai v1.19.1). cost/input/output/cache.read/
// cache.write are read here — see extractOpencodeUsage — mirroring
// extractResultUsage's nil-if-neither-present guard in parse_streamjson.go.
//
// step_finish fires once per *step*, not once per run, so there may be
// several per run, and each one's cost/tokens is a *per-step delta*, not a
// cumulative-to-date snapshot: opencode-ai v1.19.1's session processor does
// `assistantMessage.cost += step.cost` as each step completes and emits the
// step-finish part with that step's own `cost`/`tokens` only (confirmed by
// reading the processor source, not inferred). The caller (OpencodeRunner.Run)
// therefore *sums* cost/tokens across every step_finish in the run rather
// than taking the last one, which would otherwise undercount a multi-step
// run down to just its final step.
//
// The CLI stamps a top-level "sessionID" field onto every emitted event
// (verified against opencode-ai v1.18.6), so it's extracted here regardless
// of event type and returned alongside the log entry/outcome so the caller
// can persist it for session resume (see #283).
//
// The parsedJSON return is true when the line was valid JSON matching the
// opencode envelope (any type, including unrecognized), false only when
// json.Unmarshal failed. Callers use it to scope is429Line/isTransientLine
// raw-line sniffing to lines that never parsed as JSON — a parsed event's
// Content is the agent's own prose/tool output, and re-sniffing it is pure
// false-positive surface (see issue #335).
//
// In --format json mode opencode emits {"type":"error","error":{name,data}}
// events and continues; the error never reaches stderr. Those are classified
// here (see classifyOpencodeError) and returned as the *opencodeError value,
// which is nil for every other event type.
func classifyOpencodeJSON(line string) (agent.LogEntry, string, *runUsage, string, bool, *opencodeError) {
	var raw struct {
		Type      string `json:"type"`
		SessionID string `json:"sessionID"`
		Part      struct {
			Type   string          `json:"type"`
			Text   string          `json:"text"`
			Reason string          `json:"reason"`
			Tool   string          `json:"tool"`
			Cost   *float64        `json:"cost"`
			Tokens *opencodeTokens `json:"tokens"`
			State  struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			} `json:"state"`
		} `json:"part"`
		Error *opencodeRawError `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return agent.LogEntry{Type: agent.LogStdout, Content: line, At: time.Now()}, "", nil, "", false, nil
	}

	switch raw.Type {
	case "error":
		oe := raw.Error.toError(time.Now())
		return agent.LogEntry{Type: agent.LogSystem, Content: oe.logLine(), At: time.Now()}, "", nil, raw.SessionID, true, oe
	case "text":
		outcome := extractOutcome(raw.Part.Text)
		return agent.LogEntry{Type: agent.LogStdout, Content: raw.Part.Text, At: time.Now()}, outcome, nil, raw.SessionID, true, nil
	case "tool_use":
		// opencode has no tool_result event: a tool's outcome lives on the
		// tool_use part's state.status.
		if raw.Part.State.Status == "error" {
			content := fmt.Sprintf("tool error: %s: %s\n%s", raw.Part.Tool, raw.Part.State.Error, line)
			return agent.LogEntry{Type: agent.LogToolResult, Content: content, At: time.Now()}, "", nil, raw.SessionID, true, nil
		}
		return agent.LogEntry{Type: agent.LogToolCall, Content: line, At: time.Now()}, "", nil, raw.SessionID, true, nil
	case "step_finish":
		usage := extractOpencodeUsage(raw.Part.Cost, raw.Part.Tokens)
		// step_finish with reason="stop" means the agent is done
		if raw.Part.Reason == "stop" {
			return agent.LogEntry{Type: agent.LogSystem, Content: "step finished", At: time.Now()}, "", usage, raw.SessionID, true, nil
		}
		return agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("step finished: %s", raw.Part.Reason), At: time.Now()}, "", usage, raw.SessionID, true, nil
	case "step_start":
		return agent.LogEntry{Type: agent.LogSystem, Content: "step started", At: time.Now()}, "", nil, raw.SessionID, true, nil
	default:
		// Log unknown types as raw stdout for debuggability
		text := raw.Part.Text
		if text == "" {
			text = line
		}
		return agent.LogEntry{Type: agent.LogStdout, Content: text, At: time.Now()}, "", nil, raw.SessionID, true, nil
	}
}

// opencodeTokens mirrors the "tokens" object on a step_finish part:
// {input,output,reasoning,cache:{read,write}} (verified against opencode-ai
// v1.19.1).
type opencodeTokens struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
	Cache  struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

// extractOpencodeUsage builds a *runUsage from a step_finish part's cost/
// tokens fields, mirroring extractResultUsage's guard in
// parse_streamjson.go: returns nil unless at least one of cost/tokens is
// present, so a step_finish that genuinely carries neither stays at zero
// rather than recording a spurious $0. cache.read/cache.write are folded
// into InputTokens so the input-token total (and therefore any downstream
// pricing based on it) isn't missing the prompt-cache portion of the step's
// usage; reasoning tokens are still not tracked.
func extractOpencodeUsage(cost *float64, tokens *opencodeTokens) *runUsage {
	if cost == nil && tokens == nil {
		return nil
	}
	u := &runUsage{}
	if tokens != nil {
		u.InputTokens = tokens.Input + tokens.Cache.Read + tokens.Cache.Write
		u.CachedInputTokens = tokens.Cache.Read
		u.OutputTokens = tokens.Output
	}
	if cost != nil {
		u.CostUSD = *cost
	}
	return u
}

// sumRunUsage adds b's cost/tokens onto a and returns the result. Used to
// accumulate opencode's per-step step_finish usage across an entire run
// (see classifyOpencodeJSON's doc comment) rather than keeping only the
// last step's values. a may be nil (first step_finish observed); b is
// never nil (callers only invoke this when a new usage was just parsed).
func sumRunUsage(a, b *runUsage) *runUsage {
	if a == nil {
		cp := *b
		return &cp
	}
	return &runUsage{
		InputTokens:       a.InputTokens + b.InputTokens,
		OutputTokens:      a.OutputTokens + b.OutputTokens,
		CachedInputTokens: a.CachedInputTokens + b.CachedInputTokens,
		CostUSD:           a.CostUSD + b.CostUSD,
		Turns:             a.Turns + b.Turns,
	}
}

// opencodeIsStepFinish reports whether line is a "step_finish" event.
// opencode has no CLI turn-cap flag of its own analogous to claude/qwen's
// --max-turns, so OpencodeRunner counts these runner-side as a backstop to
// the config-side agent.<name>.steps cap (see opencodeConfigContent and
// opencodeMaxStepsMessage) — one step_finish is opencode's closest
// equivalent of a claude/qwen agent turn (mirrors codexCompletedToolStep's
// role for the codex provider). A cheap substring check gates the
// json.Unmarshal, mirroring codexCompletedToolStep's shape.
func opencodeIsStepFinish(line string) bool {
	if !strings.Contains(line, `"step_finish"`) {
		return false
	}
	var ev struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil {
		return false
	}
	return ev.Type == "step_finish"
}

// opencodeRawError is the wire shape of an error event's "error" object.
// opencode serialises NamedError as {name, data:{...}}; fields are also read
// from the top level as a fallback.
type opencodeRawError struct {
	Name string `json:"name"`
	Data struct {
		Message         string            `json:"message"`
		StatusCode      int               `json:"statusCode"`
		IsRetryable     bool              `json:"isRetryable"`
		ResponseHeaders map[string]string `json:"responseHeaders"`
		ProviderID      string            `json:"providerID"`
	} `json:"data"`
	Message         string            `json:"message"`
	StatusCode      int               `json:"statusCode"`
	IsRetryable     bool              `json:"isRetryable"`
	ResponseHeaders map[string]string `json:"responseHeaders"`
	ProviderID      string            `json:"providerID"`
}

// opencodeError is a classified opencode JSON-mode error event.
type opencodeError struct {
	Name       string
	Message    string
	StatusCode int
	Retryable  bool
	ProviderID string
	Class      agent.Classification
	ResetAt    time.Time // zero unless a rate-limit reset could be parsed
}

func (r *opencodeRawError) toError(now time.Time) *opencodeError {
	oe := &opencodeError{}
	if r != nil {
		oe.Name = r.Name
		oe.Message = r.Data.Message
		if oe.Message == "" {
			oe.Message = r.Message
		}
		oe.StatusCode = r.Data.StatusCode
		if oe.StatusCode == 0 {
			oe.StatusCode = r.StatusCode
		}
		oe.Retryable = r.Data.IsRetryable || r.IsRetryable
		oe.ProviderID = r.Data.ProviderID
		if oe.ProviderID == "" {
			oe.ProviderID = r.ProviderID
		}
		headers := r.Data.ResponseHeaders
		if len(headers) == 0 {
			headers = r.ResponseHeaders
		}
		oe.Class = classifyOpencodeError(oe)
		if oe.Class == agent.ClassRateLimit {
			oe.ResetAt = parseOpencodeResetAt(headers, now)
		}
	} else {
		oe.Class = agent.ClassGenuine
	}
	if oe.Name == "" {
		oe.Name = "UnknownError"
	}
	return oe
}

// classifyOpencodeError maps a typed opencode error onto a Classification.
func classifyOpencodeError(e *opencodeError) agent.Classification {
	switch {
	case e.StatusCode == 429 || is429Line(e.Message):
		return agent.ClassRateLimit
	case e.Name == "ProviderAuthError" || e.StatusCode == 401 || e.StatusCode == 403:
		return agent.ClassAuth
	case e.StatusCode >= 500, e.Retryable && e.StatusCode == 0, isTransientLine(e.Message):
		return agent.ClassTransient
	}
	return agent.ClassGenuine
}

// logLine renders the error for the run log. Auth errors include a phrase
// that agent.ClassifyLine maps to ClassAuth so the pool's hasLoginError
// escalates to waiting_human plus a provider pause.
func (e *opencodeError) logLine() string {
	status := ""
	if e.StatusCode != 0 {
		status = fmt.Sprintf(" (HTTP %d)", e.StatusCode)
	}
	if e.Class == agent.ClassAuth {
		prov := e.ProviderID
		if prov == "" {
			prov = "unknown"
		}
		return fmt.Sprintf("opencode error: not logged in / auth failed for provider %s (%s)%s: %s", prov, e.Name, status, e.Message)
	}
	return fmt.Sprintf("opencode error: %s%s: %s", e.Name, status, e.Message)
}

// parseOpencodeResetAt extracts a rate-limit reset time from response
// headers (names matched case-insensitively). Zero when nothing usable.
func parseOpencodeResetAt(headers map[string]string, now time.Time) time.Time {
	if len(headers) == 0 {
		return time.Time{}
	}
	lower := make(map[string]string, len(headers))
	for k, v := range headers {
		lower[strings.ToLower(k)] = strings.TrimSpace(v)
	}
	ok := func(t time.Time) bool {
		return t.After(now) && t.Before(now.Add(7*24*time.Hour))
	}
	for _, name := range []string{"retry-after-ms", "retry-after", "anthropic-ratelimit-unified-reset", "anthropic-ratelimit-requests-reset", "anthropic-ratelimit-tokens-reset", "x-ratelimit-reset-requests", "x-ratelimit-reset-tokens", "x-ratelimit-reset"} {
		v, found := lower[name]
		if !found || v == "" {
			continue
		}
		var t time.Time
		switch name {
		case "retry-after-ms":
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				t = now.Add(time.Duration(n * float64(time.Millisecond)))
			}
		case "retry-after":
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				t = now.Add(time.Duration(n * float64(time.Second)))
			} else if ht, err := http.ParseTime(v); err == nil {
				t = ht
			}
		case "x-ratelimit-reset-requests", "x-ratelimit-reset-tokens":
			if d, err := time.ParseDuration(v); err == nil {
				t = now.Add(d)
			}
		case "x-ratelimit-reset":
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				if n > 1e9 {
					t = time.Unix(int64(n), 0)
				} else {
					t = now.Add(time.Duration(n * float64(time.Second)))
				}
			}
		default:
			if rt, err := time.Parse(time.RFC3339, v); err == nil {
				t = rt
			} else if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				t = time.Unix(n, 0)
			}
		}
		if !t.IsZero() && ok(t) {
			return t
		}
	}
	return time.Time{}
}
