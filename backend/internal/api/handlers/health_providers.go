package handlers

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/backup"
	"github.com/myinisjap/agent-task-editor/backend/internal/health"
	"github.com/myinisjap/agent-task-editor/backend/internal/runtimeci"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// DispatcherLiveness reports when the dispatch loop last began a sweep tick,
// for the /readyz readiness probe (see HealthHandler.Readyz). Defined as a
// narrow interface — rather than importing internal/agent's *Dispatcher
// directly — to avoid a handlers→agent import (mirrors the RunCanceller /
// ReplyDispatcher pattern used by TasksHandler). *agent.Dispatcher satisfies
// this via its LastSweep method.
type DispatcherLiveness interface {
	LastSweep() time.Time
}

// GlobalCostReporter exposes the dispatcher's cached global daily/monthly
// spend-ceiling snapshot (see agent.Dispatcher.GlobalCostStatus), surfaced
// on both /readyz and GET /api/v1/health/providers — a tripped cap means the
// whole system has stopped dispatching new work while otherwise appearing
// healthy, so it belongs on the health surface, not just in logs. Split from
// DispatcherLiveness (rather than folded into it) so a caller/test double
// that only has the liveness half doesn't also need to implement this.
// *agent.Dispatcher satisfies this via its GlobalCostStatus method.
type GlobalCostReporter interface {
	GlobalCostStatus() agent.GlobalCostStatus
}

// ProviderPauseController exposes the provider circuit breaker (see
// agent.ProviderPauseRegistry): the providers whose dispatch is paused after an
// auth-classified run, and a manual resume. *agent.Dispatcher satisfies it.
type ProviderPauseController interface {
	PausedProviders(ctx context.Context) []agent.PausedProvider
	ResumeProvider(provider string) bool
	ResumeAccount(account string) bool
}

// HealthHandler serves provider/onboarding readiness checks.
type HealthHandler struct {
	q               *gen.Queries
	db              *storage.DB
	mcpBinary       string
	repoBaseDir     string
	backupDir       string
	backupInterval  time.Duration
	backupKeep      int
	version         string
	checkForUpdates bool
	dispatcher      DispatcherLiveness
	// globalCost supplies the global daily/monthly spend-ceiling snapshot
	// (see GlobalCostReporter). Populated from the same concrete
	// *agent.Dispatcher passed as dispatcher above; kept as a separate field
	// (rather than folding GlobalCostStatus into DispatcherLiveness) so a
	// dispatcher stand-in that only implements LastSweep (e.g. in tests)
	// doesn't also need a GlobalCostStatus method. May be nil, in which case
	// both Readyz and Providers omit the global_cost block entirely.
	globalCost GlobalCostReporter
	// pauses supplies the provider circuit breaker state; same optional
	// capability pattern as globalCost. May be nil.
	pauses ProviderPauseController
	// usageLimits supplies accounts held at their usage limit; optional.
	usageLimits UsageLimitReporter
	// backupStatus supplies the backup scheduler status; optional.
	backupStatus BackupStatusReporter
	// authConfigured/listenAddr feed the api_auth check; set via SetAuthInfo.
	authConfigured bool
	listenAddr     string
}

// SetAuthInfo records whether bearer auth is configured and the address the
// server listens on, for the api_auth warning on the Providers report. Kept
// off the constructor so its many callers don't change.
func (h *HealthHandler) SetAuthInfo(authConfigured bool, listenAddr string) {
	h.authConfigured = authConfigured
	h.listenAddr = listenAddr
}

// NewHealthHandler constructs a HealthHandler from the relevant server config.
// db is used both to read the on-disk database file size for the dbSizeCheck
// (informational; see internal/health.dbSizeCheck) and, via Readyz, to ping
// the DB for readiness. version is the running build's version string (see
// cmd/server's ldflags-stamped Version var); checkForUpdates opts into the
// best-effort "update available" check (see internal/health.updateCheck),
// gated by UPDATE_CHECK_ENABLED so the health endpoint never phones home by
// default. dispatcher supplies the dispatch loop's heartbeat for Readyz and,
// if it also implements GlobalCostReporter (as *agent.Dispatcher does), the
// global cost-ceiling snapshot surfaced on Readyz/Providers; it may be nil
// (e.g. in tests), in which case those checks are skipped/omitted.
func NewHealthHandler(q *gen.Queries, db *storage.DB, mcpBinary, repoBaseDir, backupDir string, backupInterval time.Duration, backupKeep int, version string, checkForUpdates bool, dispatcher DispatcherLiveness) *HealthHandler {
	h := &HealthHandler{
		q:               q,
		db:              db,
		mcpBinary:       mcpBinary,
		repoBaseDir:     repoBaseDir,
		backupDir:       backupDir,
		backupInterval:  backupInterval,
		backupKeep:      backupKeep,
		version:         version,
		checkForUpdates: checkForUpdates,
		dispatcher:      dispatcher,
	}
	if gc, ok := dispatcher.(GlobalCostReporter); ok {
		h.globalCost = gc
	}
	if ul, ok := dispatcher.(UsageLimitReporter); ok {
		h.usageLimits = ul
	}
	if pc, ok := dispatcher.(ProviderPauseController); ok {
		h.pauses = pc
	}
	return h
}

// Providers reports the readiness of each agent provider and supporting piece
// of infrastructure (claude/qwen/opencode binaries, API keys, MCP sidecar, gh
// auth, REPO_BASE_DIR). Provider-specific checks are only emitted for
// providers actually referenced by an *enabled* agent config or by a chat
// session (via their Provider Config) — not every Provider Config that
// happens to exist — so a disabled agent config or an unused Provider Config
// doesn't produce a noisy false-positive readiness warning (e.g. a missing
// API key for a provider nothing currently runs).
//
// GET /api/v1/health/providers
func (h *HealthHandler) Providers(w http.ResponseWriter, r *http.Request) {
	providers := map[string]bool{}
	if names, err := h.q.ListInUseProviders(r.Context()); err == nil {
		for _, p := range names {
			providers[p] = true
		}
	}

	// DB size + agent_logs row count require a live read, so they're gathered
	// here (best-effort; a failure to stat the file just yields 0, surfaced
	// as a warn by dbSizeCheck) rather than inside health.Checks itself.
	var dbSize int64
	if h.db != nil {
		if sz, err := h.db.Size(); err == nil {
			dbSize = sz
		}
	}
	var logCount int64
	if n, err := h.q.CountAgentLogsTotal(r.Context()); err == nil {
		logCount = n
	}

	// Prefer the DB-backed settings (editable at runtime via
	// PUT /api/v1/backup/settings) over the deploy-time config defaults, so
	// this check reflects what the scheduler will actually do on its next
	// run rather than going stale after a settings change. Falls back to the
	// config defaults if no settings row exists yet or the read fails.
	backupInterval, backupKeep := h.backupInterval, h.backupKeep
	if row, err := h.q.GetBackupSettings(r.Context()); err == nil {
		backupInterval = time.Duration(row.IntervalSeconds) * time.Second
		backupKeep = int(row.Keep)
	}

	runtimeCI := h.runtimeCIRows(r.Context())

	var backupStatus *health.BackupStatus
	if h.backupStatus != nil && h.backupDir != "" {
		st := h.backupStatus.Status()
		backupStatus = &health.BackupStatus{
			LastSuccess: st.LastSuccess, LastFailure: st.LastFailure, LastError: st.LastError,
			Started: st.Started, NextDue: st.NextDue,
		}
	}

	checks := health.Checks(health.Input{
		MCPBinary:       h.mcpBinary,
		RepoBaseDir:     h.repoBaseDir,
		Providers:       providers,
		BackupDir:       h.backupDir,
		BackupInterval:  backupInterval,
		BackupKeep:      backupKeep,
		BackupStatus:    backupStatus,
		DBSizeBytes:     dbSize,
		AgentLogsCount:  logCount,
		Version:         h.version,
		CheckForUpdates: h.checkForUpdates,
		AuthConfigured:  h.authConfigured,
		ListenAddr:      h.listenAddr,
		RuntimeCI:       runtimeCI,
	}, nil)

	resp := map[string]any{"checks": checks}
	// Surface the global spend-ceiling status loudly here too (not just
	// Readyz) since this is the page a human actually looks at — a tripped
	// cap is the one condition where the whole system has stopped
	// dispatching new work while every other check here can still be green.
	if h.globalCost != nil {
		resp["global_cost"] = h.globalCost.GlobalCostStatus()
	}

	// Always present (empty when nothing is paused) so the UI can render one
	// banner per paused provider without a nil check.
	paused := []agent.PausedProvider{}
	if h.pauses != nil {
		paused = h.pauses.PausedProviders(r.Context())
	}
	overlayPauses(checks, paused)
	resp["paused_providers"] = paused

	// Accounts held at a usage/credit limit; always an array.
	usage := []agent.UsageLimitHold{}
	if h.usageLimits != nil {
		if holds, err := h.usageLimits.UsageLimitHolds(r.Context()); err == nil && holds != nil {
			usage = holds
		}
	}
	resp["usage_limits"] = usage

	// Providers used by enabled agents, so the UI can tell "all work stopped"
	// from "some work held up".
	inUse := make([]string, 0, len(providers))
	for p := range providers {
		inUse = append(inUse, p)
	}
	sort.Strings(inUse)
	resp["in_use_providers"] = inUse

	JSON(w, http.StatusOK, resp)
}

// ResumeProvider manually clears a provider's circuit-breaker pause so
// dispatch resumes immediately. If the provider is still broken the next
// auth-classified run pauses it again. Idempotent: resuming a provider that is
// not paused returns 200 with resumed=false.
//
// POST /api/v1/health/providers/{provider}/resume
func (h *HealthHandler) ResumeProvider(w http.ResponseWriter, r *http.Request) {
	if h.pauses == nil {
		JSON(w, http.StatusOK, map[string]any{"resumed": false})
		return
	}
	// ?account= resumes just that account (usage pool); without it every
	// paused account of the provider kind is resumed.
	var resumed bool
	if acct := r.URL.Query().Get("account"); acct != "" {
		resumed = h.pauses.ResumeAccount(acct)
	} else {
		resumed = h.pauses.ResumeProvider(chi.URLParam(r, "provider"))
	}
	JSON(w, http.StatusOK, map[string]any{"resumed": resumed})
}

// runtimeCIRows compares each repo's saved runtime pins against its default
// branch's CI workflows (read-only git, no network). Repos without pins or
// still cloning are skipped before touching git; each repo gets a short
// timeout so a slow checkout can't stall the health page.
func (h *HealthHandler) runtimeCIRows(ctx context.Context) []health.RepoRuntimeCI {
	repos, err := h.q.ListRepos(ctx)
	if err != nil {
		return nil
	}
	var rows []health.RepoRuntimeCI
	for _, repo := range repos {
		if repo.RuntimeLanguages == "" || repo.CloneStatus == "cloning" || repo.CloneStatus == "error" {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res := runtimeci.CheckRepo(rctx, repo.Path, repo.RuntimeLanguages)
		cancel()
		row := health.RepoRuntimeCI{RepoID: repo.ID, RepoName: repo.Name, Status: string(res.Status)}
		for _, l := range res.Langs {
			if l.Status == runtimeci.StatusOK {
				continue
			}
			row.Messages = append(row.Messages, l.Message)
			if l.Fix != "" {
				row.Fixes = append(row.Fixes, l.Fix)
			}
		}
		if res.Status == runtimeci.StatusUnknown && len(row.Messages) == 0 && res.Reason != "" {
			row.Messages = append(row.Messages, res.Reason)
		}
		rows = append(rows, row)
	}
	return rows
}

// UsageLimitReporter lists the usage pools dispatch is holding off on
// (provider usage limit or monthly credit limit). *agent.Dispatcher satisfies it.
type UsageLimitReporter interface {
	UsageLimitHolds(ctx context.Context) ([]agent.UsageLimitHold, error)
}

// BackupStatusReporter exposes the automatic backup scheduler's recent
// history (in memory, so cheap per request). *backup.Scheduler satisfies it.
type BackupStatusReporter interface {
	Status() backup.Status
}

// SetBackupStatus wires the backup scheduler's status into the auto_backup
// row. Pass nil (not a typed-nil pointer) when the scheduler is disabled.
func (h *HealthHandler) SetBackupStatus(r BackupStatusReporter) { h.backupStatus = r }

// overlayPauses reflects paused accounts on the provider readiness rows, so a
// row cannot read "Ready" while dispatch to an account is stopped. A paused
// shared server login marks the kind's row as an error (every credential-less
// config is stopped); a paused own-key account only adds a warning naming it,
// because other accounts of the kind keep working. Done here (not in
// health.Checks) so the checks keep reflecting the provider's real readiness.
func overlayPauses(checks []health.Check, paused []agent.PausedProvider) {
	for _, p := range paused {
		id, ok := health.CheckIDForProvider(p.Provider)
		if !ok {
			continue
		}
		for i := range checks {
			if checks[i].ID != id {
				continue
			}
			label := p.AccountLabel
			if label == "" {
				label = p.Account
			}
			detail := "Paused (" + label + "): " + p.Reason
			if !p.PausedAt.IsZero() {
				detail += " — dispatch stopped since " + p.PausedAt.Local().Format("Jan 2 15:04")
			}
			if p.SharedLogin {
				checks[i].Status = health.StatusError
			} else if checks[i].Status != health.StatusError {
				checks[i].Status = health.StatusWarn
			}
			checks[i].Detail = detail
			checks[i].Hint = p.Hint
		}
	}
}
