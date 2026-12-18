package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
)

const agyMCPExcludeLine = "/.agents/mcp_config.json"

// agyMCPServerEntry omits the "type" key that mcpServerEntry always emits.
type agyMCPServerEntry struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// writeAgyWorkspaceMCP writes <workDir>/.agents/mcp_config.json for agy. It
// refuses (and revokes) if the repo tracks that file. The returned cleanup
// revokes the token and removes the file (and the dir if we created it).
func writeAgyWorkspaceMCP(workDir string, entry mcpServerEntry, revoke func()) (func(), error) {
	dir := filepath.Join(workDir, ".agents")
	file := filepath.Join(dir, "mcp_config.json")
	ctx := context.Background()

	// Run the tracked check regardless of whether the file exists on disk: a
	// tracked-but-deleted file would otherwise get a token written into a
	// tracked path that `git add -A` stages.
	if gitcmd.Run(ctx, workDir, "ls-files", "--error-unmatch", "--", ".agents/mcp_config.json") == nil {
		revoke()
		return nil, fmt.Errorf("repo has its own .agents/mcp_config.json; board tools not wired for agy")
	}

	data, err := json.Marshal(map[string]map[string]agyMCPServerEntry{
		"mcpServers": {boardMCPServerName: {Command: entry.Command, Args: entry.Args, Env: entry.Env}},
	})
	if err != nil {
		revoke()
		return nil, fmt.Errorf("marshal agy mcp config: %w", err)
	}
	_, statErr := os.Stat(dir)
	dirExisted := statErr == nil
	fail := func(err error) (func(), error) {
		revoke()
		_ = os.Remove(file)
		if !dirExisted {
			_ = os.Remove(dir)
		}
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(fmt.Errorf("create .agents dir: %w", err))
	}
	if !dirExisted {
		if err := agentuser.ShareDir(dir, false); err != nil {
			return fail(fmt.Errorf("share .agents dir: %w", err))
		}
	}
	// Exclude before writing so the token can never be staged.
	excludeAgyMCPConfig(workDir)
	if err := os.WriteFile(file, data, 0600); err != nil {
		return fail(fmt.Errorf("write agy mcp config: %w", err))
	}
	if err := agentuser.ShareFile(file); err != nil {
		return fail(fmt.Errorf("share agy mcp config: %w", err))
	}
	return func() {
		revoke()
		_ = os.Remove(file)
		if !dirExisted {
			_ = os.Remove(dir)
		}
	}, nil
}

// excludeAgyMCPConfig idempotently adds the config path to the git exclude
// file governing workDir. Best-effort.
func excludeAgyMCPConfig(workDir string) {
	out, err := gitcmd.Output(context.Background(), workDir, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return
	}
	existing, _ := os.ReadFile(path)
	for _, l := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(l) == agyMCPExcludeLine {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	prefix := ""
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		prefix = "\n"
	}
	_, _ = f.WriteString(prefix + agyMCPExcludeLine + "\n")
}
