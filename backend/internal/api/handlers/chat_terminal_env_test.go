package handlers_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"nhooyr.io/websocket"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type envTerminal struct {
	fakeTerminal
	gotEnv map[string]string
	err    error
}

func (e *envTerminal) Attach(ctx context.Context, sessionID, repoPath, provider, model string, cfgEnv map[string]string, resume bool, repoID string, pins []runtime.Pin, conn *websocket.Conn) error {
	e.gotEnv = cfgEnv
	return e.err
}

func chatTerminalFixture(t *testing.T, term *envTerminal) *httptest.Server {
	return chatTerminalFixtureEnv(t, term, `{"ANTHROPIC_API_KEY":"sk-secret-value"}`)
}

func chatTerminalFixtureEnv(t *testing.T, term *envTerminal, env string) *httptest.Server {
	t.Helper()
	router, q, _ := setupChatRouter(t, "", term)
	ctx := context.Background()
	repoID, pcID, sessID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: pcID, Name: "p", Provider: "claude", Model: "", Env: env,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateChatSession(ctx, gen.CreateChatSessionParams{ID: sessID, RepoID: repoID, ProviderConfigID: pcID, Title: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetChatSessionWorktree(ctx, gen.SetChatSessionWorktreeParams{WorktreePath: t.TempDir(), ID: sessID}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	srv.URL += "/chat/" + sessID + "/terminal"
	return srv
}

func TestChatTerminal_PassesStoredProviderEnv(t *testing.T) {
	term := &envTerminal{}
	srv := chatTerminalFixture(t, term)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = conn.Read(ctx)
	if term.gotEnv["ANTHROPIC_API_KEY"] != "sk-secret-value" {
		t.Fatalf("Attach got env %v, want the stored raw env", term.gotEnv)
	}
}

func TestChatTerminal_StartFailureClosesWith4001(t *testing.T) {
	long := "claude: provider config sets CLAUDE_CONFIG_DIR=/some/very/long/path/to/a/config/dir/that/goes/on/and/on but no usable Claude login was found there; not falling back"
	term := &envTerminal{err: &agent.ChatStartError{Reason: long}}
	srv := chatTerminalFixture(t, term)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	typ, msg, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText || !strings.Contains(string(msg), "Chat could not start") {
		t.Fatalf("first frame = %v %q %v", typ, msg, err)
	}
	_, _, err = conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != 4001 {
		t.Fatalf("close status = %d (%v), want 4001", got, err)
	}
	var ce websocket.CloseError
	if !errors.As(err, &ce) || len(ce.Reason) > 123 || strings.Contains(ce.Reason+string(msg), "sk-secret-value") {
		t.Fatalf("bad close: %+v", ce)
	}
}

func TestChatTerminal_MalformedProviderEnvFailsWith4001(t *testing.T) {
	term := &envTerminal{}
	srv := chatTerminalFixtureEnv(t, term, `{"ANTHROPIC_API_KEY":"sk-secret-value`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := conn.Read(ctx)
	if err != nil || !strings.Contains(string(msg), "Chat could not start") || strings.Contains(string(msg), "sk-secret") {
		t.Fatalf("frame = %q %v", msg, err)
	}
	_, _, err = conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != 4001 {
		t.Fatalf("close status = %d (%v), want 4001", got, err)
	}
	if term.gotEnv != nil {
		t.Fatal("Attach must not be called with an unreadable env")
	}
}

func TestChatTerminal_OtherStartErrorsAlsoCloseWith4001(t *testing.T) {
	term := &envTerminal{err: agent.ErrTooManySessions}
	srv := chatTerminalFixture(t, term)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = conn.Read(ctx) // red text frame
	_, _, err = conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != 4001 {
		t.Fatalf("close status = %d (%v), want 4001", got, err)
	}
	if !strings.Contains(err.Error(), "CHAT_MAX_SESSIONS") {
		t.Fatalf("reason = %v", err)
	}
}
