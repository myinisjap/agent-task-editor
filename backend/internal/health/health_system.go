package health

import (
	"context"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
	"net"
	"strconv"
	"strings"
	"time"
)

// latestGitHubReleaseRepo is the repo whose releases are checked for updates.
const latestGitHubReleaseRepo = "myinisjap/agent-task-editor"

// latestGitHubReleaseViaGH shells out to `gh release view` to fetch the
// latest release tag for latestGitHubReleaseRepo, bounded by a short timeout
// so an offline/hung gh invocation can't stall the caller.
func latestGitHubReleaseViaGH() (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := agentuser.ServerCommandContext(ctx, "gh", "release", "view",
		"--repo", latestGitHubReleaseRepo,
		"--json", "tagName",
		"-q", ".tagName",
	).Output()
	if err != nil {
		return "", false
	}
	tag := strings.TrimSpace(string(out))
	if tag == "" {
		return "", false
	}
	return tag, true
}

// ghCheck folds in the existing gh auth status probe.
func ghCheck(d Deps) Check {
	c := Check{ID: "gh_auth", Name: "GitHub CLI auth"}
	authed, note := d.GHAuthStatus()
	if authed {
		c.Status = StatusOK
		c.Detail = "gh authenticated (" + note + ")"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "gh credentials not found"
	c.Hint = "Mount ~/.config/gh or set GITHUB_TOKEN to enable PR creation and PR-state sync."
	return c
}

// IsLoopbackListen reports whether a net/http-style listen address (e.g.
// ":8080", "127.0.0.1:8080", "[::1]:8080") only accepts local connections. An
// empty host (":8080") binds every interface and is NOT loopback.
func IsLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// apiAuthCheck warns when the API has no bearer token configured while the
// server listens on a non-loopback address: every host that can reach the port
// (other containers on a shared Docker network, LAN peers) can then drive the
// API, including shell-executing agent runs. It is a warning, never an error,
// and deliberately independent of /healthz and /readyz so container
// healthchecks are unaffected.
func apiAuthCheck(in Input) Check {
	c := Check{ID: "api_auth", Name: "API authentication"}
	switch {
	case in.AuthConfigured:
		c.Status = StatusOK
		c.Detail = "bearer token authentication is enabled"
	case IsLoopbackListen(in.ListenAddr):
		c.Status = StatusOK
		c.Detail = "no API token set, but the server listens on loopback only (" + in.ListenAddr + ")"
	default:
		c.Status = StatusWarn
		c.Detail = "API is unauthenticated and listening on " + listenDesc(in.ListenAddr) + " — anything that can reach this port can create agent runs that execute shell commands"
		c.Hint = "Set API_TOKEN (or API_TOKENS) and restart; see docs/getting-started.md#set-an-api-token-in-production."
	}
	return c
}

func listenDesc(addr string) string {
	if addr == "" {
		return "all interfaces"
	}
	if strings.HasPrefix(addr, ":") {
		return "all interfaces (" + addr + ")"
	}
	return addr
}

// repoBaseDirCheck surfaces the REPO_BASE_DIR sandbox setting (startup-only warning today).
func repoBaseDirCheck(in Input, d Deps) Check {
	c := Check{ID: "repo_base_dir", Name: "Repo base directory"}
	if in.RepoBaseDir == "" {
		c.Status = StatusWarn
		c.Detail = "REPO_BASE_DIR is not set — any host path may be registered as a repo"
		c.Hint = "Set REPO_BASE_DIR to restrict repo paths; recommended for production deployments."
		return c
	}
	if !d.FileExists(in.RepoBaseDir) {
		c.Status = StatusError
		c.Detail = "REPO_BASE_DIR is set but does not exist: " + in.RepoBaseDir
		c.Hint = "Create the directory or point REPO_BASE_DIR at an existing path."
		return c
	}
	c.Status = StatusOK
	c.Detail = "repo paths restricted to " + in.RepoBaseDir
	return c
}

// autoBackupCheck reports the state of the built-in scheduled local-snapshot
// backup (BACKUP_DIR/BACKUP_INTERVAL/BACKUP_KEEP): not enabled, healthy, last
// attempt failed, or overdue. The on-demand GET /api/v1/backup endpoint works
// regardless of this setting.
func autoBackupCheck(in Input) Check {
	c := Check{ID: "auto_backup", Name: "Automatic local backups"}
	if in.BackupDir == "" {
		c.Status = StatusWarn
		c.Detail = "BACKUP_DIR is not set — scheduled local snapshots are disabled"
		c.Hint = "Set BACKUP_DIR to enable scheduled snapshots; see docs/backup.md."
		return c
	}
	cfg := fmt.Sprintf("writing snapshots to %s every %s, keeping the newest %d", in.BackupDir, in.BackupInterval, in.BackupKeep)
	st := in.BackupStatus
	if st == nil {
		c.Status = StatusOK
		c.Detail = cfg
		return c
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	slack := in.BackupInterval / 4
	if slack < 15*time.Minute {
		slack = 15 * time.Minute
	}
	lastGood := "No backup has succeeded yet."
	if !st.LastSuccess.IsZero() {
		lastGood = "Last good backup " + formatAgo(now.Sub(st.LastSuccess)) + " ago."
	}
	const fixHint = "Check free disk space and that the server can write to BACKUP_DIR; see docs/backup.md."

	switch {
	case !st.LastFailure.IsZero() && st.LastFailure.After(st.LastSuccess):
		c.Status = StatusError
		msg := st.LastError
		if msg == "" {
			msg = "snapshot failed"
		}
		c.Detail = fmt.Sprintf("Last backup attempt failed %s ago: %s. %s", formatAgo(now.Sub(st.LastFailure)), msg, lastGood)
		c.Hint = fixHint
	case !st.LastSuccess.IsZero() && now.After(st.LastSuccess.Add(in.BackupInterval+slack)):
		c.Status = StatusError
		c.Detail = fmt.Sprintf("Backup overdue: last backup %s ago (expected every %s).", formatAgo(now.Sub(st.LastSuccess)), in.BackupInterval)
		c.Hint = fixHint
	case st.LastSuccess.IsZero():
		if !st.Started.IsZero() && now.After(st.Started.Add(in.BackupInterval+slack)) {
			c.Status = StatusError
			c.Detail = fmt.Sprintf("No backup has been made since the server started %s ago.", formatAgo(now.Sub(st.Started)))
			c.Hint = fixHint
		} else {
			c.Status = StatusOK
			c.Detail = "No backup yet — the first one is due shortly; " + cfg
		}
	default:
		c.Status = StatusOK
		c.Detail = "Last backup " + formatAgo(now.Sub(st.LastSuccess)) + " ago · " + cfg
	}
	return c
}

// formatAgo renders a duration coarsely: "just now", "5 min", "3 h", "2 d".
func formatAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d d", int(d/(24*time.Hour)))
}

// dbSizeCheck is purely informational: it surfaces the SQLite file size and
// the agent_logs row count so bloat is visible before it slows down backups
// or log-list queries (see internal/logretention for the opt-in pruner).
// Never StatusError - a large DB isn't a failure state on its own. Status is
// StatusWarn only when the size couldn't be read at all (e.g. DBSizeBytes is
// 0 because the caller's os.Stat failed), so the row still communicates
// something is off instead of silently showing "0 B".
func dbSizeCheck(in Input) Check {
	c := Check{ID: "db_size", Name: "Database size"}
	if in.DBSizeBytes <= 0 {
		c.Status = StatusWarn
		c.Detail = "could not read database file size"
		return c
	}
	c.Status = StatusOK
	c.Detail = fmt.Sprintf("%s, %s agent_logs rows", formatBytes(in.DBSizeBytes), formatCount(in.AgentLogsCount))
	return c
}

// versionCheck is purely informational: it surfaces the running build's
// version so operators can tell at a glance which image/commit is deployed.
// Always StatusOK — an unstamped "dev" build isn't a failure state, just the
// expected result of a local (non-release) build.
func versionCheck(in Input) Check {
	c := Check{ID: "version", Name: "Version", Status: StatusOK}
	v := in.Version
	if v == "" {
		v = "dev"
	}
	if v == "dev" {
		c.Detail = "running dev (unreleased build)"
	} else {
		c.Detail = "running " + v
	}
	return c
}

// updateCheck compares the running version against the latest published
// GitHub release tag. Only called when Input.CheckForUpdates is true (see
// Checks). Never returns StatusError — network/gh failures degrade to
// StatusWarn so a self-hosted, offline deployment doesn't show a false
// "broken" state just because it can't reach GitHub.
func updateCheck(in Input, d Deps) Check {
	c := Check{ID: "update_check", Name: "Update available"}
	if d.LatestGitHubRelease == nil {
		c.Status = StatusWarn
		c.Detail = "could not check for updates (offline or gh unavailable)"
		return c
	}
	latest, ok := d.LatestGitHubRelease()
	if !ok || latest == "" {
		c.Status = StatusWarn
		c.Detail = "could not check for updates (offline or gh unavailable)"
		return c
	}

	current := in.Version
	if current == "" || current == "dev" {
		// A dev build has no meaningful version to compare — just surface the
		// latest release as informational rather than claiming "up to date"
		// or "update available".
		c.Status = StatusWarn
		c.Detail = "running a dev build; latest release is " + latest
		c.Hint = "https://github.com/" + latestGitHubReleaseRepo + "/releases"
		return c
	}

	if semverCompare(current, latest) < 0 {
		c.Status = StatusWarn
		c.Detail = "update available: " + latest + " (running " + current + ")"
		c.Hint = "https://github.com/" + latestGitHubReleaseRepo + "/releases"
		return c
	}

	c.Status = StatusOK
	c.Detail = "up to date (" + current + ")"
	return c
}

// semverCompare does a minimal semver-ish comparison of two version strings,
// each optionally prefixed with "v" (e.g. "v1.4.0", "1.4.0"). Returns -1 if a
// < b, 0 if equal, 1 if a > b. Non-numeric/malformed segments compare as 0
// (equal) rather than erroring, since this only feeds a best-effort,
// never-fatal health check.
func semverCompare(a, b string) int {
	pa := semverParts(a)
	pb := semverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// semverParts parses "vX.Y.Z" (or "X.Y.Z", with any non-numeric suffix like
// "-rc1" ignored) into [X, Y, Z], defaulting missing/unparseable segments to 0.
func semverParts(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	// Drop any pre-release/build metadata suffix (e.g. "1.4.0-rc1+build").
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	segs := strings.SplitN(v, ".", 3)
	var out [3]int
	for i := 0; i < len(segs) && i < 3; i++ {
		if n, err := strconv.Atoi(segs[i]); err == nil {
			out[i] = n
		}
	}
	return out
}

// formatBytes renders n as a human-readable size using binary (1024) units,
// e.g. "42.3 MB". No existing helper for this in the codebase.
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), units[exp])
}

// formatCount renders n with thousands separators, e.g. "118,204".
func formatCount(n int64) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}
