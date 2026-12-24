package agent

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// gitConfigGet reads one git config key as it would resolve for dir, run as the
// agent user with its HOME and global config. Returns "" when unset or unreadable.
// A package var so tests can stub it.
var gitConfigGet = func(ctx context.Context, dir string, env []string, key string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--get", key)
	cmd.Dir = dir
	cmd.Env = append(agentuser.Env(env), "GIT_TERMINAL_PROMPT=0")
	agentuser.Apply(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// GitIdentityEnv returns GIT_AUTHOR_* / GIT_COMMITTER_* entries for the given
// identity, but only for the fields git has no value for in dir (repo config or
// the agent user's global config). Environment variables beat git config, so
// emitting them unconditionally would override an identity the repo or user
// chose. Returns nil when name and email are both empty.
func GitIdentityEnv(ctx context.Context, dir string, env []string, name, email string) []string {
	var out []string
	if name != "" && gitConfigGet(ctx, dir, env, "user.name") == "" {
		out = append(out, "GIT_AUTHOR_NAME="+name, "GIT_COMMITTER_NAME="+name)
	}
	if email != "" && gitConfigGet(ctx, dir, env, "user.email") == "" {
		out = append(out, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_EMAIL="+email)
	}
	return out
}
