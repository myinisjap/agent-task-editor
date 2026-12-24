package providers

import (
	"context"
	"encoding/json"
	"errors"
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

// errAgyRepoMCPConfig means the repo owns .agents/mcp_config.json, so it was
// left untouched and no tools were wired.
var errAgyRepoMCPConfig = errors.New("repo has its own .agents/mcp_config.json; task-editor tools not wired for agy")

// agyStaleConfigIsOurs reports whether an existing untracked config only holds
// servers ate writes (a crash leftover), so it can be overwritten.
func agyStaleConfigIsOurs(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return os.IsNotExist(err)
	}
	var cfg struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &cfg) != nil || len(cfg.MCPServers) == 0 {
		return false
	}
	for k := range cfg.MCPServers {
		if k != boardMCPServerName && k != antigravityMCPServerName {
			return false
		}
	}
	return true
}

// writeAgyWorkspaceMCP writes <workDir>/.agents/mcp_config.json for agy; it is
// shared by chat sessions and task runs. It refuses (and revokes) with
// errAgyRepoMCPConfig if the repo tracks that file or an untracked non-ate file
// is there. A stale ate-written file is replaced. The returned cleanup revokes
// the token and removes the file (and the dir if it is left empty).
func writeAgyWorkspaceMCP(workDir, serverName string, entry mcpServerEntry, revoke func()) (func(), error) {
	dir := filepath.Join(workDir, ".agents")
	file := filepath.Join(dir, "mcp_config.json")
	ctx := context.Background()

	// Run the tracked check regardless of whether the file exists on disk: a
	// tracked-but-deleted file would otherwise get a token written into a
	// tracked path that `git add -A` stages.
	if gitcmd.Run(ctx, workDir, "ls-files", "--error-unmatch", "--", ".agents/mcp_config.json") == nil {
		revoke()
		return nil, errAgyRepoMCPConfig
	}
	if !agyStaleConfigIsOurs(file) {
		revoke()
		return nil, errAgyRepoMCPConfig
	}

	data, err := json.Marshal(map[string]map[string]agyMCPServerEntry{
		"mcpServers": {serverName: {Command: entry.Command, Args: entry.Args, Env: entry.Env}},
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
		_ = os.Remove(dir) // fails harmlessly when non-empty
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
