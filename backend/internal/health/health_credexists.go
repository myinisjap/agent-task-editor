package health

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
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

// credStat returns a change token for path (mtime, plus size in nanoseconds so
// a same-second rewrite is noticed) and whether it exists. Like credExists it
// falls back to an agent-user `stat` on EACCES. If that probe cannot run, the
// file is reported as existing with a zero time.
func credStat(p string, stat func(string) (os.FileInfo, error), agentStat func(string) (time.Time, bool, error), enabled bool, agentHome string) (time.Time, bool) {
	fi, err := stat(p)
	if err == nil {
		return fi.ModTime().Add(time.Duration(fi.Size())), true
	}
	if !errors.Is(err, fs.ErrPermission) || !enabled {
		return time.Time{}, false
	}
	t, ok, terr := agentStat(p)
	if terr == nil {
		return t, ok
	}
	if agentHome != "" && strings.HasPrefix(p, strings.TrimRight(agentHome, "/")+"/") {
		return time.Time{}, true
	}
	return time.Time{}, false
}

func agentStatFile(p string) (time.Time, bool, error) {
	bin, err := exec.LookPath("stat")
	if err != nil {
		return time.Time{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-c", "%Y:%s", p)
	cmd.Env = agentuser.Env(os.Environ())
	agentuser.Apply(cmd)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, err
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(parts) != 2 {
		return time.Time{}, false, errors.New("unexpected stat output")
	}
	sec, e1 := strconv.ParseInt(parts[0], 10, 64)
	size, e2 := strconv.ParseInt(parts[1], 10, 64)
	if e1 != nil || e2 != nil {
		return time.Time{}, false, errors.New("unparsable stat output")
	}
	return time.Unix(sec, size), true, nil
}

// CredStat reports a change token and existence for a credential file path.
func CredStat(path string) (time.Time, bool) {
	cfg := agentuser.Current()
	return credStat(path, os.Stat, agentStatFile, cfg.Enabled, cfg.Home)
}
