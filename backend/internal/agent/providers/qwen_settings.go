package providers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// qwenNoMCPServersSentinel is passed to --allowed-mcp-server-names when no
// sidecar is configured; it matches no real server, so all MCP servers are blocked.
const qwenNoMCPServersSentinel = "ate-no-mcp-servers"

// qwenExcludedBuiltinTools are built-in qwen tools that don't fit an ate run.
// Unknown names (autofix_pr on 0.25.2) are harmless deny rules.
var qwenExcludedBuiltinTools = []string{
	"enter_worktree", // edits would land in .qwen/worktrees on another branch, invisible to ate's diff/push
	"exit_worktree",
	"cron_create", // scheduled work outliving the run
	"cron_delete",
	"loop_wakeup",
	"autofix_pr",
	"send_message", // cross-session messaging
}

// buildQwenSettingsJSON returns the per-run system settings. Key paths verified
// against the 0.25.2 and 0.29.2 bundles. Future home of model.reasoningEffort
// and generationConfig.maxRetries.
func buildQwenSettingsJSON() ([]byte, error) {
	return json.Marshal(map[string]any{
		"general":         map[string]any{"enableAutoUpdate": false},
		"memory":          map[string]any{"enableManagedAutoMemory": false, "enableManagedAutoDream": false, "enableAutoSkill": false},
		"agents":          map[string]any{"crossSessionMessaging": false},
		"disableAllHooks": true,
	})
}

// writeQwenSettingsFile writes data to <dir>/qwen-settings.json and makes it
// readable by the agent user.
func writeQwenSettingsFile(dir string, data []byte) (string, error) {
	path := filepath.Join(dir, "qwen-settings.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("write qwen settings: %w", err)
	}
	if err := agentuser.ShareFile(path); err != nil {
		return "", fmt.Errorf("share qwen settings: %w", err)
	}
	return path, nil
}
