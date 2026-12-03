package providers

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func TestBuildQwenSettingsJSON(t *testing.T) {
	b, err := buildQwenSettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]bool
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	_ = m
	get := func(a, k string) any { return raw[a].(map[string]any)[k] }
	for _, c := range [][2]string{{"general", "enableAutoUpdate"}, {"memory", "enableManagedAutoMemory"}, {"memory", "enableManagedAutoDream"}, {"memory", "enableAutoSkill"}, {"agents", "crossSessionMessaging"}} {
		if get(c[0], c[1]) != false {
			t.Errorf("%v should be false", c)
		}
	}
	if raw["disableAllHooks"] != true {
		t.Error("disableAllHooks should be true")
	}
	if _, ok := raw["model"]; ok {
		t.Error("unexpected model key")
	}
	if _, ok := raw["generationConfig"]; ok {
		t.Error("unexpected generationConfig key")
	}
}

func TestWriteQwenSettingsFile(t *testing.T) {
	p, err := writeQwenSettingsFile(t.TempDir(), []byte(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != `{"a":1}` {
		t.Errorf("got %s", b)
	}
}

func TestBuildQwenArgsLockdown(t *testing.T) {
	hasPair := func(a []string, k, v string) bool {
		for i := 0; i+1 < len(a); i++ {
			if a[i] == k && a[i+1] == v {
				return true
			}
		}
		return false
	}
	with := buildQwenArgs(agent.RunInput{Task: agent.Task{Title: "t"}}, &MCPRunConfig{ConfigFile: "x"})
	if !hasPair(with, "--allowed-mcp-server-names", "task-editor") || hasPair(with, "--allowed-mcp-server-names", qwenNoMCPServersSentinel) {
		t.Errorf("sidecar allowlist wrong: %v", with)
	}
	without := buildQwenArgs(agent.RunInput{Task: agent.Task{Title: "t"}}, nil)
	if !hasPair(without, "--allowed-mcp-server-names", qwenNoMCPServersSentinel) || hasPair(without, "--allowed-mcp-server-names", "task-editor") {
		t.Errorf("no-sidecar allowlist wrong: %v", without)
	}
	for _, a := range [][]string{with, without} {
		for _, tool := range qwenExcludedBuiltinTools {
			if !hasPair(a, "--exclude-tools", tool) {
				t.Errorf("missing exclude %s", tool)
			}
		}
	}
	if len(qwenExcludedBuiltinTools) != 7 {
		t.Error("expected 7 excluded tools")
	}
}
