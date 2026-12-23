package middleware

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/scopedtoken"
)

type ctxKey int

const (
	actorKey ctxKey = iota
	trustedKey
	adminKey
)

// WithTrustedActor marks ctx as an in-process call that has already been
// authenticated elsewhere (e.g. the remote MCP endpoint, which verifies its
// own OAuth access tokens) and records actor as the caller. Only chains built
// with BearerAuthTrusted (the /api/v1 group) honour the mark; plain BearerAuth
// (e.g. /metrics) ignores it and still demands its own token. Context values
// can't be set by a network client, so this can't be forged from outside the
// process.
func WithTrustedActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, trustedKey, actor)
}

// IsAdmin reports whether the request was authenticated with a full API token
// (named or legacy), or arrived in open mode (no tokens configured; ADR 0005).
// Scoped sidecar tokens and the trusted remote MCP are never admin.
func IsAdmin(ctx context.Context) bool {
	if IsTrusted(ctx) {
		return false
	}
	v, _ := ctx.Value(adminKey).(bool)
	return v
}

// IsTrusted reports whether the request came through the trusted remote-MCP
// path (WithTrustedActor).
func IsTrusted(ctx context.Context) bool {
	_, ok := ctx.Value(trustedKey).(string)
	return ok
}

// ActorFromContext returns the resolved actor name for the request's bearer
// token (see BearerAuth), or "" if unauthenticated/anonymous — i.e. the
// legacy single shared token (or no auth at all) was used rather than a
// named token from APITokens.
func ActorFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(actorKey).(string); ok {
		return v
	}
	return ""
}

// BearerAuth returns a middleware that requires a Bearer token when either
// bearerToken (the legacy single shared token) or namedTokens (name -> token)
// is non-empty. If both are empty the middleware is a no-op.
//
// When the presented token matches an entry in namedTokens, that name is
// stored in the request context and can be retrieved via ActorFromContext —
// this lets handlers record *who* performed a human-triggered action (see
// task_label_history.actor_id). A match against the legacy bearerToken (or
// no auth configured at all) resolves to actor "", preserving prior
// anonymous behavior.
//
// Besides the admin tokens, a per-run/per-session scoped token minted by
// scopedtoken.Default (handed to the MCP sidecars) is accepted, but only for
// the exact routes that sidecar calls; any other route gets 403. Its actor is
// "agent:<run id>" or "chat:<session id>". In open mode (no tokens configured)
// the middleware stays a no-op and scoped tokens are irrelevant.
func BearerAuth(bearerToken string, namedTokens map[string]string) func(http.Handler) http.Handler {
	return bearerAuth(bearerToken, namedTokens, scopedtoken.Default, false)
}

// BearerAuthScoped is BearerAuth with an explicit scoped-token registry.
func BearerAuthScoped(bearerToken string, namedTokens map[string]string, scoped *scopedtoken.Registry) func(http.Handler) http.Handler {
	return bearerAuth(bearerToken, namedTokens, scoped, false)
}

// BearerAuthTrusted is BearerAuthScoped for the main API chain: it additionally
// admits requests marked with WithTrustedActor (the in-process remote MCP
// endpoint), recording the marked actor. Use it only where that endpoint is
// meant to reach; everything else (notably /metrics) uses BearerAuth.
func BearerAuthTrusted(bearerToken string, namedTokens map[string]string) func(http.Handler) http.Handler {
	return bearerAuth(bearerToken, namedTokens, scopedtoken.Default, true)
}

func bearerAuth(bearerToken string, namedTokens map[string]string, scoped *scopedtoken.Registry, allowTrusted bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if bearerToken == "" && len(namedTokens) == 0 {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if actor, ok := r.Context().Value(trustedKey).(string); ok && allowTrusted {
					r = r.WithContext(context.WithValue(r.Context(), actorKey, actor))
				} else {
					r = r.WithContext(context.WithValue(r.Context(), adminKey, true))
				}
				next.ServeHTTP(w, r)
			})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if actor, ok := r.Context().Value(trustedKey).(string); ok && allowTrusted {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey, actor)))
				return
			}

			auth := r.Header.Get("Authorization")
			token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))

			// Check every named token candidate. We deliberately don't
			// short-circuit on the first match so the number of comparisons
			// performed doesn't leak which (if any) candidate matched via
			// timing — though, as with the single-token compare below, this
			// doesn't defend against timing differences *between* requests
			// with different numbers of configured tokens. That's an
			// accepted limitation matching the existing security posture of
			// this codebase.
			actor := ""
			matched := false
			for name, candidate := range namedTokens {
				if token != "" && candidate != "" && subtle.ConstantTimeCompare([]byte(token), []byte(candidate)) == 1 { // never accept an empty token
					actor = name
					matched = true
				}
			}

			if !matched && token != "" && bearerToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(bearerToken)) == 1 {
				matched = true
				actor = ""
			}

			if !matched && token != "" && scoped != nil {
				if g, ok := scoped.Lookup(token); ok {
					// RawPath != "" means the router (chi prefers RawPath)
					// could route differently from URL.Path; refuse.
					if r.URL.RawPath != "" || !g.Allows(r.Method, r.URL.Path) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusForbidden)
						_, _ = w.Write([]byte(`{"error":"forbidden"}`))
						return
					}
					ctx := context.WithValue(r.Context(), actorKey, g.Actor())
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
			}

			if !matched {
				// Inlined rather than reusing handlers.Err — importing the
				// handlers package here would risk a cycle since handlers
				// depends on middleware for auth context/actor lookups. This
				// mirrors Err's exact {"error": "..."} shape.
				w.Header().Set("WWW-Authenticate", `Bearer realm="agent-task-editor"`)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}

			ctx := context.WithValue(r.Context(), actorKey, actor)
			ctx = context.WithValue(ctx, adminKey, true)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
