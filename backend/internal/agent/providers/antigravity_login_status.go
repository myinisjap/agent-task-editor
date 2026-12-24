package providers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// AntigravityLoginState is the result of `agy login --status`.
type AntigravityLoginState int

const (
	AgyStatusUnknown AntigravityLoginState = iota
	AgyStatusSignedIn
	AgyStatusSignedOut
)

const (
	antigravityKnownTTL   = 30 * time.Second
	antigravityUnknownTTL = 10 * time.Second
)

var (
	// antigravityLoginStatusTimeout is a var so tests can shorten it.
	antigravityLoginStatusTimeout = 3 * time.Second

	agyStatusMu    sync.Mutex // also serialises the exec so callers coalesce
	agyStatusCache = map[string]agyStatusEntry{}
)

type agyStatusEntry struct {
	state   AntigravityLoginState
	expires time.Time
}

// InvalidateAntigravityLoginStatus clears the cached status.
func InvalidateAntigravityLoginStatus() {
	agyStatusMu.Lock()
	agyStatusCache = map[string]agyStatusEntry{}
	agyStatusMu.Unlock()
}

// AntigravityLoginStatus runs `agy login --status` as the agent user with the
// antigravity env allowlist. Exit 0 is signed in; non-zero with "not signed
// in" is signed out; anything else (timeout, exec error, older agy without the
// subcommand) is Unknown. Results are cached; concurrent callers share one run.
func AntigravityLoginStatus(ctx context.Context, binary string) AntigravityLoginState {
	if binary == "" {
		binary = "agy"
	}
	agyStatusMu.Lock()
	defer agyStatusMu.Unlock()
	if e, ok := agyStatusCache[binary]; ok && time.Now().Before(e.expires) {
		return e.state
	}
	state := runAntigravityLoginStatus(ctx, binary)
	ttl := antigravityKnownTTL
	if state == AgyStatusUnknown {
		ttl = antigravityUnknownTTL
	}
	agyStatusCache[binary] = agyStatusEntry{state, time.Now().Add(ttl)}
	return state
}

func runAntigravityLoginStatus(ctx context.Context, binary string) AntigravityLoginState {
	ctx, cancel := context.WithTimeout(ctx, antigravityLoginStatusTimeout)
	defer cancel()
	cmd := newCLICommand(ctx, binary, "login", "--status")
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Env = agentuser.Env(append(providerBaseEnv(antigravityEnvAllowlist), antigravityDisableAutoUpdateEnv))
	cmd.Dir = os.TempDir()
	var out bytes.Buffer
	lb := &limitedBuffer{buf: &out, max: 4096}
	cmd.Stdout = lb
	cmd.Stderr = lb
	err := cmd.Run()
	if ctx.Err() != nil {
		return AgyStatusUnknown
	}
	if err == nil {
		return AgyStatusSignedIn
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && strings.Contains(strings.ToLower(out.String()), "not signed in") {
		return AgyStatusSignedOut
	}
	return AgyStatusUnknown
}
