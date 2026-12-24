// Package api wires together the HTTP router, middleware, and handlers.
package api

import (
	"github.com/myinisjap/agent-task-editor/backend/internal/prflow"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy/escape"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy/propose"
	"github.com/myinisjap/agent-task-editor/backend/internal/intakecheck"
	"github.com/myinisjap/agent-task-editor/backend/internal/intakehook"
	"github.com/myinisjap/agent-task-editor/backend/internal/lessons/distill"
	"github.com/myinisjap/agent-task-editor/backend/internal/metrics"
	"github.com/myinisjap/agent-task-editor/backend/internal/repomap"
	"github.com/myinisjap/agent-task-editor/backend/internal/reviewbrief"
	"github.com/myinisjap/agent-task-editor/backend/internal/skills"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/verifysuggest"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/ws"
)

// RouterDeps carries everything NewRouter needs. Named fields replace a long
// positional parameter list in which adjacent string/bool/int values were easy
// to transpose.
//
// BackupDir/BackupInterval/BackupKeep are only used to render the auto_backup
// health check (informational) — the actual scheduler is started separately in
// cmd/server/main.go. Version/CheckForUpdates configure the /healthz and
// /health/providers "Version"/"Update available" rows — see internal/health
// and cmd/server/main.go's ldflags-stamped Version var. MaxWorkers is the
// global MAX_WORKERS setting (informational only here) — the dashboard uses it
// as the effective per-repo concurrency limit fallback for repos with no
// repos.max_concurrent_runs override.
type RouterDeps struct {
	DB     *storage.DB
	Engine *workflow.Engine
	Hub    *ws.Hub

	// PRService, if set, is the change-set-aware PR service the manual "Create PR"
	// endpoint uses (nil = a plain prflow.New).
	PRService *prflow.Service

	CORSOrigins  string
	AllowedHosts string

	BearerToken  string
	NamedTokens  map[string]string
	MetricsToken string
	// MetricsPublic leaves /metrics unauthenticated even when API auth is on.
	MetricsPublic bool

	// GitHubWebhookSecret enables POST /api/v1/github/webhook (HMAC-SHA256
	// signature auth, outside bearer auth). Empty = the route returns 404.
	GitHubWebhookSecret string
	// PRRefresher receives matched webhook events (the ghsync Syncer).
	PRRefresher handlers.PRRefresher
	// PRReview triggers the review-only PR path from pull_request webhooks (optional).
	PRReview handlers.PRReviewTrigger

	RepoBaseDir string
	// ListenAddr is the HTTP server's bind address (e.g. ":8080"); used only
	// for the api_auth health warning.
	ListenAddr string
	UploadDir  string
	// DesignRejectedDir is where rejected design output is retained ("" = off).
	DesignRejectedDir string
	// SkillsDir is where skill folders are stored (SKILLS_DIR).
	SkillsDir string
	MCPBinary string

	BackupDir      string
	LogArchiveDir  string
	BackupInterval time.Duration
	// BackupScheduler is the automatic backup scheduler (nil when BACKUP_DIR is
	// unset — leave it a true nil interface, not a typed-nil pointer).
	BackupScheduler handlers.BackupScheduler
	BackupKeep      int

	Version         string
	CheckForUpdates bool
	MaxWorkers      int

	// Canceller cancels in-flight runs (the worker pool).
	Canceller handlers.RunCanceller
	// ReplyDispatcher delivers human replies to waiting runs (the dispatcher).
	ReplyDispatcher handlers.ReplyDispatcher
	// DispatchWaker wakes the dispatcher after create/rerun/unpause (optional).
	DispatchWaker handlers.DispatchWaker
	// DispatcherLiveness reports dispatch-loop liveness (the dispatcher). It
	// may also implement handlers.GlobalCostReporter.
	DispatcherLiveness handlers.DispatcherLiveness
	BlockReasons       handlers.BlockReasonResolver
	// Terminal backs the chat terminal WebSocket; nil makes it return 503.
	Terminal handlers.Terminal
	// ProviderLogin backs the admin-only provider CLI login terminal; nil makes it return 503.
	ProviderLogin handlers.ProviderLogin
	// EventPublisher is the full fan-out (hub + notifier + policy), used for
	// autonomy hold/undo events. Optional.
	EventPublisher handlers.TaskEventPublisher
	// ChangeSets announces partial change sets after a manual git-state edit
	// (ADR 0041 stage 6); nil disables the announcement.
	ChangeSets handlers.ChangeSetChecker
	// EscapeRecorder records autonomy escapes and applies the step-down. Optional;
	// the router builds one from the DB and EventPublisher when nil.
	EscapeRecorder *escape.Recorder
	// Proposals runs model-proposed ask rules (ADR 0040). Optional; the router
	// builds one with no model (runs fail to start) when nil.
	Proposals *propose.Service
	// Intake backs possible_duplicates and the optional intake assistant.
	// Optional; the router builds one with no model when nil.
	Intake *intakecheck.Service
	// RepoMap generates and serves per-repo maps (docs/repo-map.md). Optional;
	// the router builds one with no generator (runs fail to start) when nil.
	RepoMap *repomap.Service
	// VerifyTry runs the repo "Try it" verify dry-run (optional; nil = 503).
	VerifyTry handlers.VerifyTryService
	// VerifySuggest runs the "Ask AI" verify-command fallback. Optional; built
	// with no model (the route answers 409) when nil.
	VerifySuggest *verifysuggest.Service
	// LessonDistill drafts proposed repo lessons. Optional; built with no model when nil.
	LessonDistill *distill.Service
}

// NewRouter builds and returns the application router.
func NewRouter(deps RouterDeps) http.Handler {
	db, engine, hub := deps.DB, deps.Engine, deps.Hub
	corsOrigins, allowedHosts := deps.CORSOrigins, deps.AllowedHosts
	bearerToken, namedTokens := deps.BearerToken, deps.NamedTokens
	metricsToken, metricsPublic := deps.MetricsToken, deps.MetricsPublic
	repoBaseDir, uploadDir := deps.RepoBaseDir, deps.UploadDir
	dispatcherLiveness := deps.DispatcherLiveness
	q := gen.New(db.SQL())
	briefCache := reviewbrief.NewCache()

	tasksH := handlers.NewTasksHandler(q, engine, uploadDir, deps.Canceller, deps.ReplyDispatcher, deps.BlockReasons)
	tasksH.SetDesignRejectedDir(deps.DesignRejectedDir)
	tasksH.SetLogArchiveDir(deps.LogArchiveDir)
	tasksH.SetPublisher(hub)
	if deps.DispatchWaker != nil {
		tasksH.SetDispatchWaker(deps.DispatchWaker)
	}
	tasksH.SetPRService(deps.PRService)
	if deps.ChangeSets != nil {
		tasksH.SetChangeSetAnnouncer(deps.ChangeSets)
	}
	if deps.EventPublisher != nil {
		tasksH.SetAutonomyPublisher(deps.EventPublisher)
	}
	escapeRec := deps.EscapeRecorder
	if escapeRec == nil {
		var ep escape.Publisher = hub
		if deps.EventPublisher != nil {
			ep = deps.EventPublisher
		}
		escapeRec = escape.New(q, ep)
	}
	tasksH.SetAutonomyDeps(db.SQL(), escapeRec, briefCache)
	autonomyRulesH := handlers.NewAutonomyRulesHandler(q)
	autonomySettingsH := handlers.NewAutonomySettingsHandler(q)
	proposals := deps.Proposals
	if proposals == nil {
		proposals = propose.New(db.SQL(), q, nil)
	}
	autonomyProposalsH := handlers.NewAutonomyProposalsHandler(q, proposals)
	intakeSvc := deps.Intake
	if intakeSvc == nil {
		intakeSvc = intakecheck.New(db.SQL(), q, nil)
	}
	tasksH.SetIntake(intakeSvc)
	intakeH := handlers.NewIntakeCheckHandler(intakeSvc)
	repoMapSvc := deps.RepoMap
	if repoMapSvc == nil {
		repoMapSvc = repomap.New(db.SQL(), q, nil)
	}
	repoMapH := handlers.NewRepoMapHandler(q, repoMapSvc)
	verifySuggestSvc := deps.VerifySuggest
	if verifySuggestSvc == nil {
		verifySuggestSvc = verifysuggest.New(db.SQL(), q, nil)
	}
	verifySuggestH := handlers.NewVerifySuggestHandler(verifySuggestSvc)
	distillSvc := deps.LessonDistill
	if distillSvc == nil {
		distillSvc = distill.New(db.SQL(), q, nil)
	}
	lessonDistillH := handlers.NewLessonDistillHandler(q, distillSvc)
	depsH := handlers.NewDependenciesHandler(q, db.SQL(), hub)
	subtasksH := handlers.NewSubtasksHandler(q, db.SQL(), hub)
	workflowsH := handlers.NewWorkflowsHandler(q, db.SQL())
	agentsH := handlers.NewAgentsHandler(q, db.SQL())
	providersH := handlers.NewProviderConfigsHandler(q)
	reposH := handlers.NewReposHandler(q, repoBaseDir, hub)
	reposH.SetDB(db.SQL())
	if deps.VerifyTry != nil {
		reposH.SetVerifyTry(deps.VerifyTry)
	}
	if deps.DispatchWaker != nil {
		reposH.SetDispatchWaker(deps.DispatchWaker)
	}
	reviewH := handlers.NewReviewCommentsHandler(q)
	templatesH := handlers.NewTemplatesHandler(q)
	lessonsH := handlers.NewLessonsHandler(q)
	schedulesH := handlers.NewSchedulesHandler(q)
	intakeRulesH := handlers.NewIntakeRulesHandler(q)
	intakeEndpointsH := handlers.NewIntakeEndpointsHandler(q, intakehook.NewService(db.SQL(), q, hub))
	recipesH := handlers.NewRecipesHandler(db.SQL(), q)
	skillsH := handlers.NewSkillsHandler(q, db.SQL(), skills.Store{Dir: deps.SkillsDir})
	// dispatcherLiveness may also implement GlobalCostReporter (as
	// *agent.Dispatcher does) to supply the dashboard's global spend-ceiling
	// snapshot/forecast — same optional-capability pattern as HealthHandler.
	var globalCost handlers.GlobalCostReporter
	if gc, ok := dispatcherLiveness.(handlers.GlobalCostReporter); ok {
		globalCost = gc
	}
	dashH := handlers.NewDashboardHandler(q, deps.MaxWorkers, globalCost)
	outcomeQualityH := handlers.NewOutcomeQualityHandler(q)
	uploadsH := handlers.NewUploadsHandler(uploadDir)
	healthH := handlers.NewHealthHandler(q, db, deps.MCPBinary, repoBaseDir, deps.BackupDir, deps.BackupInterval, deps.BackupKeep, deps.Version, deps.CheckForUpdates, dispatcherLiveness)
	healthH.SetAuthInfo(deps.BearerToken != "" || len(deps.NamedTokens) > 0, deps.ListenAddr)
	backupH := handlers.NewBackupHandler(db)
	backupSettingsH := handlers.NewBackupSettingsHandler(q)
	if deps.BackupScheduler != nil {
		backupSettingsH.SetNotifier(deps.BackupScheduler)
		healthH.SetBackupStatus(deps.BackupScheduler)
	}
	logRetentionSettingsH := handlers.NewLogRetentionSettingsHandler(q, deps.LogArchiveDir)
	costWarningSettingsH := handlers.NewCostWarningSettingsHandler(q)
	agentGitHubSettingsH := handlers.NewAgentGitHubSettingsHandler(q)
	modelPricingH := handlers.NewModelPricingHandler(q, db.SQL())
	wsTicketH := handlers.NewWSTicketHandler(hub)
	chatH := handlers.NewChatHandler(q, hub, deps.Terminal, bearerToken != "" || len(namedTokens) > 0, corsOrigins)
	loginH := handlers.NewProviderLoginHandler(hub, deps.ProviderLogin, bearerToken != "" || len(namedTokens) > 0, corsOrigins)

	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID)
	r.Use(middleware.Recover)
	r.Use(middleware.Logger)
	// Browser-facing request guards (see middleware/requestguard.go). Order
	// matters: the Host check runs first (DNS rebinding; applies to every
	// route incl. /ws, /healthz, /metrics, and only when no API token is
	// configured), then CORS so its headers — and the preflight 204 — are
	// produced for allowed origins, then the state-changing-request guards.
	// Both guards ignore OPTIONS, so preflight is never blocked by them.
	hostPolicy := middleware.NewHostPolicy(allowedHosts, corsOrigins, bearerToken != "" || len(namedTokens) > 0)
	r.Use(hostPolicy.Middleware())
	r.Use(middleware.CORS(corsOrigins))
	r.Use(middleware.RequireTrustedOrigin(corsOrigins))
	r.Use(middleware.RequireJSON)

	// WebSocket endpoint — mounted outside BearerAuth because browsers can't set
	// request headers on a WS handshake. ServeWS performs its own auth check via
	// a single-use ?ticket= (minted by the bearer-gated POST /ws-ticket below),
	// so it is not left unauthenticated. The old ?token= query-string fallback
	// has been removed.
	authRequired := bearerToken != "" || len(namedTokens) > 0
	r.Get("/ws", func(w http.ResponseWriter, req *http.Request) {
		ws.ServeWS(hub, w, req, authRequired, corsOrigins, q)
	})

	// Chat terminal WebSocket — outside BearerAuth for the same reason as /ws:
	// browsers can't send an Authorization header on a WS upgrade, so the
	// handler enforces the single-use ?ticket= itself.
	r.Get("/api/v1/chat/sessions/{id}/terminal", chatH.Terminal)

	// Provider CLI login terminal WebSocket — outside BearerAuth like the chat
	// terminal (browsers can't send Authorization on a WS upgrade). The handler
	// enforces a single-use ticket minted by an *admin* (full API token) caller.
	r.Get("/api/v1/providers/{provider}/login", loginH.Terminal)
	// DELETE is registered at top level too: a top-level GET pattern would make
	// chi answer 405 for DELETE instead of falling through to the /api/v1 mount.
	// Bearer-gated; the handler additionally requires an admin caller (scoped
	// tokens are never allowlisted for it; the remote MCP is refused).
	r.With(middleware.BearerAuthTrusted(bearerToken, namedTokens)).Delete("/api/v1/providers/{provider}/login", loginH.Stop)

	// GitHub webhook receiver — outside BearerAuth because GitHub cannot send
	// our token; authenticated by the HMAC-SHA256 X-Hub-Signature-256 header
	// against GITHUB_WEBHOOK_SECRET (404 when unset). It sits on a literal path
	// so it wins over the /api/v1 mount below.
	webhookH := handlers.NewGitHubWebhookHandler(deps.GitHubWebhookSecret, deps.PRRefresher)
	if deps.PRReview != nil {
		webhookH.SetPRReviewTrigger(deps.PRReview)
	}
	r.Post("/api/v1/github/webhook", webhookH.Handle)

	// Intake webhook receiver - outside BearerAuth for the same reason: the
	// sender is an external system (CI, error tracker). Authenticated by the
	// per-endpoint HMAC-SHA256 signature in X-ATE-Signature-256; applies its
	// own 256 KB body cap and per-endpoint rate limit.
	r.Post("/api/v1/intake/{endpoint_id}", intakeEndpointsH.Receive)

	// Prometheus scrape endpoint — mounted outside the main API's BearerAuth
	// group (and outside /api/v1) so self-hosters don't need to hand the
	// primary API_TOKEN to their Prometheus scrape config. Gated by its own,
	// independent METRICS_TOKEN via the same BearerAuth middleware. When
	// METRICS_TOKEN is unset and API auth is configured, the API tokens gate
	// /metrics too (unless METRICS_PUBLIC opts out); with no auth configured
	// at all it stays open.
	metricsAuth := middleware.BearerAuth(metricsToken, nil)
	if metricsToken == "" && !metricsPublic {
		metricsAuth = middleware.BearerAuth(bearerToken, namedTokens)
	}
	r.With(metricsAuth).Get("/metrics", metrics.Handler().ServeHTTP)

	// Liveness probe — mounted outside BearerAuth so container orchestrators
	// (docker/k8s) can healthcheck without needing API_TOKEN. Returns only a
	// static {status, version}; leaks nothing sensitive. See docs/api.md.
	r.Get("/healthz", healthH.Healthz)

	// Readiness probe — like /healthz but also verifies DB connectivity and
	// that the dispatch loop is still ticking, so a wedged backend reports
	// unhealthy to Docker. Unauthenticated for the same reason as /healthz.
	r.Get("/readyz", healthH.Readyz)

	// Everything below requires the Bearer token (when one is configured).
	r.Group(func(r chi.Router) {
		r.Use(middleware.BearerAuthTrusted(bearerToken, namedTokens))

		r.Route("/api/v1", func(r chi.Router) {
			// Limit request bodies to 1 MB to prevent memory exhaustion.
			// The task create endpoint (POST /tasks) uses multipart and handles its own
			// limit via ParseMultipartForm — we exclude it from the 1 MB cap.
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodPost && req.URL.Path == "/api/v1/tasks" {
						// Task create allows up to 50 MB for image uploads
						req.Body = http.MaxBytesReader(w, req.Body, 50<<20)
					} else {
						req.Body = http.MaxBytesReader(w, req.Body, 1<<20)
					}
					next.ServeHTTP(w, req)
				})
			})
			// Tasks
			r.Get("/tasks", tasksH.List)
			r.Get("/tasks/similar", intakeH.Similar)
			r.Post("/tasks", tasksH.Create)
			r.Post("/tasks/bulk", tasksH.Bulk)

			// Uploads — serve attachment images
			r.Get("/uploads/{task_id}/{filename}", uploadsH.ServeFile)
			r.Get("/tasks/{id}", tasksH.Get)
			r.Get("/tasks/{id}/change-set", tasksH.ChangeSet)
			r.Patch("/tasks/{id}", tasksH.Update)
			r.Delete("/tasks/{id}", tasksH.Delete)
			r.Patch("/tasks/{id}/label", tasksH.MoveLabel)
			r.Post("/tasks/{id}/approve", tasksH.Approve)
			r.Post("/tasks/{id}/reject", tasksH.Reject)
			r.Patch("/tasks/{id}/notes", tasksH.UpdateNotes)
			r.Post("/tasks/{id}/rerun", tasksH.Rerun)
			r.Get("/tasks/{id}/diff", tasksH.Diff)
			r.Get("/tasks/{id}/diff/head", tasksH.DiffHead)
			r.Get("/tasks/{id}/design", tasksH.GetDesign)
			r.Get("/tasks/{id}/design/revisions", tasksH.ListDesignRevisions)
			r.Get("/tasks/{id}/design/revisions/{n}", tasksH.GetDesignRevision)
			r.Get("/tasks/{id}/design/revisions/{n}/files/*", tasksH.GetDesignFile)
			r.Get("/tasks/{id}/design/diff", tasksH.DesignDiff)
			r.Post("/tasks/{id}/design/approve", tasksH.ApproveDesign)
			r.Get("/tasks/{id}/design/build", tasksH.DesignBuild)

			r.Post("/tasks/{id}/design/save", tasksH.RetryDesignSave)
			r.Post("/tasks/{id}/design/follow-up", tasksH.FollowUp)
			r.Get("/tasks/{id}/design/links", tasksH.DesignLinks)
			r.Get("/tasks/{id}/review-brief", handlers.NewReviewBriefHandler(q, briefCache).Get)
			r.Get("/tasks/{id}/autonomy-decision", handlers.NewAutonomyHandler(q).GetDecision)
			r.Post("/tasks/{id}/autonomy/hold", tasksH.HoldAutonomy)
			r.Post("/tasks/{id}/autonomy/undo", tasksH.UndoAutonomy)
			r.Get("/tasks/{id}/autonomy/suggestions", tasksH.AutonomySuggestions)
			r.Post("/tasks/{id}/autonomy/should-have-asked", tasksH.ShouldHaveAsked)
			r.Get("/autonomy/ask-rules", autonomyRulesH.List)
			r.Post("/autonomy/ask-rules", autonomyRulesH.Create)
			r.Patch("/autonomy/ask-rules/{id}", autonomyRulesH.Update)
			r.Delete("/autonomy/ask-rules/{id}", autonomyRulesH.Delete)
			r.Get("/workflows/{id}/labels/{label}/autonomy/history", autonomyRulesH.History)
			r.Get("/autonomy/rule-proposals", autonomyProposalsH.List)
			r.Post("/autonomy/rule-proposals/{id}/accept", autonomyProposalsH.Accept)
			r.Post("/autonomy/rule-proposals/{id}/dismiss", autonomyProposalsH.Dismiss)
			r.Post("/workflows/{id}/labels/{label}/autonomy/proposals/run", autonomyProposalsH.StartRun)
			r.Get("/workflows/{id}/labels/{label}/autonomy/proposal-runs", autonomyProposalsH.ListRuns)
			r.Get("/settings/autonomy", autonomySettingsH.Get)
			r.Get("/settings/intake-assistant", intakeH.GetSettings)
			r.Put("/settings/intake-assistant", intakeH.UpdateSettings)
			r.Get("/tasks/{id}/intake-check", intakeH.Get)
			r.Post("/tasks/{id}/intake-check", intakeH.Start)
			r.Put("/settings/autonomy", autonomySettingsH.Update)
			r.Get("/tasks/{id}/pr-url", tasksH.PRURL)
			r.Post("/tasks/{id}/pr", tasksH.CreatePR)
			r.Post("/tasks/{id}/side-effects/retry", tasksH.RetrySideEffects)
			r.Delete("/tasks/{id}/side-effects", tasksH.DismissSideEffects)
			r.Post("/tasks/{id}/source-update/apply", tasksH.ApplySourceUpdate)
			r.Delete("/tasks/{id}/source-update", tasksH.DiscardSourceUpdate)
			r.Get("/tasks/{id}/github-status", tasksH.GitHubStatus)
			r.Patch("/tasks/{id}/git-state", tasksH.UpdateGitState)
			r.Patch("/tasks/{id}/pause", tasksH.SetPaused)
			r.Patch("/tasks/{id}/always-ask", tasksH.SetAlwaysAsk)
			r.Patch("/tasks/{id}/archive", tasksH.SetArchived)

			// Peer task dependencies (dispatch gate)
			r.Get("/tasks/{id}/dependencies", depsH.List)
			r.Post("/tasks/{id}/dependencies", depsH.Add)
			r.Delete("/tasks/{id}/dependencies/{dep_id}", depsH.Remove)

			// Agent-driven subtasks (create_subtask MCP tool posts here live)
			r.Post("/tasks/{id}/subtasks", subtasksH.Create)

			// Task templates — pre-filled title/description/type for recurring work
			r.Get("/templates", templatesH.List)
			r.Post("/templates", templatesH.Create)
			r.Get("/templates/{id}", templatesH.Get)
			r.Put("/templates/{id}", templatesH.Update)
			r.Delete("/templates/{id}", templatesH.Delete)

			// Repo lessons: curated cross-task knowledge injected into agent prompts
			r.Get("/repos/{id}/lessons", lessonsH.ListForRepo)
			r.Post("/repos/{id}/lessons", lessonsH.CreateForRepo)
			r.Get("/lessons", lessonsH.ListGlobal)
			r.Post("/lessons", lessonsH.CreateGlobal)
			r.Patch("/lessons/{id}", lessonsH.Update)
			r.Post("/lessons/{id}/dismiss", lessonDistillH.Dismiss)
			r.Post("/repos/{id}/lessons/distill", lessonDistillH.StartRun)
			r.Get("/repos/{id}/lessons/distill-runs", lessonDistillH.ListRuns)
			r.Delete("/lessons/{id}", lessonsH.Delete)

			// Task schedules — fire a template on a cron expression against a repo
			r.Get("/schedules", schedulesH.List)
			r.Post("/schedules", schedulesH.Create)
			r.Get("/schedules/{id}", schedulesH.Get)
			r.Put("/schedules/{id}", schedulesH.Update)
			r.Delete("/schedules/{id}", schedulesH.Delete)

			// Intake routing rules — match->apply rules evaluated at
			// task-creation time for the issue-import and schedule sources
			// (see internal/intake and migration 051)
			r.Get("/intake-rules", intakeRulesH.List)
			r.Post("/intake-rules", intakeRulesH.Create)
			r.Post("/intake-rules/preview", intakeRulesH.Preview)
			r.Get("/intake-rules/{id}", intakeRulesH.Get)
			r.Put("/intake-rules/{id}", intakeRulesH.Update)
			r.Delete("/intake-rules/{id}", intakeRulesH.Delete)

			// Automation recipes: one-click presets expanding into templates,
			// schedules and intake endpoints/rules (see internal/recipes)
			r.Get("/automation-recipes", recipesH.List)
			r.Post("/automation-recipes/{id}/install", recipesH.Install)
			r.Delete("/automation-recipes/{id}", recipesH.Remove)

			// Intake webhook endpoints CRUD (the receiver is mounted outside
			// BearerAuth above).
			r.Get("/intake-endpoints", intakeEndpointsH.List)
			r.Post("/intake-endpoints", intakeEndpointsH.Create)
			r.Get("/intake-endpoints/{id}", intakeEndpointsH.Get)
			r.Put("/intake-endpoints/{id}", intakeEndpointsH.Update)
			r.Delete("/intake-endpoints/{id}", intakeEndpointsH.Delete)
			r.Post("/intake-endpoints/{id}/rotate-secret", intakeEndpointsH.RotateSecret)
			r.Post("/intake-endpoints/{id}/test", intakeEndpointsH.Test)

			// Inline diff review comments — persisted, injected into agent prompts while open
			r.Get("/tasks/{id}/review-comments", reviewH.List)
			r.Post("/tasks/{id}/review-comments", reviewH.Create)
			r.Patch("/tasks/{id}/review-comments/{comment_id}", reviewH.Update)
			r.Delete("/tasks/{id}/review-comments/{comment_id}", reviewH.Delete)

			// Interactive chat sessions — free-form conversations against a repo,
			// separate from the task/workflow state machine (see agent.TerminalManager).
			// The session's interactive CLI runs in a PTY streamed over the
			// /terminal WebSocket (raw bytes) is mounted above, outside this
			// group, with ?ticket= auth like /ws.
			r.Get("/chat/sessions", chatH.List)
			r.Post("/chat/sessions", chatH.Create)
			r.Get("/chat/sessions/{id}", chatH.Get)
			r.Delete("/chat/sessions/{id}", chatH.Delete)

			// GitHub auth status (used by the frontend to warn when gh credentials are absent)
			r.Get("/github/auth-status", handlers.GitHubAuthStatus)

			// Provider / onboarding health — checks CLI binaries, API keys, MCP
			// sidecar, gh auth, REPO_BASE_DIR, and automatic-backup config so
			// first-run misconfiguration is visible at a glance instead of
			// surfacing as failed agent runs.
			r.Get("/health/providers", healthH.Providers)
			r.Post("/health/providers/{provider}/resume", healthH.ResumeProvider)

			// Streams a consistent point-in-time database snapshot (VACUUM INTO)
			// as application/octet-stream. Plain bearer-gated; see docs/backup.md.
			r.Get("/backup", backupH.Backup)

			// Automatic local-backup scheduler settings (interval/retention
			// count) — see docs/backup.md. Whether the scheduler is enabled at
			// all remains a deploy-time choice (BACKUP_DIR).
			r.Get("/backup/settings", backupSettingsH.Get)
			r.Put("/backup/settings", backupSettingsH.Update)

			// Agent-log retention pruner settings (retention days / run
			// interval) — see docs/backup.md#agent-log-retention. Unlike
			// backup, there's no separate deploy-time enable gate: days=0
			// fully disables cleanup via this settings row alone.
			r.Get("/log-retention/settings", logRetentionSettingsH.Get)
			r.Put("/log-retention/settings", logRetentionSettingsH.Update)

			// User-editable per-model USD pricing table used to estimate
			// anthropic/llm run costs (see internal/agent/providers/pricing.go).
			// PUT replaces the whole table (add/remove rows are expressed
			// client-side as a new full list); unlisted models fall back to
			// the hardcoded map.
			r.Get("/settings/pricing", modelPricingH.List)
			r.Put("/settings/pricing", modelPricingH.Update)
			r.Get("/settings/pricing/unpriced", modelPricingH.ListUnpriced)

			// Global cost-warning early-threshold (see
			// internal/agent/providers/cost_watchdog.go and
			// Dispatcher.resolveCostWarnRatio) — the fraction of a task's
			// effective cost budget at which task.cost_warning fires ahead of
			// the hard kill/exhaustion at 1.0. Read fresh on every relevant
			// check, so a change here takes effect without a restart.
			r.Get("/settings/cost-warning", costWarningSettingsH.Get)
			r.Put("/settings/cost-warning", costWarningSettingsH.Update)

			// Whether agents get the server GitHub token (gh / git push).
			r.Get("/settings/agent-github", agentGitHubSettingsH.Get)
			r.Put("/settings/agent-github", agentGitHubSettingsH.Update)

			// Label history — audit trail of transitions (who/what triggered them)
			r.Get("/tasks/{id}/label-history", tasksH.ListLabelHistory)

			// Ingested source-issue comment thread (see tasksource.Importer)
			r.Get("/tasks/{id}/source-comments", tasksH.ListSourceComments)
			// Human replies to waiting_human runs (for "Remember for this repo").
			r.Get("/tasks/{id}/human-decisions", tasksH.ListHumanDecisions)

			// Mints a short-lived, single-use ticket for authenticating the
			// WebSocket upgrade (GET /ws?ticket=...) without putting the
			// long-lived API token in the URL. Bearer-gated: minting a ticket
			// requires already holding the token. See docs/websocket.md.
			r.Post("/ws-ticket", wsTicketH.IssueTicket)

			// Agent runs
			r.Get("/tasks/{id}/runs", tasksH.ListRuns)
			r.Get("/tasks/{id}/verifications", tasksH.ListVerifications)
			r.Get("/tasks/{id}/previews", tasksH.ListPreviews)
			r.Get("/tasks/{id}/runs/{run_id}", tasksH.GetRun)
			r.Get("/tasks/{id}/runs/{run_id}/logs", tasksH.GetRunLogs)
			r.Get("/tasks/{id}/runs/{run_id}/logs/archive", tasksH.GetRunLogArchive)
			r.Post("/tasks/{id}/runs/{run_id}/cancel", tasksH.CancelRun)
			r.Post("/tasks/{id}/runs/{run_id}/reply", tasksH.ReplyRun)
			r.Post("/tasks/{id}/runs/{run_id}/steer", tasksH.SteerRun)

			// Workflows
			r.Get("/workflows", workflowsH.List)
			r.Post("/workflows", workflowsH.Create)
			r.Get("/workflows/{id}", workflowsH.Get)
			r.Put("/workflows/{id}", workflowsH.Update)
			r.Delete("/workflows/{id}", workflowsH.Delete)
			r.Get("/workflows/{id}/export.yaml", workflowsH.ExportWorkflowYAML)
			r.Put("/workflows/{id}/yaml", workflowsH.UpdateWorkflowYAML)
			r.Post("/workflows/{id}/labels/{label}/autonomy/backtest", handlers.NewAutonomyHandler(q).Backtest)
			r.Post("/workflows/import", workflowsH.ImportWorkflowYAML)

			// Agent configs
			r.Get("/agents", agentsH.List)
			r.Post("/agents", agentsH.Create)
			r.Get("/agents/{id}", agentsH.Get)
			r.Put("/agents/{id}", agentsH.Update)
			r.Patch("/agents/{id}", agentsH.Patch)
			r.Get("/agents/{id}/versions", agentsH.ListVersions)
			r.Get("/agents/{id}/versions/{version}", agentsH.GetVersion)
			r.Post("/agents/{id}/versions/{version}/restore", agentsH.RestoreVersion)
			r.Get("/agents/{id}/experiments", agentsH.ListExperiments)
			r.Post("/agents/{id}/experiments", agentsH.StartExperiment)
			r.Get("/agents/{id}/experiments/{experimentId}", agentsH.GetExperiment)
			r.Post("/agents/{id}/experiments/{experimentId}/stop", agentsH.StopExperiment)
			r.Post("/agents/{id}/experiments/{experimentId}/promote", agentsH.PromoteExperiment)
			r.Delete("/agents/{id}", agentsH.Delete)
			r.Get("/agents/models", agentsH.GetModels)
			r.Get("/agents/claude-options", agentsH.GetClaudeOptions)

			// Provider configs
			r.Get("/providers/usage", providersH.Usage)
			r.Get("/provider-configs", providersH.List)
			r.Post("/provider-configs", providersH.Create)
			r.Get("/provider-configs/{id}", providersH.Get)
			r.Put("/provider-configs/{id}", providersH.Update)
			r.Delete("/provider-configs/{id}", providersH.Delete)

			// Repos
			r.Get("/repos", reposH.List)
			r.Post("/repos", reposH.Create)
			r.Get("/repos/{id}", reposH.Get)
			r.Patch("/repos/{id}", reposH.Update)
			r.Delete("/repos/{id}", reposH.Delete)
			r.Post("/repos/{id}/clone/retry", reposH.RetryClone)
			r.Get("/repos/{id}/tree", reposH.Tree)
			r.Post("/repos/{id}/runtime/detect", reposH.Detect)
			r.Post("/repos/{id}/verify/try", reposH.TryVerify)
			r.Get("/repos/{id}/verify/try", reposH.GetVerifyTry)
			r.Post("/repos/{id}/verify/suggest", reposH.SuggestVerify)
			r.Post("/repos/{id}/verify/suggest-ai", verifySuggestH.Ask)
			r.Get("/repos/{id}/runtime/ci-check", reposH.RuntimeCICheck)

			// Repo map: generated codebase guide (docs/repo-map.md)
			r.Get("/repos/{id}/map", repoMapH.Get)
			r.Put("/repos/{id}/map/config", repoMapH.UpdateConfig)
			r.Post("/repos/{id}/map/generate", repoMapH.Generate)
			r.Get("/repos/{id}/map/runs", repoMapH.ListRuns)
			r.Get("/settings/repo-map", repoMapH.GetSettings)
			r.Put("/settings/repo-map", repoMapH.UpdateSettings)

			// Skills library (admin config; deliberately absent from scopedtoken routes)
			r.Get("/skills", skillsH.List)
			r.Post("/skills", skillsH.Create)
			r.Get("/skills/{id}", skillsH.Get)
			r.Patch("/skills/{id}", skillsH.Update)
			r.Delete("/skills/{id}", skillsH.Delete)
			r.Get("/agents/{id}/skills", skillsH.ListForAgent)
			r.Put("/agents/{id}/skills", skillsH.SetForAgent)
			r.Get("/repos/{id}/skills", skillsH.ListForRepo)
			r.Put("/repos/{id}/skills", skillsH.SetForRepo)

			// Dashboard
			needsMeH := handlers.NewNeedsMeHandler(q)
			needsMeH.SetBriefCache(briefCache)
			r.Get("/needs-me", needsMeH.List)
			r.Get("/dashboard", dashH.Get)
			r.Get("/dashboard/cost-by-task", dashH.CostByTask)
			r.Get("/dashboard/outcome-quality", outcomeQualityH.Get)
		})
	})

	return r
}
