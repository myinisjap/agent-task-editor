package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/prreview"
	"github.com/myinisjap/agent-task-editor/backend/internal/runtimeci"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/verifysuggest"
)

// RepoEventPublisher publishes repo lifecycle events (e.g. async clone
// completion) to connected WebSocket clients. Satisfied by *ws.Hub.
type RepoEventPublisher interface {
	Publish(eventType string, payload any)
}

type ReposHandler struct {
	q           *gen.Queries
	repoBaseDir string // host-side base dir; paths under it are rewritten to /repos inside the container
	pub         RepoEventPublisher
	verifyTry   VerifyTryService
}

func NewReposHandler(q *gen.Queries, repoBaseDir string, pub RepoEventPublisher) *ReposHandler {
	return &ReposHandler{q: q, repoBaseDir: repoBaseDir, pub: pub}
}

// List returns a page of repos, newest first. Query parameters:
//   - limit: page size (default 200, capped at 500)
//   - after: cursor (the id of the last repo from the previous page)
//
// The body is a plain JSON array. When more repos remain, the id to pass as
// the next ?after= cursor is returned in the X-Next-Cursor header.
func (h *ReposHandler) List(w http.ResponseWriter, r *http.Request) {
	limit := parsePageLimit(r.URL.Query().Get("limit"), defaultConfigPageLimit, maxConfigPageLimit)
	repos, err := h.q.ListReposPage(r.Context(), gen.ListReposPageParams{
		Column1: r.URL.Query().Get("after"),
		Limit:   int64(limit) + 1,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(repos) > limit {
		repos = repos[:limit]
		w.Header().Set("X-Next-Cursor", repos[len(repos)-1].ID)
	}
	out := make([]repoResponse, len(repos))
	for i, rp := range repos {
		out[i] = newRepoResponse(rp)
	}
	JSON(w, http.StatusOK, out)
}

func (h *ReposHandler) Get(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	JSON(w, http.StatusOK, newRepoResponse(repo))
}

// repoResponse is the JSON wire format for gen.Repo. The embedded sqlc row
// stores boolean columns as int64 (0/1); the shadowing bool fields below make
// the API emit real JSON true/false, matching what request bodies accept.
type repoResponse struct {
	gen.Repo
	IssueSyncEnabled              bool     `json:"issue_sync_enabled"`
	IssueWritebackEnabled         bool     `json:"issue_writeback_enabled"`
	PrReviewAutoTransitionEnabled bool     `json:"pr_review_auto_transition_enabled"`
	IssueCommentSyncEnabled       bool     `json:"issue_comment_sync_enabled"`
	PrReviewEnabled               bool     `json:"pr_review_enabled"`
	PrReviewSkipDrafts            bool     `json:"pr_review_skip_drafts"`
	PrReviewAuthorAssocs          []string `json:"pr_review_author_assocs"`
	ReviewReplyEnabled            bool     `json:"review_reply_enabled"`
	ReviewReplyResolveEnabled     bool     `json:"review_reply_resolve_enabled"`
}

// newRepoResponse converts a stored repo row into its API representation.
func newRepoResponse(r gen.Repo) repoResponse {
	return repoResponse{
		Repo:                          r,
		IssueSyncEnabled:              r.IssueSyncEnabled != 0,
		IssueWritebackEnabled:         r.IssueWritebackEnabled != 0,
		PrReviewAutoTransitionEnabled: r.PrReviewAutoTransitionEnabled != 0,
		IssueCommentSyncEnabled:       r.IssueCommentSyncEnabled != 0,
		PrReviewEnabled:               r.PrReviewEnabled != 0,
		PrReviewSkipDrafts:            r.PrReviewSkipDrafts != 0,
		PrReviewAuthorAssocs:          prreview.ParseAssociations(r.PrReviewAuthorAssocs),
		ReviewReplyEnabled:            r.ReviewReplyEnabled != 0,
		ReviewReplyResolveEnabled:     r.ReviewReplyResolveEnabled != 0,
	}
}

// createRepoBody is the decoded request payload for ReposHandler.Create.
type createRepoBody struct {
	prReviewBody
	Name                          string  `json:"name"`
	Path                          string  `json:"path"`
	RemoteURL                     *string `json:"remote_url"`
	WorkflowID                    *string `json:"workflow_id"`
	IssueSyncEnabled              bool    `json:"issue_sync_enabled"`
	IssueSyncLabel                string  `json:"issue_sync_label"`
	IssueWritebackEnabled         bool    `json:"issue_writeback_enabled"`
	IssueWritebackLabel           string  `json:"issue_writeback_label"`
	PrReviewAutoTransitionEnabled bool    `json:"pr_review_auto_transition_enabled"`
	IssueSyncUpdatePolicy         string  `json:"issue_sync_update_policy"`
	IssueSyncGoneAction           string  `json:"issue_sync_gone_action"`
	IssueSyncGoneLabel            string  `json:"issue_sync_gone_label"`
	IssueCommentSyncEnabled       bool    `json:"issue_comment_sync_enabled"`
	ReviewReplyEnabled            bool    `json:"review_reply_enabled"`
	ReviewReplyResolveEnabled     bool    `json:"review_reply_resolve_enabled"`
	// MaxConcurrentRuns is an optional per-repo cap on concurrent agent runs
	// (nil/omitted = no repo-specific cap; the dispatcher falls back to the
	// global MAX_WORKERS). See resolveMaxConcurrentRuns.
	MaxConcurrentRuns *int64 `json:"max_concurrent_runs"`
	// RuntimeLanguages is the repo's per-language toolchain pins (see
	// runtime.ParsePins). Omitted/empty = unconfigured, preserving today's
	// spawn behavior exactly (§4.1 byte-identical). Validated and
	// re-serialized to JSON for storage by resolveRuntimeLanguages.
	RuntimeLanguages []runtime.Pin `json:"runtime_languages"`
	// VerifyCommand / VerifyTimeoutSeconds configure the authoritative
	// post-run verification (see resolveVerify). Omitted = no command / the
	// default timeout.
	VerifyCommand            *string `json:"verify_command"`
	VerifyTimeoutSeconds     *int64  `json:"verify_timeout_seconds"`
	PreviewCommand           *string `json:"preview_command"`
	PreviewRoutes            *string `json:"preview_routes"`
	PreviewPathsGlob         *string `json:"preview_paths_glob"`
	DesignKitPaths           *string `json:"design_kit_paths"`
	AutoMergeMode            *string `json:"auto_merge_mode"`
	AutoMergeMethod          *string `json:"auto_merge_method"`
	AutoMergeWithoutApproval *bool   `json:"auto_merge_without_approval"`
}

func (h *ReposHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body createRepoBody
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	remoteURL := ""
	if body.RemoteURL != nil {
		remoteURL = strings.TrimSpace(*body.RemoteURL)
	}

	// Expand ~ to the home directory so users can type ~/foo paths.
	if strings.HasPrefix(body.Path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			body.Path = filepath.Join(home, body.Path[2:])
		}
	}

	// Auto-derive name from remote URL if not provided.
	if body.Name == "" && remoteURL != "" {
		if _, derived, ok := forge.ForRemote(remoteURL); ok {
			body.Name = derived
		}
	}

	// Auto-clone when no local path is provided. The git clone itself runs
	// asynchronously (see cloneRepoAsync below); here we only validate inputs and
	// derive the destination path.
	isClone := body.Path == ""
	if isClone {
		destPath, ok := h.resolveCloneDestination(w, remoteURL, body.Name)
		if !ok {
			return
		}
		body.Path = destPath
	}

	// name must be known by now.
	if body.Name == "" {
		Err(w, http.StatusBadRequest, "name is required (or provide a GitHub remote_url for auto-detection)")
		return
	}

	if !isClone && !h.validateExistingRepoPath(w, r, body.Path) {
		return
	}

	issueSyncEnabled, issueWritebackEnabled, ok := resolveIssueFlags(w, &body, remoteURL)
	if !ok {
		return
	}

	prReviewAutoTransitionEnabled := int64(0)
	if body.PrReviewAutoTransitionEnabled {
		if remoteURL == "" {
			Err(w, http.StatusBadRequest, "PR review auto-transition requires a GitHub remote_url")
			return
		}
		prReviewAutoTransitionEnabled = 1
	}

	issueSyncUpdatePolicy, ok := resolveIssueSyncUpdatePolicy(w, body.IssueSyncUpdatePolicy)
	if !ok {
		return
	}

	issueSyncGoneLabel := strings.TrimSpace(body.IssueSyncGoneLabel)
	issueSyncGoneAction, ok := resolveIssueSyncGoneAction(w, body.IssueSyncGoneAction, issueSyncGoneLabel)
	if !ok {
		return
	}

	issueCommentSyncEnabled := int64(0)
	if body.IssueCommentSyncEnabled {
		issueCommentSyncEnabled = 1
	}

	maxConcurrentRuns, ok := resolveMaxConcurrentRuns(w, body.MaxConcurrentRuns)
	if !ok {
		return
	}

	runtimeLanguages, ok := resolveRuntimeLanguages(w, body.RuntimeLanguages)
	if !ok {
		return
	}

	verifyCommand, verifyTimeout, ok := resolveVerify(w, body.VerifyCommand, body.VerifyTimeoutSeconds, "", defaultVerifyTimeoutSeconds)
	if !ok {
		return
	}

	pv, ok := resolvePreview(w, body.PreviewCommand, body.PreviewRoutes, body.PreviewPathsGlob, previewSettings{})
	if !ok {
		return
	}

	designKit, ok := resolveDesignKitPaths(w, body.DesignKitPaths, "")
	if !ok {
		return
	}

	prCur := gen.Repo{PrReviewAuthorAssocs: `["OWNER","MEMBER","COLLABORATOR"]`, PrReviewSkipDrafts: 1}
	prParams, ok := h.resolvePRReview(w, r, body.prReviewBody, prCur, remoteURL != "")
	if !ok {
		return
	}
	autoMergeMode, autoMergeMethod, ok := resolveAutoMerge(w, body.AutoMergeMode, body.AutoMergeMethod, "", "")
	if !ok {
		return
	}

	repo, err := h.q.CreateRepo(r.Context(), gen.CreateRepoParams{
		ID:                            uuid.NewString(),
		Name:                          body.Name,
		Path:                          body.Path,
		RemoteUrl:                     body.RemoteURL,
		WorkflowID:                    body.WorkflowID,
		IssueSyncEnabled:              issueSyncEnabled,
		IssueSyncLabel:                strings.TrimSpace(body.IssueSyncLabel),
		IssueWritebackEnabled:         issueWritebackEnabled,
		IssueWritebackLabel:           strings.TrimSpace(body.IssueWritebackLabel),
		PrReviewAutoTransitionEnabled: prReviewAutoTransitionEnabled,
		IssueSyncUpdatePolicy:         issueSyncUpdatePolicy,
		IssueSyncGoneAction:           issueSyncGoneAction,
		IssueSyncGoneLabel:            issueSyncGoneLabel,
		IssueCommentSyncEnabled:       issueCommentSyncEnabled,
		MaxConcurrentRuns:             maxConcurrentRuns,
		RuntimeLanguages:              runtimeLanguages,
		VerifyCommand:                 verifyCommand,
		VerifyTimeoutSeconds:          verifyTimeout,
		PreviewCommand:                pv.Command,
		PreviewRoutes:                 pv.Routes,
		PreviewPathsGlob:              pv.PathsGlob,
		AutoMergeMode:                 autoMergeMode,
		AutoMergeMethod:               autoMergeMethod,
		AutoMergeWithoutApproval:      boolToInt(body.AutoMergeWithoutApproval != nil && *body.AutoMergeWithoutApproval),
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	if designKit != "" {
		updated, err := h.q.SetRepoDesignKitPaths(r.Context(), gen.SetRepoDesignKitPathsParams{DesignKitPaths: designKit, ID: repo.ID})
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		repo = updated
	}

	if body.ReviewReplyEnabled || body.ReviewReplyResolveEnabled {
		if updated, err := h.q.SetRepoReviewReplySettings(r.Context(), gen.SetRepoReviewReplySettingsParams{
			ReviewReplyEnabled:        boolToInt(body.ReviewReplyEnabled),
			ReviewReplyResolveEnabled: boolToInt(body.ReviewReplyResolveEnabled),
			ID:                        repo.ID,
		}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		} else {
			repo = updated
		}
	}

	if body.any() {
		prParams.ID = repo.ID
		if repo, err = h.q.SetRepoPRReview(r.Context(), prParams); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if isClone {
		h.startAsyncClone(r, &repo, remoteURL, body.Path)
	} else {
		setClaudeTrust(r.Context(), body.Path)
	}
	if runtimeLanguages != "" {
		h.prewarmRuntime(repo.ID, repo.Path, runtimeLanguages)
	}
	JSON(w, http.StatusCreated, newRepoResponse(repo))
}

// resolveCloneDestination validates the auto-clone inputs and derives the clone
// destination path under repoBaseDir. It writes the 400 response and returns
// ok=false on the first violation.
func (h *ReposHandler) resolveCloneDestination(w http.ResponseWriter, remoteURL, name string) (destPath string, ok bool) {
	if remoteURL == "" {
		Err(w, http.StatusBadRequest, "path or remote_url is required")
		return "", false
	}
	if h.repoBaseDir == "" {
		Err(w, http.StatusBadRequest, "repo_base_dir must be configured on the server to enable auto-cloning")
		return "", false
	}

	// Derive the clone destination from the parsed name (org/repo) or fall back
	// to the last path segment of the remote URL.
	cloneSubdir := name
	if cloneSubdir == "" {
		// Name not yet known; use last segment of URL as subdir.
		seg := remoteURL[strings.LastIndex(remoteURL, "/")+1:]
		cloneSubdir = strings.TrimSuffix(seg, ".git")
	}
	destPath = filepath.Join(h.repoBaseDir, cloneSubdir)

	// Validate destPath is within repoBaseDir BEFORE any filesystem operations
	// to prevent path traversal via a crafted name or URL segment (e.g. "../../etc").
	// The destination doesn't exist yet, so this is a lexical (cleaned-path)
	// check; withinBaseDir's symlink resolution is for already-existing paths.
	cleanDest := filepath.Clean(destPath)
	cleanBase := filepath.Clean(h.repoBaseDir)
	sep := string(os.PathSeparator)
	if cleanDest != cleanBase && !strings.HasPrefix(cleanDest+sep, cleanBase+sep) {
		Err(w, http.StatusBadRequest, "derived clone path is outside the allowed base directory")
		return "", false
	}

	// Only allow https:// and git@ schemes to avoid unexpected behaviour.
	if !strings.HasPrefix(remoteURL, "https://") && !strings.HasPrefix(remoteURL, "git@") {
		Err(w, http.StatusBadRequest, "remote_url must use https:// or git@ scheme")
		return "", false
	}

	// Refuse to clone over an existing directory — the async clone would fail
	// anyway, and this keeps the error synchronous and clear.
	if _, err := os.Stat(destPath); err == nil {
		Err(w, http.StatusBadRequest, "clone destination already exists")
		return "", false
	}

	return destPath, true
}

// validateExistingRepoPath enforces the base-dir restriction (resolving symlinks,
// consistent with Update) and verifies path is a git repository before persisting.
// It writes the 400 response and returns false on failure. Only used for the
// existing-local-path branch; the clone path skips both checks since the
// directory doesn't exist yet.
func (h *ReposHandler) validateExistingRepoPath(w http.ResponseWriter, r *http.Request, path string) bool {
	if h.repoBaseDir != "" && !withinBaseDir(path, h.repoBaseDir) {
		Err(w, http.StatusBadRequest, "repo path is outside the allowed base directory")
		return false
	}
	if err := gitcmd.Run(r.Context(), path, "rev-parse", "--git-dir"); err != nil {
		Err(w, http.StatusBadRequest, "path is not a git repository")
		return false
	}
	return true
}

// resolveIssueFlags validates and resolves the issue-sync and issue-writeback
// flags to their 0/1 column values. It writes the 400 response and returns
// ok=false on the first violation.
func resolveIssueFlags(w http.ResponseWriter, body *createRepoBody, remoteURL string) (issueSyncEnabled, issueWritebackEnabled int64, ok bool) {
	if body.IssueSyncEnabled {
		if remoteURL == "" {
			Err(w, http.StatusBadRequest, "issue sync requires a GitHub remote_url")
			return 0, 0, false
		}
		if body.WorkflowID == nil || *body.WorkflowID == "" {
			Err(w, http.StatusBadRequest, "issue sync requires a workflow (imported issues become tasks in that workflow)")
			return 0, 0, false
		}
		issueSyncEnabled = 1
	}
	if body.IssueWritebackEnabled {
		if remoteURL == "" {
			Err(w, http.StatusBadRequest, "issue write-back requires a GitHub remote_url")
			return 0, 0, false
		}
		issueWritebackEnabled = 1
	}
	return issueSyncEnabled, issueWritebackEnabled, true
}

// resolveIssueSyncUpdatePolicy validates the conflict policy for propagating
// upstream issue field/comment drift to an already-imported task. Empty is
// accepted and resolved to the documented default "gate" — matching how
// tasksource's update-permission predicate treats "" (see AGENTS.md /
// issue #264 phase 1's carry-over hazard notes: this column must never be
// written as a bare "" by the API, or its DB default is defeated). Writes
// the 400 response and returns ok=false for any other unrecognized value.
func resolveIssueSyncUpdatePolicy(w http.ResponseWriter, policy string) (resolved string, ok bool) {
	switch policy {
	case "":
		return "gate", true
	case "gate", "always", "never":
		return policy, true
	default:
		Err(w, http.StatusBadRequest, "issue_sync_update_policy must be one of: gate, always, never")
		return "", false
	}
}

// resolveIssueSyncGoneAction validates the reconciliation action taken when
// an imported issue closes or stops matching the sync filter. Empty resolves
// to the documented default "flag". "move" additionally requires a non-empty
// goneLabel (the transition target) — writes the 400 response and returns
// ok=false otherwise.
func resolveIssueSyncGoneAction(w http.ResponseWriter, action, goneLabel string) (resolved string, ok bool) {
	if action == "" {
		action = "flag"
	}
	switch action {
	case "flag", "archive", "move":
	default:
		Err(w, http.StatusBadRequest, "issue_sync_gone_action must be one of: flag, archive, move")
		return "", false
	}
	if action == "move" && goneLabel == "" {
		Err(w, http.StatusBadRequest, "issue_sync_gone_label is required when issue_sync_gone_action is 'move'")
		return "", false
	}
	return action, true
}

// resolveMaxConcurrentRuns validates the optional per-repo concurrency cap.
// nil (omitted or explicitly null) means "no repo-specific cap" — preserved
// as nil so the dispatcher falls back to the global MAX_WORKERS, matching
// the "unset limit preserves today's behavior exactly" acceptance criterion.
// A provided value must be a positive integer; 0 or negative is rejected
// rather than silently treated as unlimited, since '0 means unlimited' is
// used elsewhere in this codebase (e.g. max_retries) and would be a
// confusing inconsistency here.
func resolveMaxConcurrentRuns(w http.ResponseWriter, v *int64) (resolved *int64, ok bool) {
	if v == nil {
		return nil, true
	}
	if *v <= 0 {
		Err(w, http.StatusBadRequest, "max_concurrent_runs must be a positive integer, or omitted/null to use the global default")
		return nil, false
	}
	return v, true
}

const (
	defaultVerifyTimeoutSeconds = 600
	maxVerifyTimeoutSeconds     = 3600
	maxVerifyCommandLen         = 4096
)

// resolveVerify validates the verify_command / verify_timeout_seconds request
// fields. A nil field keeps the supplied current value (the default on create).
// The command is run through `sh -c` by the pool (as the agent user), so it is
// only length- and NUL-checked here; it is trusted repo configuration.
func resolveVerify(w http.ResponseWriter, cmd *string, timeout *int64, curCmd string, curTimeout int64) (string, int64, bool) {
	command, secs := curCmd, curTimeout
	if secs <= 0 {
		secs = defaultVerifyTimeoutSeconds
	}
	if cmd != nil {
		command = strings.TrimSpace(*cmd)
		if !validVerifyCommand(command) {
			Err(w, http.StatusBadRequest, fmt.Sprintf("verify_command must be at most %d characters and contain no NUL bytes", maxVerifyCommandLen))
			return "", 0, false
		}
	}
	if timeout != nil {
		if !validVerifyTimeout(*timeout) {
			Err(w, http.StatusBadRequest, fmt.Sprintf("verify_timeout_seconds must be between 1 and %d", maxVerifyTimeoutSeconds))
			return "", 0, false
		}
		secs = *timeout
	}
	return command, secs, true
}

const (
	verifyModeInherit  = "inherit"
	verifyModeCustom   = "custom"
	verifyModeDisabled = "disabled"
)

// resolveLabelVerify validates a workflow label's verify override and returns
// the normalised (mode, command) to store: an empty mode is inherit; custom
// requires a command; inherit and disabled drop any command.
func resolveLabelVerify(label, mode, command string) (string, string, error) {
	command = strings.TrimSpace(command)
	switch mode {
	case "", verifyModeInherit:
		return verifyModeInherit, "", nil
	case verifyModeDisabled:
		return verifyModeDisabled, "", nil
	case verifyModeCustom:
		if command == "" {
			return "", "", fmt.Errorf("label %q: verify_mode custom requires a verify_command", label)
		}
		if len(command) > maxVerifyCommandLen || strings.ContainsRune(command, 0) {
			return "", "", fmt.Errorf("label %q: verify_command must be at most %d characters and contain no NUL bytes", label, maxVerifyCommandLen)
		}
		return verifyModeCustom, command, nil
	}
	return "", "", fmt.Errorf("label %q: verify_mode must be one of inherit, custom, disabled", label)
}

// resolveRuntimeLanguages validates the wire-shape runtime_languages pins
// (each against runtime.ParsePins' language allowlist + version regex, via a
// round-trip through JSON so both API and DB share one validator) and
// re-serializes them to the JSON string the repos.runtime_languages column
// stores. A nil/empty slice resolves to "" — the documented "unconfigured"
// value that keeps a repo's agent spawns byte-identical to before this
// feature (§4.1). Writes the 400 response and returns ok=false on the first
// invalid pin.
func resolveRuntimeLanguages(w http.ResponseWriter, pins []runtime.Pin) (resolved string, ok bool) {
	if len(pins) == 0 {
		return "", true
	}
	encoded, err := json.Marshal(pins)
	if err != nil {
		Err(w, http.StatusBadRequest, "invalid runtime_languages")
		return "", false
	}
	if _, err := runtime.ParsePins(string(encoded)); err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return "", false
	}
	return string(encoded), true
}

// startAsyncClone marks the freshly-created repo row 'cloning' and kicks off the
// background clone. Runs in the background so a slow clone of a large repo doesn't
// exceed the server's WriteTimeout and get cut off mid-clone. The UI shows a
// spinner and refreshes on the repo.clone_done / repo.clone_failed WS event.
func (h *ReposHandler) startAsyncClone(r *http.Request, repo *gen.Repo, remoteURL, destPath string) {
	if err := h.q.SetRepoCloneStatus(r.Context(), gen.SetRepoCloneStatusParams{
		CloneStatus: "cloning",
		CloneError:  "",
		ID:          repo.ID,
	}); err != nil {
		middleware.LoggerFromContext(r.Context()).Warn("failed to mark repo cloning", "repo_id", repo.ID, "err", err)
	}
	repo.CloneStatus = "cloning"
	go h.cloneRepoAsync(repo.ID, remoteURL, destPath)
}

// cloneRepoAsync performs the git clone for an auto-cloned repo outside the HTTP
// request. On success it marks the repo 'ready' and records claude trust; on
// failure it records the error, removes the partial clone directory (so a retry
// can reuse the path), and marks the repo 'error'. Either way it publishes a WS
// event so connected boards refresh.
func (h *ReposHandler) cloneRepoAsync(repoID, remoteURL, destPath string) {
	// Detached from any request context; a generous ceiling guards against a
	// clone that hangs indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	fail := func(msg string) {
		_ = os.RemoveAll(destPath) // best-effort partial-clone cleanup
		if err := h.q.SetRepoCloneStatus(ctx, gen.SetRepoCloneStatusParams{
			CloneStatus: "error",
			CloneError:  msg,
			ID:          repoID,
		}); err != nil {
			slog.Warn("cloneRepoAsync: mark error", "repo_id", repoID, "err", err)
		}
		h.publishRepoEvent(wsevent.TypeRepoCloneFailed, repoID, "error", msg)
	}

	// Create parent directory structure (e.g. repoBaseDir/org/).
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		fail(fmt.Sprintf("failed to create parent directory: %v", err))
		return
	}
	if out, err := gitcmd.Combined(ctx, "", "clone", remoteURL, destPath); err != nil {
		fail(fmt.Sprintf("git clone failed: %s", strings.TrimSpace(string(out))))
		return
	}

	if err := h.q.SetRepoCloneStatus(ctx, gen.SetRepoCloneStatusParams{
		CloneStatus: "ready",
		CloneError:  "",
		ID:          repoID,
	}); err != nil {
		slog.Warn("cloneRepoAsync: mark ready", "repo_id", repoID, "err", err)
	}
	setClaudeTrust(ctx, destPath)
	h.publishRepoEvent(wsevent.TypeRepoCloneDone, repoID, "ready", "")
}

// publishRepoEvent broadcasts a repo clone lifecycle event to WS clients.
func (h *ReposHandler) publishRepoEvent(event, repoID, status, errMsg string) {
	if h.pub == nil {
		return
	}
	h.pub.Publish(event, wsevent.RepoClone{
		RepoID:      repoID,
		CloneStatus: status,
		CloneError:  errMsg,
	})
}

// prewarmRuntime fires a background `mise install` for a repo's newly
// saved/changed runtime pins, so the first task dispatched against this repo
// doesn't pay the cold-download cost inline (see runtime.Prep — this calls
// it with an empty worktreeDir since no task worktree exists yet at
// repo-save time; a python pin's venv creation happens per-worktree in the
// dispatcher's own prep step instead). Best-effort: failure here only means
// the first real run's prep step does the same work synchronously instead of
// having it already warm — it does not block the repo save response or fail
// the request.
func (h *ReposHandler) prewarmRuntime(repoID, repoPath, runtimeLanguagesJSON string) {
	pins, err := runtime.ParsePins(runtimeLanguagesJSON)
	if err != nil || len(pins) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runtime.InstallTimeout)
		defer cancel()
		if err := runtime.Prep(ctx, pins, ""); err != nil {
			slog.Warn("repo runtime pre-warm failed", "repo_id", repoID, "repo_path", repoPath, "err", err)
			return
		}
		slog.Info("repo runtime pre-warm completed", "repo_id", repoID)
	}()
}

// withinBaseDir reports whether path is base itself or nested under it, after
// resolving symlinks on both (falling back to a lexical clean when a path can't
// be resolved — e.g. it doesn't exist yet). Shared by Create and Update so the
// two agree on containment: a symlink under the base pointing outside it is
// rejected by both, not just Update.
func withinBaseDir(path, base string) bool {
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		realPath = filepath.Clean(path)
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		realBase = filepath.Clean(base)
	}
	sep := string(os.PathSeparator)
	return realPath == realBase || strings.HasPrefix(realPath+sep, realBase+sep)
}

func (h *ReposHandler) Update(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Fetch existing repo so we can fall back to its values for omitted fields.
	existing, err := h.q.GetRepo(r.Context(), id)
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var body struct {
		prReviewBody
		Name                          *string `json:"name"`
		Path                          *string `json:"path"`
		RemoteURL                     *string `json:"remote_url"`
		WorkflowID                    *string `json:"workflow_id"`
		IssueSyncEnabled              *bool   `json:"issue_sync_enabled"`
		IssueSyncLabel                *string `json:"issue_sync_label"`
		IssueWritebackEnabled         *bool   `json:"issue_writeback_enabled"`
		IssueWritebackLabel           *string `json:"issue_writeback_label"`
		PrReviewAutoTransitionEnabled *bool   `json:"pr_review_auto_transition_enabled"`
		IssueSyncUpdatePolicy         *string `json:"issue_sync_update_policy"`
		IssueSyncGoneAction           *string `json:"issue_sync_gone_action"`
		IssueSyncGoneLabel            *string `json:"issue_sync_gone_label"`
		IssueCommentSyncEnabled       *bool   `json:"issue_comment_sync_enabled"`
		ReviewReplyEnabled            *bool   `json:"review_reply_enabled"`
		ReviewReplyResolveEnabled     *bool   `json:"review_reply_resolve_enabled"`
		// MaxConcurrentRuns is decoded normally here (nil covers both
		// "omitted" and "explicit null" — Go's encoding/json can't tell
		// those apart even with a double pointer, since it never calls the
		// field's Unmarshaler/sets a non-nil outer pointer for a JSON
		// `null`). The two are disambiguated below via maxConcurrentRunsSet,
		// which checks for key presence in the raw JSON object instead.
		MaxConcurrentRuns *int64 `json:"max_concurrent_runs"`
		// RuntimeLanguages: presence in the request (checked below via
		// rawFields, same pattern as max_concurrent_runs) distinguishes
		// "omitted, leave untouched" from "provided, replace" — an empty
		// array is a valid, meaningful value (clears the pins back to
		// unconfigured), so it can't reuse a nil-means-omitted convention.
		RuntimeLanguages []runtime.Pin `json:"runtime_languages"`
		// Verify fields: nil (omitted) leaves the stored value untouched.
		VerifyCommand            *string `json:"verify_command"`
		VerifyTimeoutSeconds     *int64  `json:"verify_timeout_seconds"`
		PreviewCommand           *string `json:"preview_command"`
		PreviewRoutes            *string `json:"preview_routes"`
		PreviewPathsGlob         *string `json:"preview_paths_glob"`
		DesignKitPaths           *string `json:"design_kit_paths"`
		AutoMergeMode            *string `json:"auto_merge_mode"`
		AutoMergeMethod          *string `json:"auto_merge_method"`
		AutoMergeWithoutApproval *bool   `json:"auto_merge_without_approval"`
	}
	if err := json.Unmarshal(bodyBytes, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Determine whether max_concurrent_runs was present in the request body
	// at all (vs. simply absent), since a plain/double pointer can't
	// distinguish "omitted" from "explicit null" for this field. Presence +
	// nil value means "explicit null" (clear the cap); presence + non-nil
	// means "set/replace the cap"; absence means "leave existing untouched".
	var rawFields map[string]json.RawMessage
	maxConcurrentRunsSet := false
	runtimeLanguagesSet := false
	if err := json.Unmarshal(bodyBytes, &rawFields); err == nil {
		_, maxConcurrentRunsSet = rawFields["max_concurrent_runs"]
		_, runtimeLanguagesSet = rawFields["runtime_languages"]
	}

	// Merge: use provided value or fall back to existing.
	name := existing.Name
	if body.Name != nil {
		name = strings.TrimSpace(*body.Name)
	}

	path := existing.Path
	if body.Path != nil {
		path = strings.TrimSpace(*body.Path)
	}

	remoteURL := existing.RemoteUrl
	if body.RemoteURL != nil {
		trimmed := strings.TrimSpace(*body.RemoteURL)
		if trimmed == "" {
			remoteURL = nil
		} else {
			remoteURL = &trimmed
		}
	}

	workflowID := existing.WorkflowID
	if body.WorkflowID != nil {
		trimmed := strings.TrimSpace(*body.WorkflowID)
		if trimmed == "" {
			workflowID = nil
		} else {
			workflowID = &trimmed
		}
	}

	issueSyncEnabled := existing.IssueSyncEnabled
	if body.IssueSyncEnabled != nil {
		issueSyncEnabled = 0
		if *body.IssueSyncEnabled {
			issueSyncEnabled = 1
		}
	}

	issueSyncLabel := existing.IssueSyncLabel
	if body.IssueSyncLabel != nil {
		issueSyncLabel = strings.TrimSpace(*body.IssueSyncLabel)
	}

	issueWritebackEnabled := existing.IssueWritebackEnabled
	if body.IssueWritebackEnabled != nil {
		issueWritebackEnabled = 0
		if *body.IssueWritebackEnabled {
			issueWritebackEnabled = 1
		}
	}

	issueWritebackLabel := existing.IssueWritebackLabel
	if body.IssueWritebackLabel != nil {
		issueWritebackLabel = strings.TrimSpace(*body.IssueWritebackLabel)
	}

	prReviewAutoTransitionEnabled := existing.PrReviewAutoTransitionEnabled
	if body.PrReviewAutoTransitionEnabled != nil {
		prReviewAutoTransitionEnabled = 0
		if *body.PrReviewAutoTransitionEnabled {
			prReviewAutoTransitionEnabled = 1
		}
	}

	// issue_sync_update_policy / issue_sync_gone_action / issue_sync_gone_label /
	// issue_comment_sync_enabled: pointer fields so an omitted field preserves
	// the repo's existing value (see CRITICAL hazard note in issue #264 phase
	// 1 — these four columns must NEVER be defaulted to Go zero values here,
	// or every unrelated PATCH (e.g. a rename) would silently wipe a
	// configured policy back to "").
	issueSyncGoneLabel := existing.IssueSyncGoneLabel
	if body.IssueSyncGoneLabel != nil {
		issueSyncGoneLabel = strings.TrimSpace(*body.IssueSyncGoneLabel)
	}

	issueSyncUpdatePolicy := existing.IssueSyncUpdatePolicy
	if body.IssueSyncUpdatePolicy != nil {
		resolved, ok := resolveIssueSyncUpdatePolicy(w, *body.IssueSyncUpdatePolicy)
		if !ok {
			return
		}
		issueSyncUpdatePolicy = resolved
	}

	issueSyncGoneAction := existing.IssueSyncGoneAction
	if body.IssueSyncGoneAction != nil {
		resolved, ok := resolveIssueSyncGoneAction(w, *body.IssueSyncGoneAction, issueSyncGoneLabel)
		if !ok {
			return
		}
		issueSyncGoneAction = resolved
	} else if issueSyncGoneAction == "move" && issueSyncGoneLabel == "" {
		// Gone-action wasn't touched by this PATCH but is already "move", and
		// this PATCH cleared the label — re-validate so the two stay consistent.
		Err(w, http.StatusBadRequest, "issue_sync_gone_label is required when issue_sync_gone_action is 'move'")
		return
	}

	issueCommentSyncEnabled := existing.IssueCommentSyncEnabled
	if body.IssueCommentSyncEnabled != nil {
		issueCommentSyncEnabled = 0
		if *body.IssueCommentSyncEnabled {
			issueCommentSyncEnabled = 1
		}
	}

	// max_concurrent_runs: see the maxConcurrentRunsSet doc comment above.
	// Field absent from the request body preserves the existing value;
	// field present with `null` clears it back to nil (use the global
	// default); field present with a number sets/replaces it (validated
	// below).
	maxConcurrentRuns := existing.MaxConcurrentRuns
	if maxConcurrentRunsSet {
		resolved, ok := resolveMaxConcurrentRuns(w, body.MaxConcurrentRuns)
		if !ok {
			return
		}
		maxConcurrentRuns = resolved
	}

	// runtime_languages: see the runtimeLanguagesSet doc comment above.
	// Field absent preserves the existing pins; field present (even as an
	// empty array) replaces them — an empty array is how a saved config gets
	// cleared back to "unconfigured".
	runtimeLanguages := existing.RuntimeLanguages
	runtimeChanged := false
	if runtimeLanguagesSet {
		resolved, ok := resolveRuntimeLanguages(w, body.RuntimeLanguages)
		if !ok {
			return
		}
		runtimeChanged = resolved != runtimeLanguages
		runtimeLanguages = resolved
	}

	verifyCommand, verifyTimeout, ok := resolveVerify(w, body.VerifyCommand, body.VerifyTimeoutSeconds, existing.VerifyCommand, existing.VerifyTimeoutSeconds)
	if !ok {
		return
	}

	pv, ok := resolvePreview(w, body.PreviewCommand, body.PreviewRoutes, body.PreviewPathsGlob, previewSettings{existing.PreviewCommand, existing.PreviewRoutes, existing.PreviewPathsGlob})
	if !ok {
		return
	}

	designKit, ok := resolveDesignKitPaths(w, body.DesignKitPaths, existing.DesignKitPaths)
	if !ok {
		return
	}

	prParams, ok := h.resolvePRReview(w, r, body.prReviewBody, existing, remoteURL != nil && *remoteURL != "")
	if !ok {
		return
	}
	withoutApproval := existing.AutoMergeWithoutApproval
	if body.AutoMergeWithoutApproval != nil {
		withoutApproval = boolToInt(*body.AutoMergeWithoutApproval)
	}
	autoMergeMode, autoMergeMethod, ok := resolveAutoMerge(w, body.AutoMergeMode, body.AutoMergeMethod, existing.AutoMergeMode, existing.AutoMergeMethod)
	if !ok {
		return
	}

	if issueSyncEnabled != 0 {
		if remoteURL == nil || *remoteURL == "" {
			Err(w, http.StatusBadRequest, "issue sync requires a GitHub remote_url")
			return
		}
		if workflowID == nil || *workflowID == "" {
			Err(w, http.StatusBadRequest, "issue sync requires a workflow (imported issues become tasks in that workflow)")
			return
		}
	}

	if issueWritebackEnabled != 0 {
		if remoteURL == nil || *remoteURL == "" {
			Err(w, http.StatusBadRequest, "issue write-back requires a GitHub remote_url")
			return
		}
	}

	if prReviewAutoTransitionEnabled != 0 {
		if remoteURL == nil || *remoteURL == "" {
			Err(w, http.StatusBadRequest, "PR review auto-transition requires a GitHub remote_url")
			return
		}
	}

	// Validate required fields.
	if name == "" {
		Err(w, http.StatusBadRequest, "name is required")
		return
	}
	if path == "" {
		Err(w, http.StatusBadRequest, "path is required")
		return
	}

	// Expand ~ to the home directory.
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}

	// Enforce base-dir restriction when configured.
	if h.repoBaseDir != "" && !withinBaseDir(path, h.repoBaseDir) {
		Err(w, http.StatusBadRequest, "repo path is outside the allowed base directory")
		return
	}

	// Verify the path is still a valid git repository.
	if err := gitcmd.Run(r.Context(), path, "rev-parse", "--git-dir"); err != nil {
		Err(w, http.StatusBadRequest, "path is not a git repository")
		return
	}

	repo, err := h.q.UpdateRepo(r.Context(), gen.UpdateRepoParams{
		ID:                            id,
		Name:                          name,
		Path:                          path,
		RemoteUrl:                     remoteURL,
		WorkflowID:                    workflowID,
		IssueSyncEnabled:              issueSyncEnabled,
		IssueSyncLabel:                issueSyncLabel,
		IssueWritebackEnabled:         issueWritebackEnabled,
		IssueWritebackLabel:           issueWritebackLabel,
		PrReviewAutoTransitionEnabled: prReviewAutoTransitionEnabled,
		IssueSyncUpdatePolicy:         issueSyncUpdatePolicy,
		IssueSyncGoneAction:           issueSyncGoneAction,
		IssueSyncGoneLabel:            issueSyncGoneLabel,
		IssueCommentSyncEnabled:       issueCommentSyncEnabled,
		MaxConcurrentRuns:             maxConcurrentRuns,
		RuntimeLanguages:              runtimeLanguages,
		VerifyCommand:                 verifyCommand,
		VerifyTimeoutSeconds:          verifyTimeout,
		PreviewCommand:                pv.Command,
		PreviewRoutes:                 pv.Routes,
		PreviewPathsGlob:              pv.PathsGlob,
		AutoMergeMode:                 autoMergeMode,
		AutoMergeMethod:               autoMergeMethod,
		AutoMergeWithoutApproval:      withoutApproval,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if designKit != existing.DesignKitPaths {
		updated, err := h.q.SetRepoDesignKitPaths(r.Context(), gen.SetRepoDesignKitPathsParams{DesignKitPaths: designKit, ID: id})
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		repo = updated
	}
	reviewReply, reviewReplyResolve := existing.ReviewReplyEnabled, existing.ReviewReplyResolveEnabled
	if body.ReviewReplyEnabled != nil {
		reviewReply = boolToInt(*body.ReviewReplyEnabled)
	}
	if body.ReviewReplyResolveEnabled != nil {
		reviewReplyResolve = boolToInt(*body.ReviewReplyResolveEnabled)
	}
	if reviewReply != existing.ReviewReplyEnabled || reviewReplyResolve != existing.ReviewReplyResolveEnabled {
		if updated, err := h.q.SetRepoReviewReplySettings(r.Context(), gen.SetRepoReviewReplySettingsParams{
			ReviewReplyEnabled:        reviewReply,
			ReviewReplyResolveEnabled: reviewReplyResolve,
			ID:                        id,
		}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		} else {
			repo = updated
		}
	}
	if body.any() {
		prParams.ID = repo.ID
		if repo, err = h.q.SetRepoPRReview(r.Context(), prParams); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	setClaudeTrust(r.Context(), path)
	if runtimeChanged && runtimeLanguages != "" {
		h.prewarmRuntime(repo.ID, repo.Path, runtimeLanguages)
	}
	JSON(w, http.StatusOK, newRepoResponse(repo))
}

// Delete removes a repo. Returns 404 if the repo doesn't exist and 409 (with
// the referencing task count) if any task still references it — the tasks
// FK has no ON DELETE clause, so letting the DELETE hit the DB directly
// would otherwise surface as a raw 500 "FOREIGN KEY constraint failed".
func (h *ReposHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := h.q.GetRepo(r.Context(), id); err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	if n, err := h.q.CountTasksByRepo(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	} else if n > 0 {
		Err(w, http.StatusConflict, fmt.Sprintf("repo is used by %d task(s)", n))
		return
	}
	if err := h.q.DeleteRepo(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *ReposHandler) Tree(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}

	ref := r.URL.Query().Get("ref")
	if ref == "" {
		ref = "HEAD"
	}
	if !gitcmd.IsValidRef(ref) {
		Err(w, http.StatusBadRequest, "invalid git ref")
		return
	}

	out, err := gitcmd.Output(r.Context(), repo.Path, "ls-tree", "-r", "--name-only", "--", ref)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to read git tree")
		return
	}

	files := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(files) == 1 && files[0] == "" {
		files = []string{}
	}
	JSON(w, http.StatusOK, map[string]any{"ref": ref, "files": files})
}

// Detect scans a repo's root directory (never a task worktree) for
// well-known toolchain manifest files and returns suggested runtime pins.
// Detection NEVER writes to the repo's saved config — the UI pre-fills the
// runtime form with these suggestions and the human still has to save
// explicitly.
func (h *ReposHandler) Detect(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	suggestions := runtime.Detect(repo.Path)
	if suggestions == nil {
		suggestions = []runtime.Suggestion{}
	}
	JSON(w, http.StatusOK, map[string]any{"suggestions": suggestions})
}

// SuggestVerify proposes up to 3 verify commands from the repo checkout using
// deterministic rules only (CI scripts, Makefile, package.json, manifests, CI
// workflows). Like Detect it NEVER writes to the repo's saved config; the UI
// fills the field and the human still has to save.
func (h *ReposHandler) SuggestVerify(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"suggestions": verifysuggest.Suggest(r.Context(), repo.Path, maxVerifyCommandLen)})
}

// setClaudeTrust marks the given repo path as trust-dialog-accepted in ~/.claude.json
// so headless Claude Code agents can use pre-approved permissions without prompting.
func setClaudeTrust(ctx context.Context, repoPath string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	claudeJSON := filepath.Join(home, ".claude.json")

	data, err := os.ReadFile(claudeJSON)
	if err != nil {
		return
	}

	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		return
	}

	projects, _ := cfg["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
		cfg["projects"] = projects
	}

	entry, _ := projects[repoPath].(map[string]any)
	if entry == nil {
		entry = map[string]any{}
		projects[repoPath] = entry
	}
	entry["hasTrustDialogAccepted"] = true

	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}

	// Write atomically: a concurrent claude CLI subprocess (an agent run) may be
	// reading or rewriting this same file. Write to a temp file in the same
	// directory and rename over the original — os.Rename is atomic on the same
	// filesystem, so readers see either the old or the new file, never a
	// half-written one. A crash mid-write leaves only an orphaned temp file.
	if err := atomicWriteFile(claudeJSON, out, agentuser.SharedFileMode()); err != nil {
		middleware.LoggerFromContext(ctx).Warn("failed to update claude trust dialog", "path", repoPath, "err", err)
	}
}

// atomicWriteFile writes data to path atomically by creating a temp file in the
// same directory, writing and syncing it, then renaming it over path. The temp
// file is removed on any error before the rename. The final file has the given
// mode.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// Best-effort cleanup if we don't make it to a successful rename.
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

const (
	maxPreviewRoutes    = 20
	maxPreviewRouteLen  = 512
	maxPreviewGlobLines = 50
)

// previewSettings are the three repo preview_* values as stored (newline
// separated lists).
type previewSettings struct {
	Command   string
	Routes    string
	PathsGlob string
}

func previewLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

const (
	maxDesignKitPaths   = 20
	maxDesignKitPathLen = 256
)

// resolveDesignKitPaths validates the design_kit_paths request field (newline-
// separated repo-relative globs). nil keeps cur.
func resolveDesignKitPaths(w http.ResponseWriter, in *string, cur string) (string, bool) {
	if in == nil {
		return cur, true
	}
	if strings.ContainsRune(*in, 0) {
		Err(w, http.StatusBadRequest, "design_kit_paths must not contain NUL bytes")
		return "", false
	}
	lines := previewLines(*in)
	if len(lines) > maxDesignKitPaths {
		Err(w, http.StatusBadRequest, fmt.Sprintf("design_kit_paths allows at most %d lines", maxDesignKitPaths))
		return "", false
	}
	for _, l := range lines {
		if len(l) > maxDesignKitPathLen {
			Err(w, http.StatusBadRequest, fmt.Sprintf("design_kit_paths: line must be at most %d characters", maxDesignKitPathLen))
			return "", false
		}
		if strings.HasPrefix(l, "/") {
			Err(w, http.StatusBadRequest, fmt.Sprintf("design_kit_paths: %q must be repo-relative, not absolute", l))
			return "", false
		}
		for _, seg := range strings.Split(l, "/") {
			if seg == ".." {
				Err(w, http.StatusBadRequest, fmt.Sprintf("design_kit_paths: %q must not contain ..", l))
				return "", false
			}
		}
	}
	return strings.Join(lines, "\n"), true
}

// resolvePreview validates the preview_command / preview_routes /
// preview_paths_glob request fields. A nil field keeps the current value.
func resolvePreview(w http.ResponseWriter, cmd, routes, globs *string, cur previewSettings) (previewSettings, bool) {
	out := cur
	if cmd != nil {
		c := strings.TrimSpace(*cmd)
		if len(c) > maxVerifyCommandLen || strings.ContainsRune(c, 0) {
			Err(w, http.StatusBadRequest, fmt.Sprintf("preview_command must be at most %d characters and contain no NUL bytes", maxVerifyCommandLen))
			return out, false
		}
		out.Command = c
	}
	if routes != nil {
		lines := previewLines(*routes)
		if len(lines) > maxPreviewRoutes {
			Err(w, http.StatusBadRequest, fmt.Sprintf("preview_routes allows at most %d routes", maxPreviewRoutes))
			return out, false
		}
		for _, l := range lines {
			if !strings.HasPrefix(l, "/") || strings.ContainsAny(l, " \t\x00") || strings.Contains(l, "://") || len(l) > maxPreviewRouteLen {
				Err(w, http.StatusBadRequest, fmt.Sprintf("preview_routes: %q must be a path starting with / (no spaces or scheme, at most %d characters)", l, maxPreviewRouteLen))
				return out, false
			}
		}
		out.Routes = strings.Join(lines, "\n")
	}
	if globs != nil {
		if strings.ContainsRune(*globs, 0) {
			Err(w, http.StatusBadRequest, "preview_paths_glob must not contain NUL bytes")
			return out, false
		}
		lines := previewLines(*globs)
		if len(lines) > maxPreviewGlobLines {
			Err(w, http.StatusBadRequest, fmt.Sprintf("preview_paths_glob allows at most %d lines", maxPreviewGlobLines))
			return out, false
		}
		out.PathsGlob = strings.Join(lines, "\n")
	}
	return out, true
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Auto-merge policy values (repos.auto_merge_mode / auto_merge_method).
const (
	autoMergeOff       = "off"
	autoMergeWhenGreen = "when_green"
)

// resolveAutoMerge validates the auto_merge_mode / auto_merge_method request
// fields. A nil field keeps the current value; empty stored values read as the
// defaults (off / squash).
func resolveAutoMerge(w http.ResponseWriter, mode, method *string, curMode, curMethod string) (string, string, bool) {
	m, me := curMode, curMethod
	if m == "" {
		m = autoMergeOff
	}
	if me == "" {
		me = "squash"
	}
	if mode != nil {
		m = strings.TrimSpace(*mode)
		if m != autoMergeOff && m != autoMergeWhenGreen {
			Err(w, http.StatusBadRequest, "auto_merge_mode must be one of: off, when_green")
			return "", "", false
		}
	}
	if method != nil {
		me = strings.TrimSpace(*method)
		if me != "squash" && me != "merge" && me != "rebase" {
			Err(w, http.StatusBadRequest, "auto_merge_method must be one of: squash, merge, rebase")
			return "", "", false
		}
	}
	return m, me, true
}

// RuntimeCICheck compares the repo's saved runtime pins against the versions
// its GitHub Actions workflows use on the default branch (read-only, no
// network, deterministic).
//
// GET /api/v1/repos/{id}/runtime/ci-check
func (h *ReposHandler) RuntimeCICheck(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	JSON(w, http.StatusOK, runtimeci.CheckRepo(ctx, repo.Path, repo.RuntimeLanguages))
}

// validVerifyCommand reports whether a trimmed verify command is within the
// length cap and NUL-free (shared by resolveVerify and the Try-it endpoint).
func validVerifyCommand(command string) bool {
	return len(command) <= maxVerifyCommandLen && !strings.ContainsRune(command, 0)
}

func validVerifyTimeout(secs int64) bool {
	return secs >= 1 && secs <= maxVerifyTimeoutSeconds
}

// VerifyTryService runs and reports verify-command dry-runs
// (implemented by agent.VerifyTryRunner).
type VerifyTryService interface {
	Start(repo gen.Repo, command string, timeout time.Duration) (agent.VerifyTryState, error)
	Get(repoID string) (agent.VerifyTryState, bool)
}

// SetVerifyTry wires the Try-it service.
func (h *ReposHandler) SetVerifyTry(s VerifyTryService) { h.verifyTry = s }

type tryVerifyBody struct {
	Command        string `json:"command"`
	TimeoutSeconds *int64 `json:"timeout_seconds"`
}

// TryVerify starts a one-off dry-run of the supplied verify command in a
// throwaway worktree of the repo's default branch. It returns 202 immediately;
// clients poll GET /repos/{id}/verify/try for the result.
func (h *ReposHandler) TryVerify(w http.ResponseWriter, r *http.Request) {
	repo, err := h.q.GetRepo(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	var body tryVerifyBody
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	command := strings.TrimSpace(body.Command)
	if command == "" {
		Err(w, http.StatusBadRequest, "command is required")
		return
	}
	if !validVerifyCommand(command) {
		Err(w, http.StatusBadRequest, fmt.Sprintf("command must be at most %d characters and contain no NUL bytes", maxVerifyCommandLen))
		return
	}
	secs := repo.VerifyTimeoutSeconds
	if secs <= 0 {
		secs = defaultVerifyTimeoutSeconds
	}
	if body.TimeoutSeconds != nil {
		if !validVerifyTimeout(*body.TimeoutSeconds) {
			Err(w, http.StatusBadRequest, fmt.Sprintf("timeout_seconds must be between 1 and %d", maxVerifyTimeoutSeconds))
			return
		}
		secs = *body.TimeoutSeconds
	}
	if repo.CloneStatus != "ready" || !gitcmd.DirExists(repo.Path) {
		Err(w, http.StatusConflict, "repo is not ready (clone incomplete or path missing)")
		return
	}
	if h.verifyTry == nil {
		Err(w, http.StatusServiceUnavailable, "verify try is not available")
		return
	}
	st, err := h.verifyTry.Start(repo, command, time.Duration(secs)*time.Second)
	if err != nil {
		if errors.Is(err, agent.ErrVerifyTryRunning) {
			Err(w, http.StatusConflict, err.Error())
			return
		}
		Err(w, http.StatusInternalServerError, "could not start verify try")
		return
	}
	JSON(w, http.StatusAccepted, st)
}

// GetVerifyTry returns the latest (running or finished) verify try for the repo.
func (h *ReposHandler) GetVerifyTry(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := h.q.GetRepo(r.Context(), id); err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	if h.verifyTry == nil {
		Err(w, http.StatusNotFound, "no verify try for this repo")
		return
	}
	st, ok := h.verifyTry.Get(id)
	if !ok {
		Err(w, http.StatusNotFound, "no verify try for this repo")
		return
	}
	JSON(w, http.StatusOK, st)
}
