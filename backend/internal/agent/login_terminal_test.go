package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		{"antigravity", "agy", []string{"login", "--no-browser"}},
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

func watchFixture(t *testing.T, file string) (*LoginManager, *int32) {
	m, _ := loginFixture(t, "sleep 30")
	m.CredFiles = func(string) []string { return []string{file} }
	m.CredStat = func(p string) (time.Time, bool) {
		fi, err := os.Stat(p)
		if err != nil {
			return time.Time{}, false
		}
		return fi.ModTime().Add(time.Duration(fi.Size())), true
	}
	m.WatchInterval = 20 * time.Millisecond
	m.WatchFlush = 50 * time.Millisecond
	m.DetachGrace = time.Minute
	var ok int32
	m.OnSuccess = func(string) { atomic.AddInt32(&ok, 1) }
	return m, &ok
}

func TestLogin_WatcherEndsOnFileCreated(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	m, ok := watchFixture(t, f)
	_, res := dial(t, m, "antigravity")
	waitFor(t, "running", func() bool { return m.Running("antigravity") })
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-res:
		if r.err != nil || !r.exited || r.code != 0 {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
	waitFor(t, "onsuccess", func() bool { return atomic.LoadInt32(ok) == 1 })
}

func TestLogin_WatcherIgnoresUnchangedFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, ok := watchFixture(t, f)
	_, _ = dial(t, m, "antigravity")
	waitFor(t, "running", func() bool { return m.Running("antigravity") })
	time.Sleep(300 * time.Millisecond)
	if !m.Running("antigravity") || atomic.LoadInt32(ok) != 0 {
		t.Fatal("session should keep running")
	}
	m.Stop("antigravity")
}

func TestLogin_WatcherEndsOnMtimeChange(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ := watchFixture(t, f)
	_, res := dial(t, m, "antigravity")
	waitFor(t, "running", func() bool { return m.Running("antigravity") })
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(f, future, future); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-res:
		if r.err != nil || !r.exited || r.code != 0 {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
}

func TestLogin_WatcherNaturalExitUnaffected(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	m, _ := watchFixture(t, f)
	buildLoginCommand = func(string) (string, []string, error) { return "sh", []string{"-c", "exit 3"}, nil }
	_, res := dial(t, m, "claude")
	r := <-res
	if r.code != 3 || !r.exited {
		t.Fatalf("got %+v", r)
	}
}

func TestLogin_AlreadySignedIn(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	m, _ := watchFixture(t, f)
	if m.AlreadySignedIn("antigravity") {
		t.Fatal("absent file")
	}
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !m.AlreadySignedIn("antigravity") {
		t.Fatal("file exists")
	}
	if m.AlreadySignedIn("claude") {
		t.Fatal("claude exits on its own")
	}
	_, _ = dial(t, m, "antigravity")
	waitFor(t, "running", func() bool { return m.Running("antigravity") })
	if m.AlreadySignedIn("antigravity") {
		t.Fatal("running session should reattach")
	}
	m.Stop("antigravity")
}

func TestLogin_AlreadySignedIn_LoginStatus(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	m, _ := watchFixture(t, f)
	// Signed out per status even though a stale file exists.
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.LoginStatus = func(string) (bool, bool) { return false, true }
	if m.AlreadySignedIn("antigravity") {
		t.Fatal("status signed out must win over file")
	}
	// Signed in per status (keyring) with no file.
	_ = os.Remove(f)
	m.LoginStatus = func(string) (bool, bool) { return true, true }
	if !m.AlreadySignedIn("antigravity") {
		t.Fatal("status signed in")
	}
	// Unknown falls back to files.
	m.LoginStatus = func(string) (bool, bool) { return false, false }
	if m.AlreadySignedIn("antigravity") {
		t.Fatal("unknown + no file")
	}
	_ = os.WriteFile(f, []byte("x"), 0o600)
	if !m.AlreadySignedIn("antigravity") {
		t.Fatal("unknown + file")
	}
}

// readAll collects every frame from c until it closes.
func readAll(c *websocket.Conn) (*strings.Builder, *sync.Mutex, chan struct{}) {
	var out strings.Builder
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			mu.Lock()
			out.Write(b)
			mu.Unlock()
		}
	}()
	return &out, &mu, done
}

func setAttachHook(t *testing.T, h func(s *loginSession)) {
	t.Helper()
	loginAttachHook = h
	t.Cleanup(func() { loginAttachHook = nil })
}

func TestLogin_OutputBeforeAttachThenExit(t *testing.T) {
	m, _ := loginFixture(t, "echo EARLY-MARKER; exit 0")
	setAttachHook(t, func(s *loginSession) {
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
		}
	})
	c, res := dial(t, m, "claude")
	out, mu, done := readAll(c)
	r := <-res
	if r.err != nil || !r.exited || r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("client never saw close")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(out.String(), "EARLY-MARKER") {
		t.Fatalf("early output lost: %q", out.String())
	}
}

func TestLogin_OutputBeforeAttachLive(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	m, _ := loginFixture(t, `echo EARLY-MARKER; touch "`+mark+`"; cat`)
	setAttachHook(t, func(s *loginSession) {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(mark); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	c, _ := dial(t, m, "claude")
	out, mu, _ := readAll(c)
	if err := c.Write(context.Background(), websocket.MessageBinary, []byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ping echo", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(out.String(), "ping")
	})
	mu.Lock()
	s := out.String()
	mu.Unlock()
	if strings.Count(s, "EARLY-MARKER") != 1 || strings.Index(s, "EARLY-MARKER") > strings.Index(s, "ping") {
		t.Fatalf("bad output: %q", s)
	}
	m.Stop("claude")
}

func TestLogin_FlushRacesLiveOutput(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	m, _ := loginFixture(t, `touch "`+mark+`"; i=0; while [ $i -lt 3000 ]; do echo L$i; i=$((i+1)); done; exit 0`)
	setAttachHook(t, func(s *loginSession) {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(mark); err == nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	c, res := dial(t, m, "claude")
	out, mu, done := readAll(c)
	<-res
	<-done
	mu.Lock()
	defer mu.Unlock()
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out.String(), "\r\n", "\n")), "\n")
	if len(lines) != 3000 {
		t.Fatalf("got %d lines", len(lines))
	}
	for i, l := range lines {
		if l != "L"+strconv.Itoa(i) {
			t.Fatalf("line %d = %q", i, l)
		}
	}
}
