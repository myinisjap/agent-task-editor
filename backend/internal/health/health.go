// Package health produces provider/onboarding health checks for the
// GET /api/v1/health/providers endpoint. Each check reports whether a piece of
// the agent runtime (a CLI binary, an API key, an auth credential, a config
// value) is ready, along with a one-line hint for how to fix it when it isn't.
//
// The checks are deliberately cheap and side-effect free: binary presence via
// PATH lookup, credential/config-file existence, and env/config values. No real
// agent invocation is performed (that could cost money or hang), so results are
// a best-effort readiness signal rather than a guaranteed live probe.
//
// The one exception is updateCheck, which shells out to `gh` to look up the
// latest GitHub release tag. It is opt-in only (Input.CheckForUpdates, gated
// by the operator-controlled UPDATE_CHECK_ENABLED setting) so the endpoint
// never phones home by default, and it is bounded by a short timeout and
// degrades to StatusWarn (never StatusError) on any failure so an offline
// deployment doesn't look "broken".
package health

import (
	"os"
	"os/exec"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/ghclient"
)

// Status is the severity of a single check.
type Status string

const (
	// StatusOK — everything needed is present (green).
	StatusOK Status = "ok"
	// StatusInfo — informational and non-blocking (gray), e.g. a provider CLI
	// that no enabled agent uses.
	StatusInfo Status = "info"
	// StatusWarn — an optional or heuristically-detected item is missing;
	// core agent runs may still work but a feature is degraded (yellow).
	StatusWarn Status = "warn"
	// StatusError — a required item is missing; runs using it will fail (red).
	StatusError Status = "error"
)

// Check is a single row on the provider health page.
type Check struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// Input carries the server configuration and the set of providers actually
// referenced by enabled agent configs, so provider-specific checks are only
// emitted when they're relevant.
type Input struct {
	MCPBinary   string
	RepoBaseDir string
	// Every provider CLI row is always emitted; Providers only controls
	// severity (error/warn when used, info when not).
	// Providers is the set of provider strings used by enabled agent configs
	// (e.g. "claude", "qwen_code", "opencode", "codex_cli"). Removed
	// providers (anthropic, llm, openai) that legacy configs still reference
	// surface as an error check instead.
	Providers map[string]bool

	// BackupDir/BackupInterval/BackupKeep mirror config.Config's automatic
	// local-backup scheduler settings, used only to render the auto_backup
	// check below — this package never touches the filesystem for backups.
	BackupDir      string
	BackupInterval time.Duration
	BackupKeep     int

	// BackupStatus is the scheduler's recent history; nil when no scheduler
	// is wired (the row then only reports the configuration). Now is the
	// reference time (zero = time.Now()).
	BackupStatus *BackupStatus
	Now          time.Time

	// DBSizeBytes/AgentLogsCount are live values read by the caller (this
	// package never touches the filesystem or DB) used only to render the
	// db_size check below, so bloat is observable on the Health page before
	// it becomes a problem (see internal/logretention for the opt-in pruner
	// that keeps this number bounded).
	DBSizeBytes    int64
	AgentLogsCount int64

	// Version is the running build's version string (e.g. "dev" for local
	// builds, or a release tag like "v1.4.0" for GHCR images stamped via
	// -ldflags at build time). Used only to render the version check below.
	Version string

	// CheckForUpdates, when true, opts into an additional check that shells
	// out to `gh` to compare Version against the latest GitHub release tag
	// (see Deps.LatestGitHubRelease). Disabled by default so the health
	// endpoint never "phones home" without the operator explicitly enabling
	// it (UPDATE_CHECK_ENABLED). Best-effort: network/gh failures degrade to
	// StatusWarn, never StatusError.
	CheckForUpdates bool

	// AuthConfigured is true when API_TOKEN or API_TOKENS is set; ListenAddr
	// is the address the HTTP server binds (e.g. ":8080"). Used only by the
	// api_auth check.
	AuthConfigured bool
	ListenAddr     string

	// RuntimeCI is the per-repo pins-vs-CI comparison, computed by the caller
	// (git reads); this package only renders it.
	RuntimeCI []RepoRuntimeCI
}

// Deps are the environment interactions the checks depend on, injectable so the
// logic can be unit-tested without touching the real filesystem, PATH, or gh.
type Deps struct {
	LookPath   func(string) (string, error)
	FileExists func(string) bool
	Getenv     func(string) string
	HomeDir    func() (string, error)

	// CredHome is the home the provider CLIs use (the agent home when isolation
	// is active); CredExists is an existence check that works across the
	// agent/server permission boundary.
	CredHome     func() (string, error)
	CredExists   func(string) bool
	GHAuthStatus func() (bool, string)

	// LatestGitHubRelease returns the latest published release's tag name
	// (e.g. "v1.4.0") and whether the lookup succeeded. Only invoked when
	// Input.CheckForUpdates is true. The default implementation shells out to
	// `gh release view` with a short timeout so an offline/hung `gh` can't
	// stall the health-providers endpoint.
	LatestGitHubRelease func() (tag string, ok bool)

	// CLIVersion returns `<bin> --version` output, best-effort. Nil means no
	// version is available.
	CLIVersion func(bin string) (string, bool)

	// AgyLoginStatus reports `agy login --status`: signedIn and whether the
	// probe gave a definite answer. Nil or known=false falls back to the
	// credential-file check.
	AgyLoginStatus func() (signedIn bool, known bool)
}

// agyLoginStatusHook is injected by the server (health cannot import the
// providers package without an import cycle).
var agyLoginStatusHook func() (bool, bool)

// SetAntigravityLoginStatus installs the `agy login --status` probe.
func SetAntigravityLoginStatus(fn func() (signedIn, known bool)) { agyLoginStatusHook = fn }

// DefaultDeps wires the real environment implementations.
func DefaultDeps() Deps {
	return Deps{
		LookPath: exec.LookPath,
		FileExists: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
		Getenv:              os.Getenv,
		HomeDir:             os.UserHomeDir,
		CredHome:            defaultCredHome,
		CredExists:          defaultCredExists,
		GHAuthStatus:        (ghclient.GitHub{}).AuthStatus,
		LatestGitHubRelease: latestGitHubReleaseViaGH,
		CLIVersion:          cachedCLIVersion,
		AgyLoginStatus: func() (bool, bool) {
			if agyLoginStatusHook == nil {
				return false, false
			}
			return agyLoginStatusHook()
		},
	}
}

// providerCheckOrder is the stable order provider-specific checks are emitted
// in by Checks (claude is always first and handled separately).
var providerCheckOrder = []string{"claude", "codex_cli", "opencode", "qwen_code", "antigravity"}

// removedProviderOrder is the stable order removed-provider errors are emitted in.
var removedProviderOrder = []string{"anthropic", "llm", "openai"}

// removedProviderCheck flags an enabled agent config that still references a
// provider removed in v0.17.0. Runs for that config fail until it is switched.
func removedProviderCheck(provider string) Check {
	return Check{
		ID:     "removed_provider_" + provider,
		Name:   "Removed provider: " + provider,
		Status: StatusError,
		Detail: "an enabled agent config still uses the removed " + provider + " provider; its runs fail at dispatch",
		Hint:   "Provider " + provider + " was removed in v0.17.0. Switch the provider config to claude, codex_cli, opencode, qwen_code or antigravity.",
	}
}

// ProviderCheck runs the single readiness check for a provider kind (e.g.
// "claude", "codex_cli"). ok is false when the kind has no check. It is the
// same check Checks emits, exposed so the provider circuit breaker can re-test
// one provider cheaply while dispatch is paused.
func ProviderCheck(provider string, in Input, d Deps) (Check, bool) {
	switch provider {
	case "claude":
		return claudeCheck(d), true
	case "qwen_code":
		return qwenCheck(d), true
	case "opencode":
		return opencodeCheck(d), true
	case "codex_cli":
		return codexCheck(d), true
	case "antigravity":
		return antigravityCheck(d), true
	}
	return Check{}, false
}

// ProviderReady reports whether provider's health check currently passes
// (StatusOK). A kind with no check is reported ready, since there is nothing
// to re-test.
func ProviderReady(provider string, in Input, d *Deps) bool {
	deps := DefaultDeps()
	if d != nil {
		deps = *d
	}
	c, ok := ProviderCheck(provider, in, deps)
	// qwen/opencode credential detection is heuristic only, so a credentials
	// warn still counts as ready.
	return !ok || c.Status == StatusOK || (credHeuristicOnly[provider] && c.Status == StatusWarn)
}

// Checks runs all applicable health checks and returns them in a stable order.
// A nil Deps uses DefaultDeps.
func Checks(in Input, d *Deps) []Check {
	deps := DefaultDeps()
	if d != nil {
		deps = *d
	}

	var checks []Check

	pc := providerChecks(in, deps, providerCheckOrder)
	checks = append(checks, pc[0])

	for _, provider := range removedProviderOrder {
		if in.Providers[provider] {
			checks = append(checks, removedProviderCheck(provider))
		}
	}

	checks = append(checks, pc[1:]...)

	checks = append(checks, mcpCheck(in, deps))
	checks = append(checks, ghCheck(deps))
	checks = append(checks, apiAuthCheck(in))
	checks = append(checks, repoBaseDirCheck(in, deps))
	checks = append(checks, runtimeCIChecks(in)...)
	checks = append(checks, autoBackupCheck(in))
	checks = append(checks, dbSizeCheck(in))
	checks = append(checks, versionCheck(in))
	if in.CheckForUpdates {
		checks = append(checks, updateCheck(in, deps))
	}

	return checks
}

// CheckIDForProvider returns the id of the readiness row for a provider kind
// (e.g. "claude" -> "claude_cli"); ok is false when the kind has no row.
func CheckIDForProvider(provider string) (string, bool) {
	switch provider {
	case "claude":
		return "claude_cli", true
	case "codex_cli":
		return "codex_cli", true
	case "opencode":
		return "opencode_cli", true
	case "qwen_code":
		return "qwen_cli", true
	case "antigravity":
		return "antigravity", true
	}
	return "", false
}

// BackupStatus is the automatic backup scheduler's recent history, copied
// from internal/backup so this package stays dependency-free. Zero times
// mean "never".
type BackupStatus struct {
	LastSuccess time.Time
	LastFailure time.Time
	// LastError is already sanitised by the scheduler.
	LastError string
	// Started is when the scheduler started (zero if it has not).
	Started time.Time
	NextDue time.Time
}
