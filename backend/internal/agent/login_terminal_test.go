package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nhooyr.io/websocket"
)

func TestLoginCommand_Argv(t *testing.T) {
	cases := []struct {
		provider string
		name     string
		args     []string
	}{
		{"claude", "claude", []string{"auth", "login"}},
		{"codex_cli", "codex", []string{"-c", "check_for_update_on_startup=false", "login", "--device-auth"}},
		{"opencode", "opencode", []string{"auth", "login"}},
		{"antigravity", "agy", nil},
	}
	for _, c := range cases {
		name, args, err := LoginCommand(c.provider)
		if err != nil || name != c.name || strings.Join(args, " ") != strings.Join(c.args, " ") {
			t.Errorf("%s: got %q %v %v", c.provider, name, args, err)
		}
	}
	_, _, err := LoginCommand("qwen_code")
	if !errors.Is(err, ErrLoginQwenUnsupported) || !strings.Contains(err.Error(), "API key") {
		t.Errorf("qwen: %v", err)
	}
	if _, _, err := LoginCommand("nope"); !errors.Is(err, ErrLoginUnsupported) {
		t.Errorf("unknown: %v", err)
	}
}

// loginFixture swaps the command seam for sh -c <script>, counting starts.
func loginFixture(t *testing.T, script string) (*LoginManager, *int32) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	var starts int32
	orig := buildLoginCommand
	buildLoginCommand = func(string) (string, []string, error) {
		atomic.AddInt32(&starts, 1)
		return "sh", []string{"-c", script}, nil
	}
	t.Cleanup(func() { buildLoginCommand = orig })
	m := NewLoginManager()
	m.WorkDir = func() string { return t.TempDir() }
	t.Cleanup(m.StopAll)
	return m, &starts
}

type attachResult struct {
	code   int
	exited bool
	err    error
}

// dial serves one Attach call for provider over a real websocket and returns
// the client conn plus a channel of the Attach result.
func dial(t *testing.T, m *LoginManager, provider string) (*websocket.Conn, chan attachResult) {
	t.Helper()
	res := make(chan attachResult, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
		if err != nil {
			return
		}
		code, exited, aerr := m.Attach(r.Context(), provider, "tester", conn)
		res <- attachResult{code, exited, aerr}
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, res
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestLogin_ExitCodePropagated(t *testing.T) {
	m, _ := loginFixture(t, "exit 3")
	_, res := dial(t, m, "claude")
	select {
	case r := <-res:
		if r.err != nil || !r.exited || r.code != 3 {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
	waitFor(t, "session removal", func() bool { return !m.Running("claude") })
}

func TestLogin_CwdIsWorkDir(t *testing.T) {
	m, _ := loginFixture(t, "pwd; exit 0")
	dir := t.TempDir()
	m.WorkDir = func() string { return dir }
	c, res := dial(t, m, "claude")
	ctx := context.Background()
	var out strings.Builder
	var omu sync.Mutex
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			omu.Lock()
			out.Write(b)
			omu.Unlock()
		}
	}()
	<-res
	waitFor(t, "pwd output", func() bool {
		omu.Lock()
		defer omu.Unlock()
		return strings.Contains(out.String(), dir)
	})
}

func TestLogin_SingleSessionPerProvider(t *testing.T) {
	m, starts := loginFixture(t, "sleep 30")
	m.DetachGrace = time.Minute
	c1, _ := dial(t, m, "claude")
	waitFor(t, "running", func() bool { return m.Running("claude") })
	_, _ = dial(t, m, "claude")
	time.Sleep(100 * time.Millisecond)
	if n := atomic.LoadInt32(starts); n != 1 {
		t.Fatalf("starts=%d, want 1", n)
	}
	_, _ = dial(t, m, "codex_cli")
	waitFor(t, "second provider", func() bool { return m.Running("codex_cli") })
	if n := atomic.LoadInt32(starts); n != 2 {
		t.Fatalf("starts=%d, want 2", n)
	}
	_ = c1
}

func TestLogin_TimeoutKills(t *testing.T) {
	m, _ := loginFixture(t, "sleep 30")
	m.Timeout = 200 * time.Millisecond
	_, res := dial(t, m, "claude")
	select {
	case r := <-res:
		if !r.exited || r.err != nil {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("process not killed on timeout")
	}
	waitFor(t, "not running", func() bool { return !m.Running("claude") })
}

func TestLogin_DetachGraceKills(t *testing.T) {
	m, _ := loginFixture(t, "sleep 30")
	m.DetachGrace = 200 * time.Millisecond
	c, res := dial(t, m, "claude")
	waitFor(t, "running", func() bool { return m.Running("claude") })
	_ = c.Close(websocket.StatusNormalClosure, "")
	<-res
	waitFor(t, "killed after grace", func() bool { return !m.Running("claude") })
}

func TestLogin_ReattachWithinGraceKeepsProcess(t *testing.T) {
	m, starts := loginFixture(t, "sleep 30")
	m.DetachGrace = 400 * time.Millisecond
	c, res := dial(t, m, "claude")
	waitFor(t, "running", func() bool { return m.Running("claude") })
	_ = c.Close(websocket.StatusNormalClosure, "")
	<-res
	_, _ = dial(t, m, "claude")
	time.Sleep(800 * time.Millisecond)
	if !m.Running("claude") {
		t.Fatal("process killed despite reattach")
	}
	if atomic.LoadInt32(starts) != 1 {
		t.Fatal("reattach started a new process")
	}
}

func TestLogin_StopKills(t *testing.T) {
	m, _ := loginFixture(t, "sleep 30")
	m.DetachGrace = time.Minute
	_, _ = dial(t, m, "claude")
	waitFor(t, "running", func() bool { return m.Running("claude") })
	if !m.Stop("claude") {
		t.Fatal("Stop reported no session")
	}
	waitFor(t, "stopped", func() bool { return !m.Running("claude") })
	if m.Stop("claude") {
		t.Fatal("second Stop should report none")
	}
}

func TestLogin_UnsupportedProviderErrors(t *testing.T) {
	m := NewLoginManager()
	_, _, err := m.Attach(context.Background(), "qwen_code", "x", nil)
	if !errors.Is(err, ErrLoginQwenUnsupported) {
		t.Fatalf("got %v", err)
	}
}
