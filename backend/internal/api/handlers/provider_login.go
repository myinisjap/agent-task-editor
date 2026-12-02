package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"
	"nhooyr.io/websocket"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/ws"
)

// ProviderLogin runs a provider CLI's login command in a PTY, bridged to a
// WebSocket. Implemented by *agent.LoginManager; an interface so handler tests
// can fake it.
type ProviderLogin interface {
	// Attach starts or reattaches to provider's login process and blocks until the
	// socket closes or the process exits (exited=true, with its exit code).
	Attach(ctx context.Context, provider, actor string, conn *websocket.Conn) (exitCode int, exited bool, err error)
	// Stop kills provider's login session, reporting whether one existed.
	Stop(provider string) bool
	// AlreadySignedIn reports whether a never-exiting login CLI is already signed in,
	// so the session can be skipped (unless the caller asked to re-authenticate).
	AlreadySignedIn(provider string) bool
}

var _ ProviderLogin = (*agent.LoginManager)(nil)

// ProviderLoginHandler serves the admin-only provider login terminal.
type ProviderLoginHandler struct {
	hub          *ws.Hub
	login        ProviderLogin
	authRequired bool
	corsOrigins  string
	warnOnce     sync.Once
}

// NewProviderLoginHandler constructs a ProviderLoginHandler. login may be nil
// (endpoints then return 503).
func NewProviderLoginHandler(hub *ws.Hub, login ProviderLogin, authRequired bool, corsOrigins string) *ProviderLoginHandler {
	return &ProviderLoginHandler{hub: hub, login: login, authRequired: authRequired, corsOrigins: corsOrigins}
}

// validate writes the error response and returns false for providers with no
// CLI login: 422 for qwen_code (known, but unsupported), 400 for unknown.
func validateLoginProvider(w http.ResponseWriter, provider string) bool {
	_, _, err := agent.LoginCommand(provider)
	switch {
	case err == nil:
		return true
	case errors.Is(err, agent.ErrLoginQwenUnsupported):
		Err(w, http.StatusUnprocessableEntity, err.Error())
	default:
		Err(w, http.StatusBadRequest, "unknown or unsupported provider")
	}
	return false
}

// Terminal upgrades to a WebSocket running the provider's login CLI.
//
// GET /api/v1/providers/{provider}/login?ticket=...
//
// Registered outside BearerAuth (browsers can't send Authorization on a WS
// upgrade), so it enforces the single-use ticket itself, and only accepts a
// ticket minted by an admin (full API token) caller: scoped sidecar tokens and
// the remote MCP mint non-admin tickets. A missing, invalid, expired or
// non-admin ticket all yield 401. With no API token configured it is open
// (ADR 0005) and warns on first use.
func (h *ProviderLoginHandler) Terminal(w http.ResponseWriter, r *http.Request) {
	if h.login == nil {
		Err(w, http.StatusServiceUnavailable, "provider login is not available")
		return
	}
	if middleware.IsTrusted(r.Context()) {
		Err(w, http.StatusForbidden, "forbidden")
		return
	}
	actor := ""
	if h.authRequired {
		a, ok := h.hub.ConsumeAdminTicket(r.URL.Query().Get("ticket"))
		if !ok {
			Err(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		actor = a
	} else {
		h.warnOnce.Do(func() {
			slog.Warn("provider login terminal opened with no API token configured; anyone who can reach this port can sign provider CLIs in/out. Set API_TOKEN.")
		})
	}
	provider := chi.URLParam(r, "provider")
	if !validateLoginProvider(w, provider) {
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: wsOriginPatterns(h.corsOrigins)})
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	q := r.URL.Query().Get("reauth")
	if q != "1" && q != "true" && h.login.AlreadySignedIn(provider) {
		_ = conn.Write(r.Context(), websocket.MessageBinary, []byte("Already signed in.\r\n"))
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"exit","exit_code":0,"already_signed_in":true}`))
		_ = conn.Close(websocket.StatusNormalClosure, "exit:0")
		slog.Info("provider login skipped: already signed in", "provider", provider, "actor", actor)
		return
	}

	code, exited, err := h.login.Attach(r.Context(), provider, actor, conn)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "failed to start login")
		return
	}
	if exited {
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"exit","exit_code":%d}`, code)))
		_ = conn.Close(websocket.StatusNormalClosure, fmt.Sprintf("exit:%d", code))
	}
}

// Stop kills a running login session.
//
// DELETE /api/v1/providers/{provider}/login (bearer-gated, admin only)
func (h *ProviderLoginHandler) Stop(w http.ResponseWriter, r *http.Request) {
	if h.login == nil {
		Err(w, http.StatusServiceUnavailable, "provider login is not available")
		return
	}
	if !middleware.IsAdmin(r.Context()) {
		Err(w, http.StatusForbidden, "forbidden")
		return
	}
	provider := chi.URLParam(r, "provider")
	if !validateLoginProvider(w, provider) {
		return
	}
	if !h.login.Stop(provider) {
		Err(w, http.StatusNotFound, "no login session running")
		return
	}
	slog.Info("provider login stopped by request", "provider", provider, "actor", middleware.ActorFromContext(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}
