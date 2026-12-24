package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"nhooyr.io/websocket"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/ws"
)

// Terminal runs interactive chat sessions in a PTY. Implemented by
// agent.TerminalManager; may be nil where no manager is wired, in which case the
// terminal endpoint reports the feature unavailable. pins carries the
// session's repo runtime pins (already parsed by the caller via
// runtime.ParsePins) so the interactive CLI gets the same toolchain a
// headless task run on this repo would — see agent.TerminalManager.Attach.
type Terminal interface {
	Attach(ctx context.Context, sessionID, repoPath, provider, model string, cfgEnv map[string]string, resume bool, repoID string, pins []runtime.Pin, conn *websocket.Conn) error
	Stop(sessionID string)
}

// ChatHandler owns interactive chat session CRUD and the PTY terminal upgrade.
// Chat is separate from the task/workflow state machine — a session binds a repo
// + provider + git worktree, and the terminal runs the provider's interactive
// CLI in that worktree (see agent.TerminalManager).
type ChatHandler struct {
	q    *gen.Queries
	hub  *ws.Hub
	term Terminal
	// auth mirrors the /ws endpoint: WS handshakes can't carry the bearer header,
	// so a single-use ?ticket= (minted by the bearer-gated POST /ws-ticket) is
	// validated here. false = open (no auth), same as ServeWS.
	authRequired bool
	corsOrigins  string
}

func NewChatHandler(q *gen.Queries, hub *ws.Hub, term Terminal, authRequired bool, corsOrigins string) *ChatHandler {
	return &ChatHandler{q: q, hub: hub, term: term, authRequired: authRequired, corsOrigins: corsOrigins}
}

func (h *ChatHandler) List(w http.ResponseWriter, r *http.Request) {
	sessions, err := h.q.ListChatSessions(r.Context())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, sessions)
}

type createChatReq struct {
	RepoID           string `json:"repo_id"`
	ProviderConfigID string `json:"provider_config_id"`
	Title            string `json:"title"`
}

func (h *ChatHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req createChatReq
	if err := decode(r, &req); err != nil {
		Err(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.RepoID == "" || req.ProviderConfigID == "" {
		Err(w, http.StatusBadRequest, "repo_id and provider_config_id are required")
		return
	}
	// Validate the repo exists before creating a session bound to it.
	if _, err := h.q.GetRepo(r.Context(), req.RepoID); err != nil {
		Err(w, http.StatusBadRequest, "unknown repo_id")
		return
	}
	if _, err := h.q.GetProviderConfig(r.Context(), req.ProviderConfigID); err != nil {
		Err(w, http.StatusBadRequest, "unknown provider_config_id")
		return
	}
	sess, err := h.q.CreateChatSession(r.Context(), gen.CreateChatSessionParams{
		ID:               uuid.NewString(),
		RepoID:           req.RepoID,
		ProviderConfigID: req.ProviderConfigID,
		Title:            req.Title,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusCreated, sess)
}

// Get returns a session plus its resolved provider config, so the frontend can
// display provider/model without a second fetch. The terminal has no
// server-side transcript — history lives in the CLI's own session store and
// the browser's terminal scrollback.
func (h *ChatHandler) Get(w http.ResponseWriter, r *http.Request) {
	sess, err := h.q.GetChatSession(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "chat session not found")
		return
	}
	var pc *gen.ProviderConfig
	if p, perr := h.q.GetProviderConfig(r.Context(), sess.ProviderConfigID); perr == nil {
		redacted := redactedProviderConfig(p)
		pc = &redacted
	}
	JSON(w, http.StatusOK, map[string]any{"session": sess, "provider_config": pc})
}

type chatDeleteConflict struct {
	Error string             `json:"error"`
	Work  agent.WorktreeWork `json:"work"`
}

// Delete removes the session and its git worktree, and kills any running
// terminal process for it. Best-effort on the worktree — a failure there still
// deletes the row so the UI isn't stuck with an undeletable session.
// Unless ?force=true it first refuses with 409 when the worktree holds
// uncommitted or unpushed work (or the check fails), changing nothing. The chat
// branch is never deleted.
func (h *ChatHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess, err := h.q.GetChatSession(r.Context(), id)
	if err != nil {
		Err(w, http.StatusNotFound, "chat session not found")
		return
	}
	force := r.URL.Query().Get("force") == "true" || r.URL.Query().Get("force") == "1"
	ctx := r.Context()
	repoPath := ""
	if sess.WorktreePath != "" {
		if repo, rerr := h.q.GetRepo(ctx, sess.RepoID); rerr == nil {
			repoPath = repo.Path
		}
	}
	if repoPath != "" {
		lock := agent.RepoGitLock(repoPath)
		lock.Lock()
		defer lock.Unlock()
	}
	if sess.WorktreePath != "" && !force {
		work := agent.ChatWorktreeWork(ctx, sess.WorktreePath, agent.ChatWorktreeAteFiles)
		if work.AtRisk() {
			JSON(w, http.StatusConflict, chatDeleteConflict{Error: "chat has work that would be lost", Work: work})
			return
		}
	}
	if h.term != nil {
		h.term.Stop(id)
	}
	if repoPath != "" {
		if rerr := agent.RemoveWorktree(ctx, repoPath, sess.WorktreePath); rerr != nil {
			slog.Warn("chat delete: remove worktree failed", "session_id", id, "err", rerr)
		}
	}
	if err := h.q.DeleteChatSession(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Terminal upgrades to a WebSocket carrying the session's interactive CLI. The
// PTY runs in the session's repo worktree, provisioned here on first connect so
// edits persist across reconnects. Auth: single-use ?ticket= (see ServeWS).
func (h *ChatHandler) Terminal(w http.ResponseWriter, r *http.Request) {
	if h.term == nil {
		Err(w, http.StatusServiceUnavailable, "terminal is not available")
		return
	}
	if h.authRequired && !h.hub.ConsumeTicket(r.URL.Query().Get("ticket")) {
		Err(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id := chi.URLParam(r, "id")
	sess, err := h.q.GetChatSession(r.Context(), id)
	if err != nil {
		Err(w, http.StatusNotFound, "chat session not found")
		return
	}
	repo, err := h.q.GetRepo(r.Context(), sess.RepoID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "repo lookup failed")
		return
	}
	// Resolve the session's provider config to the concrete provider/model
	// strings the terminal CLI needs (chat sessions reference a shared
	// provider config rather than inlining these).
	pc, err := h.q.GetProviderConfig(r.Context(), sess.ProviderConfigID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "provider config lookup failed")
		return
	}

	// Same validated column, same parser as the dispatcher's runtime prep —
	// see agent.TerminalManager.Attach for what happens with these pins.
	// Persisted config is already validated on write, so a parse error here
	// would mean a bad direct DB edit; treat it as a request failure rather
	// than silently dropping the pins and spawning unwrapped.
	pins, err := runtime.ParsePins(repo.RuntimeLanguages)
	if err != nil {
		Err(w, http.StatusInternalServerError, "invalid repo runtime_languages")
		return
	}

	// An existing worktree means this chat has launched a terminal before. resume
	// only carries that fact: TerminalManager turns it into a concrete per-chat
	// session (OpenCode: newest session whose directory is this worktree, since
	// sessions are per git project and every worktree of a repo shares one, so
	// --continue could load another chat or task; Claude: a derived per-chat id;
	// codex/qwen: cwd-scoped continue; Antigravity: --continue only once the chat
	// has received input). See resolveChatResume. Captured before
	// provisioning.
	resume := sess.WorktreePath != ""

	// Provision the worktree on first connect and persist it; reuse afterwards so
	// terminal edits survive reconnects. This is the cwd the CLI runs in.
	workDir := sess.WorktreePath
	if workDir == "" {
		wtPath, _, _, perr := agent.ProvisionChatWorktree(r.Context(), repo.Path, id, sess.Title)
		if perr != nil {
			Err(w, http.StatusInternalServerError, "provision worktree failed")
			return
		}
		if err := h.q.SetChatSessionWorktree(r.Context(), gen.SetChatSessionWorktreeParams{WorktreePath: wtPath, ID: id}); err != nil {
			Err(w, http.StatusInternalServerError, "persist worktree failed")
			return
		}
		workDir = wtPath
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: wsOriginPatterns(h.corsOrigins)})
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// The stored (raw, not redacted) env, parsed like the dispatcher does.
	var cfgEnv map[string]string
	if strings.TrimSpace(pc.Env) != "" {
		if jerr := json.Unmarshal([]byte(pc.Env), &cfgEnv); jerr != nil {
			// Never start on the server's account with a config we cannot read.
			slog.Warn("chat: provider env unreadable; refusing to start", "provider_config_id", pc.ID)
			reason := "the provider config's env is not valid JSON; fix the provider config"
			_ = conn.Write(r.Context(), websocket.MessageText, []byte("\r\n\x1b[31mChat could not start: "+reason+"\x1b[0m\r\n"))
			_ = conn.Close(ChatStartFailedCode, truncateCloseReason(reason))
			return
		}
	}

	if err := h.term.Attach(r.Context(), id, workDir, pc.Provider, pc.Model, cfgEnv, resume, repo.ID, pins, conn); err != nil {
		slog.Warn("chat: could not start", "session_id", id, "provider", pc.Provider, "err", err)
		// Tell the user why (never credential values), then close with an app
		// code the UI treats as "do not auto-reconnect".
		reason := err.Error()
		var se *agent.ChatStartError
		switch {
		case errors.As(err, &se):
			reason = se.Reason
		case errors.Is(err, agent.ErrTooManySessions):
			reason = "too many chats running (CHAT_MAX_SESSIONS); stop one and retry"
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte("\r\n\x1b[31mChat could not start: "+reason+"\x1b[0m\r\n"))
		_ = conn.Close(ChatStartFailedCode, truncateCloseReason(reason))
	}
}

// ChatStartFailedCode is the WebSocket close code used when the chat CLI could
// not be started for an actionable reason (see agent.ChatStartError). The
// frontend does not auto-reconnect on it.
const ChatStartFailedCode = agent.ChatStartFailedCode

// truncateCloseReason fits s into the 123-byte WebSocket close-reason limit on a
// UTF-8 boundary.
func truncateCloseReason(s string) string {
	const max = 123
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// ensure the TerminalManager satisfies Terminal at compile time.
var _ Terminal = (*agent.TerminalManager)(nil)

// wsOriginPatterns converts the CORS_ORIGINS setting into websocket
// OriginPatterns: "*" (or empty) allows any origin, otherwise the
// comma-separated list.
func wsOriginPatterns(corsOrigins string) []string {
	if corsOrigins == "*" || corsOrigins == "" {
		return []string{"*"}
	}
	var out []string
	for _, o := range strings.Split(corsOrigins, ",") {
		if s := strings.TrimSpace(o); s != "" {
			out = append(out, s)
		}
	}
	return out
}
