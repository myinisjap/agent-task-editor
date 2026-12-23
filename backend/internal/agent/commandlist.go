package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrAgentConfigInvalid means a stored agent setting that guards runs (a
// command allowlist/denylist) cannot be read, so the run was not started.
var ErrAgentConfigInvalid = errors.New("agent config invalid")

// InvalidCommandListError describes an unreadable stored command list.
type InvalidCommandListError struct {
	AgentName, AgentID, Field, Raw string
	Err                            error
}

func (e *InvalidCommandListError) Error() string {
	return fmt.Sprintf("agent %q: %s is not a valid list of command patterns (%v); the run was not started. Fix it on the Agents page.",
		e.AgentName, e.Field, e.Err)
}

func (e *InvalidCommandListError) Unwrap() error { return e.Err }

// Is makes errors.Is(err, ErrAgentConfigInvalid) true.
func (e *InvalidCommandListError) Is(target error) bool { return target == ErrAgentConfigInvalid }

// ParseCommandList parses a stored/submitted command allowlist or denylist.
// "" or whitespace-only means an empty list. Anything else must be a JSON
// array of non-blank strings. Accepted entries are returned unmodified.
func ParseCommandList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) {
			return nil, errors.New("must be a JSON array of strings")
		}
		return nil, fmt.Errorf("not valid JSON (%v)", err)
	}
	if items == nil { // JSON null
		return nil, errors.New("must be a JSON array of strings")
	}
	out := make([]string, 0, len(items))
	for i, it := range items {
		var s string
		if err := json.Unmarshal(it, &s); err != nil {
			return nil, fmt.Errorf("entry %d is not a string", i+1)
		}
		if strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("entry %d is empty", i+1)
		}
		out = append(out, s)
	}
	return out, nil
}

// CanonicalCommandList is the stored form of a list: a JSON array, "[]" when empty.
func CanonicalCommandList(list []string) string {
	if len(list) == 0 {
		return "[]"
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(b)
}
