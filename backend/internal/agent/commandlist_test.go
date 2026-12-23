package agent

import (
	"errors"
	"testing"
)

func TestParseCommandList(t *testing.T) {
	ok := map[string]int{"": 0, "  ": 0, "[]": 0, `["a","b"]`: 2, `["a \"b\"", "c,d", "e\\f"]`: 3}
	for in, n := range ok {
		got, err := ParseCommandList(in)
		if err != nil || len(got) != n {
			t.Errorf("%q: got %v, %v", in, got, err)
		}
	}
	got, _ := ParseCommandList(`["a \"b\"", "c,d", "e\\f"]`)
	if got[0] != `a "b"` || got[1] != "c,d" || got[2] != `e\f` {
		t.Errorf("round trip: %q", got)
	}
	for _, in := range []string{`["curl *",]`, "curl *", `"x"`, `{}`, `null`, `[1]`, `[""]`, `["  "]`} {
		if _, err := ParseCommandList(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
	if CanonicalCommandList(nil) != "[]" || CanonicalCommandList([]string{"a"}) != `["a"]` {
		t.Error("canonical")
	}
	e := &InvalidCommandListError{Field: "command_denylist", Err: errors.New("x")}
	if !errors.Is(e, ErrAgentConfigInvalid) {
		t.Error("Is")
	}
}
