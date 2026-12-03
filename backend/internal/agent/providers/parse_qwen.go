package providers

import (
	"encoding/json"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// classifyQwenJSON parses one NDJSON line from qwen's stream-json output.
// Qwen reuses the claude stream-json envelope (classifyStreamJSON) and layers
// qwen-specific handling on top:
//   - system/retry events reporting a rate-limited (429) request set
//     RateLimitRetry so the runner can stop qwen instead of waiting out its
//     own multi-minute backoff;
//   - error results carry {"error":{"message":…}} and no "result" field, so
//     the message is classified here (transient / rate limit / auth).
func classifyQwenJSON(line string) streamEvent {
	ev := classifyStreamJSON(line)
	if !ev.Parsed {
		return ev
	}
	var raw struct {
		Type    string          `json:"type"`
		Subtype string          `json:"subtype"`
		IsError bool            `json:"is_error"`
		Error   json.RawMessage `json:"error"`
		Message json.RawMessage `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(line), &raw) != nil {
		return ev
	}
	switch {
	case raw.Type == "system" && raw.Subtype == "retry":
		cands, statuses := qwenTextAndStatus(raw.Data)
		c2, s2 := qwenTextAndStatus(raw.Error)
		cands, statuses = append(cands, c2...), append(statuses, s2...)
		c3, _ := qwenTextAndStatus(raw.Message)
		cands = append(cands, c3...)
		limited := false
		for _, s := range statuses {
			if s == 429 {
				limited = true
			}
		}
		for _, c := range cands {
			if agent.ClassifyLine(c) == agent.ClassRateLimit {
				limited = true
			}
		}
		if limited {
			ev.RateLimitRetry = true
			ev.Class = agent.ClassRateLimit
		}
	case ev.IsResult:
		isErrSub := raw.Subtype == "error_during_execution" || raw.Subtype == "error"
		if raw.Subtype == "error_during_execution" && ev.Outcome == "" {
			ev.Outcome = "failure"
		}
		msgs, _ := qwenTextAndStatus(raw.Error)
		if len(msgs) == 0 {
			break
		}
		if ev.ResultText == "" {
			ev.ResultText = msgs[0]
		}
		if ev.Class == agent.ClassNone && (raw.IsError || isErrSub) {
			for _, m := range msgs {
				if c := classifyQwenErrorText(m); c != agent.ClassNone {
					ev.Class = c
					break
				}
			}
		}
	}
	return ev
}

// qwenTextAndStatus extracts candidate message strings and numeric HTTP
// statuses from a JSON value that may be a string or an object (searching
// one level into a nested "error" object).
func qwenTextAndStatus(rawMsg json.RawMessage) (texts []string, statuses []int) {
	if len(rawMsg) == 0 {
		return nil, nil
	}
	var s string
	if json.Unmarshal(rawMsg, &s) == nil {
		if s != "" {
			texts = append(texts, s)
		}
		return texts, nil
	}
	var obj struct {
		Reason     string          `json:"reason"`
		Message    string          `json:"message"`
		Status     int             `json:"status"`
		StatusCode int             `json:"statusCode"`
		Error      json.RawMessage `json:"error"`
	}
	if json.Unmarshal(rawMsg, &obj) != nil {
		return nil, nil
	}
	for _, t := range []string{obj.Reason, obj.Message} {
		if t != "" {
			texts = append(texts, t)
		}
	}
	for _, n := range []int{obj.Status, obj.StatusCode} {
		if n != 0 {
			statuses = append(statuses, n)
		}
	}
	if len(obj.Error) > 0 {
		var es string
		if json.Unmarshal(obj.Error, &es) == nil {
			if es != "" {
				texts = append(texts, es)
			}
		} else {
			var eo struct {
				Message    string `json:"message"`
				Status     int    `json:"status"`
				StatusCode int    `json:"statusCode"`
			}
			if json.Unmarshal(obj.Error, &eo) == nil {
				if eo.Message != "" {
					texts = append(texts, eo.Message)
				}
				for _, n := range []int{eo.Status, eo.StatusCode} {
					if n != 0 {
						statuses = append(statuses, n)
					}
				}
			}
		}
	}
	return texts, statuses
}

// classifyQwenErrorText classifies a structured qwen error message. It uses
// the global ClassifyLine patterns first, then qwen-local wording that is too
// generic to sniff for other providers.
func classifyQwenErrorText(s string) agent.Classification {
	if c := agent.ClassifyLine(s); c != agent.ClassNone {
		return c
	}
	l := strings.ToLower(s)
	if strings.Contains(l, "connection error") || strings.Contains(l, "fetch failed") {
		return agent.ClassTransient
	}
	return agent.ClassNone
}
