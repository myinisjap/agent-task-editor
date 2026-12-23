package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/scopedtoken"
)

func okHandler(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func TestBearerAuth_EmptyToken_IsNoOp(t *testing.T) {
	h := middleware.BearerAuth("", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200 when token is empty, got %d", w.Code)
	}
}

func TestBearerAuth_ValidToken(t *testing.T) {
	h := middleware.BearerAuth("s3cr3t", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer s3cr3t")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestBearerAuth_WrongToken_Rejects(t *testing.T) {
	h := middleware.BearerAuth("s3cr3t", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestBearerAuth_NoHeader_Rejects(t *testing.T) {
	h := middleware.BearerAuth("s3cr3t", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 with no auth header, got %d", w.Code)
	}
	if www := w.Header().Get("WWW-Authenticate"); www == "" {
		t.Error("expected WWW-Authenticate header in 401 response")
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("expected JSON content-type on 401 response, got %q", ct)
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"error":"unauthorized"}` {
		t.Errorf("expected JSON error body, got %q", got)
	}
}

// TestBearerAuth_WebSocketUpgrade_DoesNotBypass is a regression test for a
// security bug where any request carrying `Upgrade: websocket` skipped bearer
// validation on every API route (not just /ws). The bypass has been removed;
// the /ws route is now mounted outside this middleware instead, and it does its
// own ?token= check. A tokenless upgrade request to a protected route must 401.
func TestBearerAuth_WebSocketUpgrade_DoesNotBypass(t *testing.T) {
	h := middleware.BearerAuth("s3cr3t", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	req.Header.Set("Upgrade", "websocket")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for WS upgrade without token, got %d", w.Code)
	}
}

func TestBearerAuth_TokenCaseSensitive(t *testing.T) {
	h := middleware.BearerAuth("MyToken", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer mytoken")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for wrong-case token, got %d", w.Code)
	}
}

func TestBearerAuth_NamedToken_ResolvesActor(t *testing.T) {
	var gotActor string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotActor = middleware.ActorFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := middleware.BearerAuth("", map[string]string{"alice": "tok-alice", "bob": "tok-bob"})(handler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok-alice")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if gotActor != "alice" {
		t.Errorf("expected actor 'alice', got %q", gotActor)
	}
}

func TestBearerAuth_NamedToken_OtherName(t *testing.T) {
	var gotActor string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotActor = middleware.ActorFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := middleware.BearerAuth("", map[string]string{"alice": "tok-alice", "bob": "tok-bob"})(handler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok-bob")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if gotActor != "bob" {
		t.Errorf("expected actor 'bob', got %q", gotActor)
	}
}

func TestBearerAuth_LegacyToken_FallsBackToAnonymousActor(t *testing.T) {
	var gotActor string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotActor = middleware.ActorFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := middleware.BearerAuth("legacy-tok", map[string]string{"alice": "tok-alice"})(handler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer legacy-tok")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if gotActor != "" {
		t.Errorf("expected empty (anonymous) actor for legacy token, got %q", gotActor)
	}
}

func TestBearerAuth_UnknownToken_Rejects(t *testing.T) {
	h := middleware.BearerAuth("legacy-tok", map[string]string{"alice": "tok-alice"})(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer some-other-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unknown token, got %d", w.Code)
	}
}

func TestBearerAuth_NamedTokensOnly_NoLegacyToken_IsNotNoOp(t *testing.T) {
	h := middleware.BearerAuth("", map[string]string{"alice": "tok-alice"})(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 with no auth header when named tokens are configured, got %d", w.Code)
	}
}

func TestBearerAuth_NoTokensAtAll_IsNoOp(t *testing.T) {
	h := middleware.BearerAuth("", nil)(http.HandlerFunc(okHandler))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200 when both bearerToken and namedTokens are empty, got %d", w.Code)
	}
}

func TestActorFromContext_NoValue_ReturnsEmpty(t *testing.T) {
	if got := middleware.ActorFromContext(context.Background()); got != "" {
		t.Errorf("expected empty string for context with no actor set, got %q", got)
	}
}

func TestBearerAuth_TrustedActorBypassesToken(t *testing.T) {
	var got string
	h := middleware.BearerAuthTrusted("secret", map[string]string{"bob": "bobtoken"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = middleware.ActorFromContext(r.Context())
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(middleware.WithTrustedActor(req.Context(), "owner@example.com"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || got != "owner@example.com" {
		t.Fatalf("trusted request: status %d actor %q", rec.Code, got)
	}

	// No auth configured: the trusted actor is still recorded.
	got = ""
	open := middleware.BearerAuthTrusted("", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = middleware.ActorFromContext(r.Context())
	}))
	open.ServeHTTP(httptest.NewRecorder(), req)
	if got != "owner@example.com" {
		t.Fatalf("open mode actor = %q", got)
	}
}

// The trusted mark must not open chains built with plain BearerAuth (the
// /metrics endpoint), even though the context carries it.
func TestBearerAuth_PlainIgnoresTrustedActor(t *testing.T) {
	h := middleware.BearerAuth("secret", nil)(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(middleware.WithTrustedActor(req.Context(), "owner@example.com"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("trusted request through plain BearerAuth: status %d, want 401", rec.Code)
	}

	// With no token configured the chain is open, but must not adopt the actor.
	var got string
	open := middleware.BearerAuth("", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = middleware.ActorFromContext(r.Context())
	}))
	open.ServeHTTP(httptest.NewRecorder(), req)
	if got != "" {
		t.Fatalf("plain open chain adopted actor %q", got)
	}
}

func adminProbe(got *[2]bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got[0] = middleware.IsAdmin(r.Context())
		got[1] = middleware.IsTrusted(r.Context())
		w.WriteHeader(http.StatusOK)
	})
}

func TestBearerAuth_IsAdmin(t *testing.T) {
	scoped := scopedtoken.NewRegistry()
	tok, err := scoped.Issue(scopedtoken.Grant{Kind: scopedtoken.KindChat, Chat: "c1", Profile: "readonly"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		bearer    string
		named     map[string]string
		header    string
		trusted   bool
		wantAdmin bool
		wantCode  int
	}{
		{"named token", "", map[string]string{"alice": "tok-a"}, "Bearer tok-a", false, true, 200},
		{"legacy token", "legacy", nil, "Bearer legacy", false, true, 200},
		{"scoped token", "legacy", nil, "Bearer " + tok, false, false, 200},
		{"trusted in auth mode", "legacy", nil, "", true, false, 200},
		{"trusted in open mode", "", nil, "", true, false, 200},
		{"open mode", "", nil, "", false, true, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got [2]bool
			h := middleware.BearerAuthScoped(c.bearer, c.named, scoped)
			if c.trusted {
				h = middleware.BearerAuthTrusted(c.bearer, c.named)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/repos", nil)
			if c.header != "" {
				req.Header.Set("Authorization", c.header)
			}
			if c.trusted {
				req = req.WithContext(middleware.WithTrustedActor(req.Context(), "mcp"))
			}
			w := httptest.NewRecorder()
			h(adminProbe(&got)).ServeHTTP(w, req)
			if w.Code != c.wantCode {
				t.Fatalf("code=%d", w.Code)
			}
			if got[0] != c.wantAdmin {
				t.Errorf("IsAdmin=%v want %v", got[0], c.wantAdmin)
			}
			if got[1] != c.trusted {
				t.Errorf("IsTrusted=%v want %v", got[1], c.trusted)
			}
		})
	}
}

func TestBearerAuth_NeverAcceptsEmptyToken(t *testing.T) {
	configs := map[string]func(http.Handler) http.Handler{
		"blank named": middleware.BearerAuth("", map[string]string{"alice": ""}),
		"legacy":      middleware.BearerAuth("tok", nil),
		"named":       middleware.BearerAuth("", map[string]string{"alice": "tok"}),
		"named+blank": middleware.BearerAuth("", map[string]string{"alice": "tok", "bob": ""}),
	}
	for name, mw := range configs {
		for _, h := range []string{"", "Bearer ", "Bearer    "} {
			called := false
			srv := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
			req := httptest.NewRequest("GET", "/x", nil)
			if h != "" {
				req.Header.Set("Authorization", h)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if name == "blank named" || name == "named+blank" || name == "legacy" || name == "named" {
				if called || rec.Code != 401 {
					t.Errorf("%s header %q: called=%v code=%d", name, h, called, rec.Code)
				}
			}
		}
	}
}
