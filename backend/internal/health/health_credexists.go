package health

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// credHomeFor picks the home the provider CLIs use: the agent account's home
// when isolation is active, else the server user's home.
func credHomeFor(cfg agentuser.Config, userHome func() (string, error)) (string, error) {
	if cfg.Enabled && cfg.Home != "" {
		return cfg.Home, nil
	}
	return userHome()
}

func defaultCredHome() (string, error) {
	return credHomeFor(agentuser.Current(), os.UserHomeDir)
}

// credExists reports whether path exists, working across the agent/server
// permission boundary: a plain stat can fail with EACCES inside a 0700 dir
// owned by the agent user, so then `test -e` is run as the agent user. If that
// probe cannot run at all, EACCES under the agent home is treated as present
// (the dir exists but is unreadable to the server).
func credExists(p string, stat func(string) (os.FileInfo, error), agentTest func(string) (bool, error), enabled bool, agentHome string) bool {
	_, err := stat(p)
	if err == nil {
		return true
	}
	if !errors.Is(err, fs.ErrPermission) || !enabled {
		return false
	}
	ok, terr := agentTest(p)
	if terr == nil {
		return ok
	}
	return agentHome != "" && strings.HasPrefix(p, strings.TrimRight(agentHome, "/")+"/")
}

// agentTestExists runs `test -e p` as the agent user with a short timeout. The
// error is non-nil only when the probe could not run (exit status 1 is a clean "no").
func agentTestExists(p string) (bool, error) {
	bin, err := exec.LookPath("test")
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-e", p)
	cmd.Env = agentuser.Env(os.Environ())
	agentuser.Apply(cmd)
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func defaultCredExists(p string) bool {
	cfg := agentuser.Current()
	return credExists(p, os.Stat, agentTestExists, cfg.Enabled, cfg.Home)
}
