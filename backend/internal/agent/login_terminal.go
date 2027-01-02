package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"nhooyr.io/websocket"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

const (
	// loginTimeout is the hard cap on one login process's lifetime.
	loginTimeout = 10 * time.Minute
	// loginDetachGrace is how long a login process survives after its last
	// WebSocket closes (lets a page reload reattach), then it is killed.
	loginDetachGrace = 30 * time.Second
)

var (
	// ErrLoginUnsupported is returned for providers with no login command.
	ErrLoginUnsupported = errors.New("provider has no CLI login")
	// ErrLoginQwenUnsupported is the qwen_code case: it has no CLI login.
	ErrLoginQwenUnsupported = errors.New("qwen_code has no CLI login (qwen removed `qwen auth`); configure an API key instead (see docs/providers/qwen_code.md)")
)

// LoginCommand returns the fixed login argv for a provider. Never built from
// user input. ErrLoginQwenUnsupported / ErrLoginUnsupported otherwise.
func LoginCommand(provider string) (name string, args []string, err error) {
	switch provider {
	case "claude":
		return "claude", []string{"auth", "login"}, nil
	case "codex_cli":
		// -c is a global flag so it precedes the subcommand. --device-auth
		// because the default flow waits on a localhost:1455 callback that the
		// browser outside the container cannot reach.
		return "codex", []string{"-c", "check_for_update_on_startup=false", "login", "--device-auth"}, nil
	case "opencode":
		return "opencode", []string{"auth", "login"}, nil
	case "antigravity":
		// `agy login --no-browser` prints the sign-in URL, waits for the pasted
		// authorization code or callback URL, and exits 0 on success. That
		// success path is unverified, so the credential watcher stays as a
		// backup end signal.
		return "agy", []string{"login", "--no-browser"}, nil
	case "qwen_code":
		return "", nil, ErrLoginQwenUnsupported
	default:
		return "", nil, ErrLoginUnsupported
	}
}

// buildLoginCommand is the test seam (tests substitute sh for a real CLI).
var buildLoginCommand = LoginCommand

// LoginManager runs provider CLI login commands in a PTY, one session per
// provider. Unlike TerminalManager it keeps no scrollback, never logs or
// persists terminal bytes (they contain auth codes/tokens), and kills the
// process on timeout or shortly after the last WebSocket closes.
// Output printed while no terminal is attached is held only in memory (capped
// at 64 KiB) until the next attach, then cleared; it is never logged or saved.
type LoginManager struct {
	mu       sync.Mutex
	sessions map[string]*loginSession

	EnvAllowlist EnvAllowlistFunc
	// Timeout / DetachGrace default to loginTimeout / loginDetachGrace; tests shorten them.
	Timeout     time.Duration
	DetachGrace time.Duration
	// WorkDir returns the (neutral, non-repo) cwd. Defaults to the agent HOME.
	WorkDir func() string
	// OnSuccess, if set, is called (from the reader goroutine) when a login
	// process exits 0, so callers can re-check the provider immediately.
	OnSuccess func(provider string)
	// CredFiles returns absolute credential paths for a provider (index 0 is
	// watched for sign-in; all are used by AlreadySignedIn). CredStat returns a
	// change token and existence. Both optional: unset disables the watcher.
	CredFiles func(provider string) []string
	CredStat  func(path string) (time.Time, bool)
	// LoginStatus optionally reports a provider's sign-in state (known=false if
	// the probe is unavailable); AlreadySignedIn prefers it over CredFiles.
	LoginStatus func(provider string) (signedIn, known bool)
	// WatchInterval / WatchFlush default to 1s / 2s; tests shorten them.
	WatchInterval time.Duration
	WatchFlush    time.Duration
}

type loginSession struct {
	cmd       *exec.Cmd
	tty       *os.File
	done      chan struct{}
	exitCode  int
	startedAt time.Time
	actor     string

	// outMu serializes delivery to the attached writer (live pump writes and the
	// attach-time flush). Lock order: outMu, then mu; never take outMu under mu.
	outMu sync.Mutex

	mu          sync.Mutex
	pending     []byte // output read while no writer is attached (guarded by mu)
	attached    io.Writer
	attachedC   *websocket.Conn
	attachCount int
	timer       *time.Timer
	graceTimer  *time.Timer
	reason      string
}

// NewLoginManager returns an empty LoginManager.
func NewLoginManager() *LoginManager {
	return &LoginManager{sessions: map[string]*loginSession{}}
}

func (m *LoginManager) workDir() string {
	if m.WorkDir != nil {
		if d := m.WorkDir(); d != "" {
			return d
		}
	}
	if c := agentuser.Current(); c.Enabled && c.Home != "" {
		return c.Home
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return os.TempDir()
}

// Running reports whether provider has a live login session.
func (m *LoginManager) Running(provider string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[provider]
	return ok
}

// Stop kills provider's login session; reports whether one existed.
func (m *LoginManager) Stop(provider string) bool {
	m.mu.Lock()
	s, ok := m.sessions[provider]
	m.mu.Unlock()
	if !ok {
		return false
	}
	s.kill("stopped")
	return true
}

// StopAll kills every login session (shutdown).
func (m *LoginManager) StopAll() {
	m.mu.Lock()
	all := make([]*loginSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		s.kill("stopped")
	}
}

func (s *loginSession) kill(reason string) {
	s.mu.Lock()
	if s.reason == "" {
		s.reason = reason
	}
	s.mu.Unlock()
	if s.cmd.Process != nil {
		// The pty makes the child a session/group leader; kill the whole group
		// so helpers the CLI spawned die too.
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		_ = s.cmd.Process.Kill()
	}
}

func (m *LoginManager) ensure(provider, actor string) (*loginSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		m.sessions = map[string]*loginSession{}
	}
	if s, ok := m.sessions[provider]; ok {
		s.mu.Lock()
		s.attachCount++
		s.mu.Unlock()
		return s, nil
	}
	name, args, err := buildLoginCommand(provider)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = m.workDir()
	var baseEnv []string
	if m.EnvAllowlist != nil {
		baseEnv = m.EnvAllowlist(provider)
	} else {
		baseEnv = os.Environ()
	}
	cmd.Env = append(baseEnv, "TERM=xterm-256color", "COLORTERM=truecolor")
	switch provider {
	case "claude":
		cmd.Env = append(cmd.Env, "DISABLE_AUTOUPDATER=1")
	case "opencode":
		cmd.Env = append(cmd.Env, "OPENCODE_DISABLE_AUTOUPDATE=1")
	case "antigravity":
		// Must be exactly "true"; "1" still starts agy's updater.
		cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	}
	if provider == "claude" {
		home, _ := os.UserHomeDir()
		agentuser.ShareClaudeConfig(home)
	}
	// Runs as the agent user with HOME=agent home (ChildEnv), so credentials land
	// where the runners read them.
	agentuser.Apply(cmd)

	var watchFile string
	var baseMod time.Time
	var baseExists bool
	if m.CredFiles != nil && m.CredStat != nil {
		if files := m.CredFiles(provider); len(files) > 0 {
			watchFile = files[0]
			baseMod, baseExists = m.CredStat(watchFile)
		}
	}

	tty, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}
	s := &loginSession{cmd: cmd, tty: tty, done: make(chan struct{}), startedAt: time.Now(), actor: actor, exitCode: -1, attachCount: 1}
	m.sessions[provider] = s

	timeout := m.Timeout
	if timeout <= 0 {
		timeout = loginTimeout
	}
	s.timer = time.AfterFunc(timeout, func() { s.kill("timeout") })
	slog.Info("provider login started", "provider", provider, "actor", actor)
	if watchFile != "" {
		go m.watchCreds(s, watchFile, baseMod, baseExists)
	}

	go func() {
		// Output pump: PTY -> the attached WS. No scrollback, no logging; output read while
		// nothing is attached is held in memory (capped) until attach.
		buf := make([]byte, 32*1024)
		for {
			n, rerr := tty.Read(buf)
			if n > 0 {
				s.outMu.Lock()
				s.mu.Lock()
				w := s.attached
				if w == nil {
					s.pending = appendCapped(s.pending, buf[:n], loginPendingCap)
				}
				s.mu.Unlock()
				if w != nil {
					_, _ = w.Write(buf[:n])
				}
				s.outMu.Unlock()
			}
			if rerr != nil {
				break
			}
		}
		_ = cmd.Wait()
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		s.mu.Lock()
		signedIn := s.reason == "signed_in"
		s.mu.Unlock()
		if signedIn {
			code = 0
		}
		if code == 0 && m.OnSuccess != nil {
			m.OnSuccess(provider)
		}
		s.mu.Lock()
		s.exitCode = code
		if s.attachCount == 0 {
			clear(s.pending)
			s.pending = nil
		}
		if s.reason == "" {
			s.reason = "exit"
		}
		reason := s.reason
		if s.timer != nil {
			s.timer.Stop()
		}
		if s.graceTimer != nil {
			s.graceTimer.Stop()
		}
		s.mu.Unlock()
		_ = tty.Close()
		m.mu.Lock()
		if m.sessions[provider] == s {
			delete(m.sessions, provider)
		}
		m.mu.Unlock()
		close(s.done)
		slog.Info("provider login ended", "provider", provider, "actor", s.actor, "exit_code", code, "reason", reason, "duration", time.Since(s.startedAt).Round(time.Millisecond))
	}()
	return s, nil
}

// Attach starts provider's login process (or reattaches to the live one) and
// bridges it to conn until conn closes or the process exits. exited reports
// whether the process ended (exitCode is then valid, -1 if killed by a signal).
// On a client disconnect the process is killed after DetachGrace unless
// someone reattaches.
func (m *LoginManager) Attach(ctx context.Context, provider, actor string, conn *websocket.Conn) (exitCode int, exited bool, err error) {
	s, err := m.ensure(provider, actor)
	if err != nil {
		return -1, false, err
	}
	wsw := &wsWriter{ctx: ctx, conn: conn}

	grace := m.DetachGrace
	if grace <= 0 {
		grace = loginDetachGrace
	}
	// ensure already counted this attacher; the defer decrements it.
	defer func() {
		s.mu.Lock()
		if s.attached == wsw {
			s.attached, s.attachedC = nil, nil
		}
		s.attachCount--
		if s.attachCount == 0 {
			select {
			case <-s.done:
				clear(s.pending)
				s.pending = nil
			default:
				// Keep pending for the grace period: a reattach flushes it.
				s.graceTimer = time.AfterFunc(grace, func() { s.kill("detached") })
			}
		}
		s.mu.Unlock()
	}()

	if loginAttachHook != nil {
		loginAttachHook(s)
	}

	s.mu.Lock()
	old := s.attachedC
	if old != nil {
		s.attached, s.attachedC = nil, nil // pump buffers from now on
	}
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.mu.Unlock()
	if old != nil {
		// Closing first unblocks any pump write stuck on it, releasing outMu.
		_ = old.Close(websocket.StatusPolicyViolation, "login terminal attached elsewhere")
	}
	// Holding outMu keeps the pump from delivering between the swap and the
	// flush, so nothing is lost, duplicated or reordered.
	s.outMu.Lock()
	s.mu.Lock()
	early := s.pending
	s.pending = nil
	s.attached, s.attachedC = wsw, conn
	s.mu.Unlock()
	if len(early) > 0 {
		_, _ = wsw.Write(early)
		clear(early)
	}
	s.outMu.Unlock()

	// Input pump in its own goroutine so process exit can end Attach while
	// conn.Read is blocked (cancelling Read's ctx would close the conn before
	// the caller can send the exit frame).
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			typ, data, rerr := conn.Read(ctx)
			if rerr != nil {
				return
			}
			if typ == websocket.MessageText {
				if rows, cols, ok := parseResize(data); ok {
					_ = pty.Setsize(s.tty, &pty.Winsize{Rows: rows, Cols: cols})
					continue
				}
			}
			if _, werr := s.tty.Write(data); werr != nil {
				return
			}
		}
	}()

	select {
	case <-s.done:
		s.mu.Lock()
		code := s.exitCode
		s.mu.Unlock()
		return code, true, nil
	case <-readDone:
		select {
		case <-s.done:
			s.mu.Lock()
			code := s.exitCode
			s.mu.Unlock()
			return code, true, nil
		default:
		}
		return -1, false, nil
	}
}

// skipIfSignedIn lists providers where starting login while already signed in
// should be short-circuited ("Already signed in") unless the user asked to
// re-authenticate.
var skipIfSignedIn = map[string]bool{"antigravity": true}

// AlreadySignedIn reports whether provider is already signed in, preferring
// LoginStatus (which sees keyring-only logins) and falling back to credential
// files. A running session is never "already signed in": the caller should
// reattach.
func (m *LoginManager) AlreadySignedIn(provider string) bool {
	if !skipIfSignedIn[provider] || m.Running(provider) {
		return false
	}
	if m.LoginStatus != nil {
		if signedIn, known := m.LoginStatus(provider); known {
			return signedIn
		}
	}
	if m.CredFiles == nil || m.CredStat == nil {
		return false
	}
	for _, f := range m.CredFiles(provider) {
		if _, ok := m.CredStat(f); ok {
			return true
		}
	}
	return false
}

// watchCreds polls the primary credential file; once it appears or changes
// versus the baseline taken before the session started, it waits for the CLI
// to flush and then ends the session as signed in.
func (m *LoginManager) watchCreds(s *loginSession, file string, baseMod time.Time, baseExists bool) {
	interval, flush := m.WatchInterval, m.WatchFlush
	if interval <= 0 {
		interval = time.Second
	}
	if flush <= 0 {
		flush = 2 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		mod, ok := m.CredStat(file)
		if !ok || (baseExists && mod.Equal(baseMod)) {
			continue
		}
		select {
		case <-s.done:
		case <-time.After(flush):
			s.kill("signed_in")
		}
		return
	}
}

// loginAttachHook is a test seam, nil in production. Attach calls it after the
// session is ensured and before the writer is attached.
var loginAttachHook func(s *loginSession)

// appendCapped appends b to dst without exceeding limit, keeping the earliest
// bytes (they hold the sign-in URL). It copies b, which the caller reuses.
func appendCapped(dst, b []byte, limit int) []byte {
	room := limit - len(dst)
	if room <= 0 {
		return dst
	}
	if len(b) > room {
		b = b[:room]
	}
	return append(dst, b...)
}

// loginPendingCap caps output held while no terminal is attached.
const loginPendingCap = 64 * 1024
