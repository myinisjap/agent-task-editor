package health

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

const versionCacheTTL = 10 * time.Minute

type versionEntry struct {
	v  string
	ok bool
	at time.Time
}

var (
	versionMu    sync.Mutex
	versionCache = map[string]versionEntry{}
)

// cachedCLIVersion returns `<bin> --version`, cached (including failures).
func cachedCLIVersion(bin string) (string, bool) {
	versionMu.Lock()
	e, hit := versionCache[bin]
	versionMu.Unlock()
	if hit && time.Since(e.at) < versionCacheTTL {
		return e.v, e.ok
	}
	v, ok := cliVersionViaExec(bin)
	versionMu.Lock()
	versionCache[bin] = versionEntry{v: v, ok: ok, at: time.Now()}
	versionMu.Unlock()
	return v, ok
}

func cliVersionViaExec(bin string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := agentuser.ServerCommandContext(ctx, bin, "--version")
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", false
	}
	v := sanitizeVersion(string(out))
	return v, v != ""
}

// sanitizeVersion keeps the first non-empty line, printable runes only, max 80 chars.
func sanitizeVersion(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, line))
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > 80 {
			line = string(r[:80])
		}
		return line
	}
	return ""
}
