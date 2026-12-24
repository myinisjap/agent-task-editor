package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"
)

// shAttachServer serves m.Attach for sessionID with the CLI stubbed to `sh`.
func shAttachServer(t *testing.T, m *TerminalManager, sessionID string) (string, context.Context) {
	t.Helper()
	orig := buildTerminalCommand
	buildTerminalCommand = func(_, _ string, _ resumeSpec) (string, []string, error) { return "sh", nil, nil }
	t.Cleanup(func() { buildTerminalCommand = orig })
	repoDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
		_ = m.Attach(r.Context(), sessionID, repoDir, "claude", "", nil, false, "", nil, conn)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), ctx
}

func dialWS(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

// readClose reads until the connection closes and returns the close error.
func readClose(ctx context.Context, c *websocket.Conn) error {
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return err
		}
	}
}

func waitAttached(t *testing.T, m *TerminalManager, id string, want bool) *ptySession {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		s := m.sessions[id]
		m.mu.Unlock()
		if s != nil {
			s.mu.Lock()
			got := s.attached != nil
			s.mu.Unlock()
			if got == want {
				return s
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("session %s attached != %v", id, want)
	return nil
}

func TestTerminalManager_TakeoverClosesPreviousAndBlocksItsInput(t *testing.T) {
	m := NewTerminalManager()
	id := "takeover-sess"
	defer m.Stop(id)
	url, ctx := shAttachServer(t, m, id)

	a := dialWS(t, ctx, url)
	waitAttached(t, m, id, true)
	b := dialWS(t, ctx, url)

	cerr := readClose(ctx, a)
	if got := websocket.CloseStatus(cerr); got != ChatDisplacedCode {
		t.Fatalf("A close status = %d (%v), want %d", got, cerr, ChatDisplacedCode)
	}

	// Input from the displaced page must not reach the CLI.
	_ = a.Write(ctx, websocket.MessageBinary, []byte("echo MARK_$((1+1))_A\n"))
	if err := b.Write(ctx, websocket.MessageBinary, []byte("echo MARK_$((1+1))_B\n")); err != nil {
		t.Fatal(err)
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out := readUntil(t, rctx, b, "MARK_2_B\r\n")
	if !strings.Contains(out, "MARK_2_B\r\n") {
		t.Fatalf("B never saw its own output: %q", out)
	}
	if strings.Contains(out, "MARK_2_A\r\n") {
		t.Fatalf("displaced input reached the CLI: %q", out)
	}
}

func TestTerminalManager_IdleCountsFromLastRealViewer(t *testing.T) {
	m := NewTerminalManager()
	m.IdleTimeout = 150 * time.Millisecond
	id := "takeover-idle"
	defer m.Stop(id)
	url, ctx := shAttachServer(t, m, id)

	a := dialWS(t, ctx, url)
	s := waitAttached(t, m, id, true)
	b := dialWS(t, ctx, url)
	_ = readClose(ctx, a) // A displaced

	time.Sleep(300 * time.Millisecond)
	m.reapIdleOnce()
	s.mu.Lock()
	zero := s.lastDetachedAt.IsZero()
	s.mu.Unlock()
	if !zero {
		t.Fatal("displaced connection leaving started the idle clock")
	}
	m.mu.Lock()
	_, alive := m.sessions[id]
	m.mu.Unlock()
	if !alive {
		t.Fatal("session reaped while B is attached")
	}

	_ = b.Close(websocket.StatusNormalClosure, "")
	waitAttached(t, m, id, false)
	time.Sleep(300 * time.Millisecond)
	m.reapIdleOnce()
	m.mu.Lock()
	_, alive = m.sessions[id]
	m.mu.Unlock()
	if alive {
		t.Fatal("session should be reaped after the last viewer left")
	}
}

func TestTerminalManager_ExitClosesWithEndedCodeAndStatus(t *testing.T) {
	m := NewTerminalManager()
	id := "exit-code-sess"
	defer m.Stop(id)
	url, ctx := shAttachServer(t, m, id)
	c := dialWS(t, ctx, url)
	if err := c.Write(ctx, websocket.MessageBinary, []byte("exit 3\n")); err != nil {
		t.Fatal(err)
	}
	err := readClose(ctx, c)
	if got := websocket.CloseStatus(err); got != ChatEndedCode {
		t.Fatalf("close status = %d (%v), want %d", got, err, ChatEndedCode)
	}
	if !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("reason missing exit status: %v", err)
	}
}

func TestTerminalManager_StopClosesWithEndedCodeStopped(t *testing.T) {
	m := NewTerminalManager()
	id := "stop-code-sess"
	url, ctx := shAttachServer(t, m, id)
	c := dialWS(t, ctx, url)
	waitAttached(t, m, id, true)
	m.Stop(id)
	err := readClose(ctx, c)
	if got := websocket.CloseStatus(err); got != ChatEndedCode {
		t.Fatalf("close status = %d (%v), want %d", got, err, ChatEndedCode)
	}
	if !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("reason = %v, want stopped", err)
	}
}

func gitInitDir(t *testing.T) (dir string, env []string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, home := t.TempDir(), t.TempDir()
	env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return dir, env
}

func gitCfg(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"config"}, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
}

func TestGitIdentityEnv(t *testing.T) {
	ctx := context.Background()
	t.Run("nothing configured gives all four", func(t *testing.T) {
		dir, env := gitInitDir(t)
		if got := GitIdentityEnv(ctx, dir, env, "N", "e@x"); len(got) != 4 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("repo identity wins", func(t *testing.T) {
		dir, env := gitInitDir(t)
		gitCfg(t, dir, env, "user.name", "R")
		gitCfg(t, dir, env, "user.email", "r@x")
		if got := GitIdentityEnv(ctx, dir, env, "N", "e@x"); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("global identity wins", func(t *testing.T) {
		dir, env := gitInitDir(t)
		gitCfg(t, dir, env, "--global", "user.name", "G")
		gitCfg(t, dir, env, "--global", "user.email", "g@x")
		if got := GitIdentityEnv(ctx, dir, env, "N", "e@x"); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("only name set gives email vars", func(t *testing.T) {
		dir, env := gitInitDir(t)
		gitCfg(t, dir, env, "user.name", "R")
		got := GitIdentityEnv(ctx, dir, env, "N", "e@x")
		if strings.Join(got, ",") != "GIT_AUTHOR_EMAIL=e@x,GIT_COMMITTER_EMAIL=e@x" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("empty identity gives nil", func(t *testing.T) {
		dir, env := gitInitDir(t)
		if got := GitIdentityEnv(ctx, dir, env, "", ""); got != nil {
			t.Fatalf("got %v", got)
		}
	})
}
